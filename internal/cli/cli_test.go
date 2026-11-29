package cli

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/langtind/ctlkit"
	"github.com/langtind/ctlkit/ctltest"
	"github.com/langtind/ctlkit/keystore"
	"github.com/langtind/ctlkit/session"

	"github.com/langtind/remactl/internal/rema"
)

// harness runs remactl against a fake REMA 1000, with the login in memory.
type harness struct {
	t       *testing.T
	fake    *ctltest.Fake
	tokens  *keystore.Memory
	pending *keystore.Memory
	apiKey  *keystore.Memory
	env     map[string]string
	lockDir string
}

var (
	testZone = time.FixedZone("CET", 60*60)
	testTime = time.Date(2026, 11, 27, 15, 0, 0, 0, testZone)
)

const (
	renewal = "POST /oauth/token"
	heads   = "GET /v1/bella/transaction/v2/heads"
	rows    = "GET /v1/bella/transaction/v2/rows/"
	testKey = "0123456789abcdef0123456789abcdef"
)

// jwt makes an access token that runs out at exp, as Auth0's do.
func jwt(name string, exp time.Time) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, exp.Unix())))
	return "e30." + payload + "." + name
}

// The list is not in time order, to show that remactl sorts it. The times
// are 2026-11-24 20:54 CET, 2025-05-02 19:18 CEST and 2026-11-03 09:05 CET.
const headList = `{"bonusTotal":3,"bonusTotalDecimal":3.5,"purchaseTotal":1065.51,"discountTotal":2.99,"transactions":[
	{"purchaseDate":1795550040000,"storeId":"0001","amount":249.8,"bonusPoints":2,"bonusPointsDecimal":2.5,"storeName":"REMA 1000 Testveien","id":1001,"transactionPayments":[{"meansOfPaymentDesc":"Rounding","amount":0.0},{"meansOfPaymentDesc":"CreditDebit","amount":249.8}],"verified":true,"receiptNbr":"11","scanAndPay":false},
	{"purchaseDate":1746206329507,"storeId":"0002","amount":41.11,"bonusPoints":0,"bonusPointsDecimal":0,"storeName":"REMA 1000 Prøvesenter","id":1000,"transactionPayments":[],"verified":true,"receiptNbr":"9","scanAndPay":false},
	{"purchaseDate":1793693100000,"storeId":"0001","amount":774.6,"bonusPoints":1,"bonusPointsDecimal":1.0,"storeName":"REMA 1000 Testveien","id":1002,"transactionPayments":[],"verified":true,"receiptNbr":"12","scanAndPay":true}],"activateMazeButton":false}`

const rowList = `{"bonusPointsTotal":2,"rows":[
	{"productCode":"1","productDescription":"LETTMELK 1L","prodtxt1":"Lettmelk","prodtxt2":"1 L","prodtxt3":"7000000000001","productGroupCode":"1","productGroupDescription":"MELK","pieces":2,"amount":43.8,"amountWithoutDeposit":43.8,"discount":0.0,"volume":1.0,"unit":"EA","deposit":0.0,"unitPrice":21.9},
	{"productCode":"2","productDescription":"BANANER LØSVEKT","prodtxt1":"Bananer","prodtxt2":"Pr. Kg","productGroupCode":"2","productGroupDescription":"2","pieces":1,"amount":22.14,"amountWithoutDeposit":22.14,"discount":-2.46,"volume":0.988,"unit":"Kg","deposit":0.0,"unitPrice":24.9},
	{"productCode":"3","productDescription":"BRUS 0,5L","pieces":1,"amount":31.9,"amountWithoutDeposit":28.9,"discount":-0.53,"volume":1.0,"unit":"EA","deposit":3.0,"unitPrice":31.9}]}`

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, fake: ctltest.NewFake(t), tokens: &keystore.Memory{}, pending: &keystore.Memory{}, apiKey: &keystore.Memory{Secret: testKey}, env: map[string]string{}, lockDir: t.TempDir()}
	h.fake.Check = func(t *testing.T, c ctltest.Call) {
		if got := c.Header.Get("User-Agent"); !strings.HasPrefix(got, Name+"/1.2.3") {
			t.Errorf("User-Agent = %q", got)
		}
		if strings.HasPrefix(c.Path, "/v1/") && (c.Token == "" || c.Header.Get("Ocp-Apim-Subscription-Key") == "" || c.Header.Get("X-App") != "Bella") {
			t.Errorf("%s %s without a token, the subscription key or X-App", c.Method, c.Path)
		}
	}
	// REMA 1000 gives a new access token and a new refresh token at every renewal.
	renewals := 0
	h.fake.Handle(renewal, func(c ctltest.Call) ctltest.Answer {
		var body map[string]string
		_ = json.Unmarshal([]byte(c.Body), &body)
		if body["client_id"] != rema.ClientID {
			return ctltest.Answer{Status: http.StatusUnauthorized, Body: `{"error":"access_denied"}`}
		}
		switch body["grant_type"] {
		case "authorization_code":
			if body["code"] != "good-code" || body["code_verifier"] == "" || body["redirect_uri"] != rema.RedirectURI {
				return ctltest.Answer{Status: http.StatusForbidden, Body: `{"error":"invalid_grant"}`}
			}
			return ctltest.Answer{Body: fmt.Sprintf(`{"access_token":%q,"refresh_token":"first-refresh","id_token":"x","scope":"openid offline_access","expires_in":5400,"token_type":"Bearer"}`, jwt("first", testTime.Add(90*time.Minute)))}
		case "refresh_token":
			if body["refresh_token"] == "dead-refresh" {
				return ctltest.Answer{Status: http.StatusForbidden, Body: `{"error":"invalid_grant","error_description":"Unknown or invalid refresh token."}`}
			}
			renewals++
			return ctltest.Answer{Body: fmt.Sprintf(`{"access_token":%q,"refresh_token":"refresh-%d","expires_in":5400}`, jwt(fmt.Sprintf("renewed-%d", renewals), testTime.Add(90*time.Minute)), renewals)}
		}
		return ctltest.Answer{Status: http.StatusBadRequest, Body: `{"error":"unsupported_grant_type"}`}
	})
	h.fake.On(heads, http.StatusOK, headList)
	for _, id := range []string{"1000", "1001", "1002"} {
		h.fake.On(rows+id, http.StatusOK, rowList)
	}
	// REMA 1000 answers an id it does not know with 400 and nothing else.
	h.fake.On(rows+"4242", http.StatusBadRequest, "")
	pause = 0
	return h
}

// login stores a session. left is how long the access token has to live.
func (h *harness) login(left time.Duration) {
	h.t.Helper()
	m := session.Manager{Store: h.tokens}
	err := m.Save(session.Session{
		AccessToken:   jwt("old", testTime.Add(left)),
		AccessExpires: testTime.Add(left),
		RefreshToken:  "old-refresh",
		Extra:         map[string]string{"deviceId": "DEV-1"},
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) stored() session.Session {
	h.t.Helper()
	m := session.Manager{Store: h.tokens}
	s, _ := m.Load()
	return s
}

func (h *harness) program() *ctlkit.Program {
	app := &App{
		Client:  &rema.Client{HTTP: h.fake.Client(), AuthURL: h.fake.URL(), APIURL: h.fake.URL()},
		Session: &session.Manager{Store: h.tokens, LockPath: filepath.Join(h.lockDir, "renew.lock")},
		Pending: h.pending,
		APIKey:  h.apiKey,
		Getenv:  func(name string) string { return h.env[name] },
		Now:     func() time.Time { return testTime },
		Zone:    testZone,
	}
	return app.program(ctlkit.Build{Version: "1.2.3"}, os.DirFS("../../skills/"+Name))
}

func (h *harness) run(stdin string, args ...string) (code int, stdout, stderr string) {
	h.t.Helper()
	h.fake.Reset()
	return ctltest.Run(h.program(), stdin, args...)
}

func TestContract(t *testing.T) {
	ctltest.Contract(t, newHarness(t).program, "../../skills/"+Name+"/SKILL.md", "../../README.md")
}

func TestRefreshRenewsEveryTime(t *testing.T) {
	h := newHarness(t)
	h.login(time.Hour)
	ctltest.RefreshRenewsEveryTime(t, h.program, h.stored)
}

func TestLoginWithAPrintedURLAndTheCallback(t *testing.T) {
	h := newHarness(t)
	code, stdout, stderr := h.run("", "login", "--print-url", "--json")
	var printed loginURL
	ctltest.OneJSON(t, stdout, &printed)
	u, err := url.Parse(printed.URL)
	if code != 0 || err != nil || u.Path != "/authorize" || u.Query().Get("client_id") != rema.ClientID ||
		u.Query().Get("code_challenge_method") != "S256" || u.Query().Get("redirect_uri") != rema.RedirectURI ||
		u.Query().Get("audience") != "https://id-prod.reitanhub.no" || h.pending.Secret == "" {
		t.Fatalf("exit = %d, stderr = %q, url = %q", code, stderr, printed.URL)
	}
	if strings.Contains(stdout, "verifier") {
		t.Errorf("the verifier was printed: %s", stdout)
	}

	wrong := rema.RedirectURI + "?code=good-code&state=somebody-else"
	if code, _, stderr := h.run(wrong+"\n", "login", "--callback-stdin"); code != 4 || !strings.Contains(stderr, "another login") {
		t.Errorf("wrong state: exit = %d, stderr = %q", code, stderr)
	}

	callback := rema.RedirectURI + "?code=good-code&state=" + u.Query().Get("state")
	code, stdout, stderr = h.run(callback+"\n", "login", "--callback-stdin")
	got := h.stored()
	if code != 0 || !strings.HasPrefix(stdout, "Logged in.") || got.RefreshToken != "first-refresh" || got.Extra["deviceId"] == "" || h.pending.Secret != "" {
		t.Errorf("exit = %d, stdout = %q, stderr = %q, stored = %+v", code, stdout, stderr, got)
	}
}

func TestLoginWithoutAStartIsRefused(t *testing.T) {
	code, _, stderr := newHarness(t).run("https://x\n", "login", "--callback-stdin")
	if code != 2 || !strings.Contains(stderr, "no login has been started") {
		t.Errorf("exit = %d, stderr = %q", code, stderr)
	}
}

func TestLoginWithoutATerminalNamesTheFlag(t *testing.T) {
	code, _, stderr := newHarness(t).run("", "login")
	if code != 2 || !strings.Contains(stderr, "--callback") || !strings.Contains(stderr, "/authorize?") {
		t.Errorf("exit = %d, stderr = %q", code, stderr)
	}
}

func TestSetAPIKeyStoresAKeyAndRefusesAnythingElse(t *testing.T) {
	h := newHarness(t)
	h.apiKey.Secret = ""
	if code, _, stderr := h.run("not a key\n", "set-api-key", "--stdin"); code != 2 || h.apiKey.Secret != "" {
		t.Errorf("bad key: exit = %d, stderr = %q", code, stderr)
	}
	if code, stdout, _ := h.run(testKey+"\n", "set-api-key", "--stdin"); code != 0 || h.apiKey.Secret != testKey || strings.Contains(stdout, testKey) {
		t.Errorf("exit = %d, stdout = %q", code, stdout)
	}
}

func TestWithoutAnAPIKeyNothingIsSent(t *testing.T) {
	h := newHarness(t)
	h.login(time.Hour)
	h.apiKey.Secret = ""
	code, _, stderr := h.run("", "purchases")
	if code != 4 || !strings.Contains(stderr, "set-api-key") || len(h.fake.Calls) != 0 {
		t.Errorf("exit = %d, stderr = %q, sent = %s", code, stderr, h.fake.Sent())
	}
	h.env[envAPIKey] = testKey
	if code, _, _ := h.run("", "purchases"); code != 0 || h.fake.Calls[0].Header.Get("Ocp-Apim-Subscription-Key") != testKey {
		t.Errorf("with %s: exit = %d", envAPIKey, code)
	}
}

func TestPurchasesAsMarkdownNewestFirst(t *testing.T) {
	h := newHarness(t)
	h.login(time.Hour)
	code, stdout, stderr := h.run("", "purchases")
	want := "# Purchases\n\n3 purchases, 1065,51 kr in all\n\n" +
		"- 2026-11-24T20:54:00+01:00 REMA 1000 Testveien: 249,80 kr\n  id: 1001\n" +
		"- 2026-11-03T09:05:00+01:00 REMA 1000 Testveien: 774,60 kr\n  id: 1002\n" +
		"- 2025-05-02T18:18:49+01:00 REMA 1000 Prøvesenter: 41,11 kr\n  id: 1000\n"
	if code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	c := h.fake.Calls[0]
	if c.Header.Get("X-Device-ID") != "DEV-1" || c.Header.Get("Ocp-Apim-Subscription-Key") != testKey {
		t.Errorf("call = %+v", c)
	}
}

func TestPurchasesOfAMonthAndCutOff(t *testing.T) {
	h := newHarness(t)
	h.login(time.Hour)
	code, stdout, _ := h.run("", "purchases", "--year", "2026", "--month", "11", "--limit", "1", "--json")
	var list purchaseList
	ctltest.OneJSON(t, stdout, &list)
	if code != 0 || !list.Truncated || len(list.Items) != 1 || list.Items[0].ID != "1001" || list.Count != 2 || list.Total != 1024.4 || list.Period != "2026-11" {
		t.Errorf("exit = %d, list = %+v", code, list)
	}
	code, stdout, _ = h.run("", "purchases", "--year", "2025", "--json", "--fields", "id,total")
	if code != 0 || !strings.Contains(stdout, `"items": [`) || strings.Contains(stdout, "store") || !strings.Contains(stdout, `"id": "1000"`) {
		t.Errorf("2025: exit = %d, stdout = %s", code, stdout)
	}
}

func TestABadPeriodIsAUsageError(t *testing.T) {
	h := newHarness(t)
	h.login(time.Hour)
	for _, args := range [][]string{{"--month", "11"}, {"--year", "2026", "--month", "13"}, {"--year", "2027"}} {
		if code, _, _ := h.run("", append([]string{"purchases"}, args...)...); code != 2 || len(h.fake.Calls) != 0 {
			t.Errorf("%v: exit = %d, calls = %s", args, code, h.fake.Sent())
		}
	}
}

func TestReceiptHasEveryLine(t *testing.T) {
	h := newHarness(t)
	h.login(time.Hour)
	code, stdout, stderr := h.run("", "receipt", "1001")
	want := "# REMA 1000 Testveien, 2026-11-24T20:54:00+01:00\n\n" +
		"- LETTMELK 1L: 43,80 kr (2 at 21,90 kr)\n" +
		"- BANANER LØSVEKT: 22,14 kr (0.988 kg at 24,90 kr), 2,46 kr off\n" +
		"- BRUS 0,5L: 31,90 kr, 0,53 kr off, with 3,00 kr deposit\n\n" +
		"Total: 249,80 kr, of which discount 2,99 kr\nBonus: 2,50 kr\nid: 1001\n"
	if code != 0 || stdout != want || h.fake.Sent() != heads+", "+rows+"1001" {
		t.Errorf("exit = %d, stdout = %q, stderr = %q, sent = %s", code, stdout, stderr, h.fake.Sent())
	}
	code, stdout, _ = h.run("", "receipt", "1001", "--json")
	var r rema.Receipt
	ctltest.OneJSON(t, stdout, &r)
	if code != 0 || len(r.Lines) != 3 || r.Lines[1].Group != "" || r.Lines[0].EAN != "7000000000001" || r.Lines[1].Discount != 2.46 || r.Store != "REMA 1000 Testveien" {
		t.Errorf("json: exit = %d, receipt = %+v", code, r)
	}
}

func TestAnUnknownReceiptIsNotFound(t *testing.T) {
	h := newHarness(t)
	h.login(time.Hour)
	for _, id := range []string{"4242", "nope"} {
		code, stdout, _ := h.run("", "receipt", id, "--json")
		var doc ctltest.ErrorDocument
		ctltest.OneJSON(t, stdout, &doc)
		if code != 3 || doc.Error.Kind != "not_found" || doc.Error.Hint != `run "remactl purchases" to see the ids.` || h.fake.Sent() != heads {
			t.Errorf("%s: exit = %d, error = %+v, sent = %s", id, code, doc.Error, h.fake.Sent())
		}
	}
}

func TestExportFetchesEveryReceiptOfThePeriod(t *testing.T) {
	h := newHarness(t)
	h.login(time.Hour)
	code, stdout, stderr := h.run("", "export", "--year", "2026")
	var out exported
	ctltest.OneJSON(t, stdout, &out)
	if code != 0 || len(out.Receipts) != 2 || out.Receipts[1].ID != "1002" || len(out.Receipts[0].Lines) != 3 || out.Receipts[0].Discount != 2.99 ||
		h.fake.Sent() != heads+", "+rows+"1001, "+rows+"1002" {
		t.Errorf("exit = %d, stderr = %q, sent = %s, receipts = %d", code, stderr, h.fake.Sent(), len(out.Receipts))
	}
	code, stdout, _ = h.run("", "export")
	ctltest.OneJSON(t, stdout, &out)
	if code != 0 || len(out.Receipts) != 3 {
		t.Errorf("everything: exit = %d, receipts = %d", code, len(out.Receipts))
	}
}

func TestWithoutALoginNothingIsSent(t *testing.T) {
	h := newHarness(t)
	code, _, stderr := h.run("", "purchases")
	if code != 4 || stderr != "Error: not logged in\nHint: run \"remactl login\", or set REMACTL_TOKEN.\n" || len(h.fake.Calls) != 0 {
		t.Errorf("exit = %d, stderr = %q, calls = %s", code, stderr, h.fake.Sent())
	}
	h.env[envToken] = "env-token"
	if code, _, _ := h.run("", "purchases"); code != 0 || h.fake.Calls[0].Token != "env-token" {
		t.Errorf("with %s: exit = %d, sent = %s", envToken, code, h.fake.Sent())
	}
}

func TestAnAccessTokenAboutToRunOutIsRenewedFirst(t *testing.T) {
	h := newHarness(t)
	h.login(2 * time.Minute)
	code, _, stderr := h.run("", "purchases")
	if code != 0 || h.fake.Sent() != renewal+", "+heads || !strings.HasSuffix(h.fake.Calls[1].Token, ".renewed-1") {
		t.Fatalf("exit = %d, stderr = %q, sent = %s", code, stderr, h.fake.Sent())
	}
	if got := h.stored(); got.RefreshToken != "refresh-1" || got.Extra["deviceId"] != "DEV-1" {
		t.Errorf("stored = %+v", got)
	}
}

func TestATokenREMARefusesIsRenewedAndTheRequestSentAgain(t *testing.T) {
	h := newHarness(t)
	h.login(time.Hour)
	h.fake.Handle(heads, func(c ctltest.Call) ctltest.Answer {
		if strings.HasSuffix(c.Token, ".old") {
			return ctltest.Answer{Status: http.StatusUnauthorized, Body: `{ "statusCode": 401, "message": "Not authorized" }`}
		}
		return ctltest.Answer{Body: headList}
	})
	if code, _, stderr := h.run("", "purchases"); code != 0 || h.fake.Sent() != heads+", "+renewal+", "+heads {
		t.Errorf("exit = %d, stderr = %q, sent = %s", code, stderr, h.fake.Sent())
	}
}

func TestADeadRefreshTokenSaysToLogInAgain(t *testing.T) {
	h := newHarness(t)
	h.login(-time.Hour)
	m := session.Manager{Store: h.tokens}
	s := h.stored()
	s.RefreshToken = "dead-refresh"
	if err := m.Save(s); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := h.run("", "purchases")
	if code != 4 || !strings.Contains(stderr, "run \"remactl login\" again.") {
		t.Errorf("exit = %d, stderr = %q", code, stderr)
	}
}

func TestStatusLogoutAndRefresh(t *testing.T) {
	h := newHarness(t)
	h.login(time.Hour)
	code, stdout, _ := h.run("", "status")
	if code != 0 || !strings.HasPrefix(stdout, "Logged in.\nAccess token until: 2026-11-27T16:00:00+01:00\n") || len(h.fake.Calls) != 0 {
		t.Errorf("status: exit = %d, stdout = %q", code, stdout)
	}
	code, stdout, _ = h.run("", "refresh", "--json")
	var status loginStatus
	ctltest.OneJSON(t, stdout, &status)
	if code != 0 || h.fake.Sent() != renewal || !status.LoggedIn || !status.Renewable || !status.APIKey {
		t.Errorf("refresh: exit = %d, sent = %s, status = %+v", code, h.fake.Sent(), status)
	}
	if code, _, _ := h.run("", "logout"); code != 0 || h.tokens.Secret != "" || h.apiKey.Secret != testKey {
		t.Errorf("logout: exit = %d", code)
	}
	h.apiKey.Secret = ""
	if _, stdout, _ = h.run("", "status"); stdout != "Not logged in. Run \"remactl login\".\nNo subscription key is stored. Run \"remactl set-api-key\", or set REMACTL_API_KEY.\n" {
		t.Errorf("not logged in: %q", stdout)
	}
}

// A login moves to another machine through a pipe, whole and without a
// word to REMA 1000, and leaves the machine it came from. The subscription
// key is not part of it.
func TestALoginMovesToAnotherMachine(t *testing.T) {
	from, to := newHarness(t), newHarness(t)
	from.login(time.Hour)
	sent := from.stored()
	key := from.apiKey.Secret

	code, line, stderr := from.run("", "login", "move")
	if code != 0 || from.tokens.Secret != "" || strings.Contains(stderr, sent.RefreshToken) || !strings.Contains(stderr, "If receiving fails, log in again there.") {
		t.Fatalf("move: exit = %d, stderr = %q, left behind = %q", code, stderr, from.tokens.Secret)
	}
	if key != "" && (strings.Contains(line, key) || from.apiKey.Secret != key) {
		t.Error("the subscription key went with the login")
	}
	code, stdout, stderr := to.run(line, "login", "receive")
	if code != 0 || !strings.HasPrefix(stdout, "Received the login.") || strings.Contains(stdout+stderr, sent.RefreshToken) {
		t.Errorf("receive: exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if got := to.stored(); got.RefreshToken != sent.RefreshToken || got.AccessToken != sent.AccessToken || got.Extra["deviceId"] != "DEV-1" {
		t.Errorf("received = %+v", got)
	}
	if len(from.fake.Calls)+len(to.fake.Calls) != 0 {
		t.Errorf("the move called REMA 1000: %s %s", from.fake.Sent(), to.fake.Sent())
	}
	if _, stdout, _ = to.run("", "status"); !strings.HasPrefix(stdout, "Logged in.") {
		t.Errorf("status after receive: %q", stdout)
	}
	if code, _, stderr = to.run(line, "login", "receive"); code != 5 || !strings.Contains(stderr, "--replace") {
		t.Errorf("a second receive: exit = %d, stderr = %q", code, stderr)
	}
}
