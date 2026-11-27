// Package rema is the client for the API behind the REMA 1000 app, Æ.
package rema

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/langtind/ctlkit"
	"github.com/langtind/ctlkit/httpx"
	"github.com/langtind/ctlkit/session"
)

const (
	service = "REMA 1000"

	// ClientID is the public Auth0 client of the Æ app. It has no secret:
	// the app logs in with PKCE.
	ClientID = "yh5JSburNiTWpprqNwrv4Qr28dUHEdXv"
	// RedirectURI is where Auth0 sends the browser after the login. In a
	// desktop browser the page does not load, and the code is in its address.
	RedirectURI = "https://auth.id.reitanhub.no/ios/no.rema.bella/callback"
	audience    = "https://id-prod.reitanhub.no"
	scope       = "openid offline_access"

	// appVersion is the version of the app the requests say they come from.
	appVersion = "5.0.6.1320"
)

// Client talks to two hosts: AuthURL for the login and APIURL for the
// purchases. Tests point both at one fake service.
type Client struct {
	HTTP      *http.Client
	AuthURL   string
	APIURL    string
	UserAgent string
	// Token is the access token, and APIKey the subscription key of the
	// app's API gateway, which every request needs besides the token.
	Token    string
	APIKey   string
	DeviceID string
	// Renew returns a new token after the service refused Token with a 401.
	// The request is then sent once more. Nil means a 401 is final.
	Renew func(ctx context.Context) (string, error)
}

func NewClient() *Client {
	return &Client{HTTP: httpx.NewClient(), AuthURL: "https://auth.id.reitanhub.no", APIURL: "https://api.rema.no"}
}

// Pending is a login that was started and waits for the address the
// browser ended on.
type Pending struct {
	Verifier string `json:"verifier"`
	State    string `json:"state"`
	DeviceID string `json:"deviceId"`
}

// StartLogin returns the address to open in a browser, and what the end of
// the login needs.
func (c *Client) StartLogin() (string, Pending, error) {
	verifier, err := random(32)
	if err != nil {
		return "", Pending{}, err
	}
	state, err := random(16)
	if err != nil {
		return "", Pending{}, err
	}
	device, err := NewDeviceID()
	if err != nil {
		return "", Pending{}, err
	}
	sum := sha256.Sum256([]byte(verifier))
	query := url.Values{
		"client_id":             {ClientID},
		"redirect_uri":          {RedirectURI},
		"response_type":         {"code"},
		"scope":                 {scope},
		"audience":              {audience},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	return c.AuthURL + "/authorize?" + query.Encode(), Pending{Verifier: verifier, State: state, DeviceID: device}, nil
}

// FinishLogin trades the code in the address the browser ended on for a
// session.
func (c *Client) FinishLogin(ctx context.Context, pending Pending, callback string) (session.Session, error) {
	u, err := url.Parse(strings.TrimSpace(callback))
	if err != nil {
		return session.Session{}, ctlkit.Usagef("that is not an address: %v", err)
	}
	q := u.Query()
	if q.Get("error") != "" {
		return session.Session{}, ctlkit.Authf("the login was refused: %s", q.Get("error_description")).WithHint("start the login again.")
	}
	if q.Get("code") == "" {
		return session.Session{}, ctlkit.Usagef("that address has no code in it").
			WithHint("give the whole address of the page the browser ended on, which starts with %s?code=", RedirectURI)
	}
	if q.Get("state") != pending.State {
		return session.Session{}, ctlkit.Authf("that address belongs to another login").WithHint("start the login again, and give the address from that browser.")
	}
	s, err := c.token(ctx, map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     ClientID,
		"code":          q.Get("code"),
		"code_verifier": pending.Verifier,
		"redirect_uri":  RedirectURI,
	})
	if err != nil {
		return session.Session{}, err
	}
	s.Extra = map[string]string{"deviceId": pending.DeviceID}
	return s, nil
}

// RenewSession trades a refresh token for a new session. When Auth0 hands
// out a new refresh token, the session manager stores it in place of the
// old one, and keeps the old one when it does not.
func (c *Client) RenewSession(ctx context.Context, refreshToken string) (session.Session, error) {
	return c.token(ctx, map[string]string{
		"grant_type":    "refresh_token",
		"client_id":     ClientID,
		"refresh_token": refreshToken,
	})
}

type tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

func (c *Client) token(ctx context.Context, body map[string]string) (session.Session, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return session.Session{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.AuthURL+"/oauth/token", bytes.NewReader(data))
	if err != nil {
		return session.Session{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	answer, err := httpx.Do(c.HTTP, req, service, c.UserAgent)
	if err != nil {
		// Auth0 answers 403 invalid_grant to a code or a refresh token it no
		// longer knows.
		if s := httpx.Status(err); s == http.StatusForbidden || s == http.StatusBadRequest {
			return session.Session{}, ctlkit.Authf("%w", err)
		}
		return session.Session{}, err
	}
	var t tokens
	if err := json.Unmarshal(answer, &t); err != nil || t.AccessToken == "" {
		return session.Session{}, ctlkit.Authf("%s gave no access token", service)
	}
	s := session.Session{AccessToken: t.AccessToken, RefreshToken: t.RefreshToken, AccessExpires: session.JWTExpiry(t.AccessToken)}
	if s.AccessExpires.IsZero() && t.ExpiresIn > 0 {
		s.AccessExpires = time.Now().Add(time.Duration(t.ExpiresIn) * time.Second)
	}
	return s, nil
}

// Payment is one way a purchase was paid, such as a card.
type Payment struct {
	Means  string  `json:"means"`
	Amount float64 `json:"amount"`
}

// Purchase is one purchase in the list.
type Purchase struct {
	ID         string    `json:"id"`
	Time       string    `json:"time"`
	Store      string    `json:"store"`
	StoreID    string    `json:"storeId"`
	Receipt    string    `json:"receiptNumber"`
	Total      float64   `json:"total"`
	Bonus      float64   `json:"bonus"`
	ScanAndPay bool      `json:"scanAndPay"`
	Payments   []Payment `json:"payments"`
}

type paymentJSON struct {
	Means  string  `json:"meansOfPaymentDesc"`
	Amount float64 `json:"amount"`
}

// Purchases lists every purchase the member is known for, newest first.
// REMA 1000 answers with the whole history in one list.
func (c *Client) Purchases(ctx context.Context, zone *time.Location) ([]Purchase, error) {
	var answer struct {
		Transactions []struct {
			ID           json.Number   `json:"id"`
			PurchaseDate int64         `json:"purchaseDate"`
			StoreID      string        `json:"storeId"`
			StoreName    string        `json:"storeName"`
			Amount       float64       `json:"amount"`
			Bonus        float64       `json:"bonusPointsDecimal"`
			ReceiptNbr   string        `json:"receiptNbr"`
			ScanAndPay   bool          `json:"scanAndPay"`
			Payments     []paymentJSON `json:"transactionPayments"`
		} `json:"transactions"`
	}
	if err := c.do(ctx, "/v1/bella/transaction/v2/heads", &answer); err != nil {
		return nil, err
	}
	out := []Purchase{}
	for _, t := range answer.Transactions {
		p := Purchase{
			ID: t.ID.String(), Time: time.UnixMilli(t.PurchaseDate).In(zone).Format(time.RFC3339),
			Store: t.StoreName, StoreID: t.StoreID, Receipt: t.ReceiptNbr, Total: t.Amount, Bonus: t.Bonus,
			ScanAndPay: t.ScanAndPay, Payments: []Payment{},
		}
		for _, pay := range t.Payments {
			p.Payments = append(p.Payments, Payment(pay))
		}
		out = append(out, p)
	}
	// RFC 3339 times in one zone sort as text.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time > out[j].Time })
	return out, nil
}

// Line is one line of a receipt. Price is what was paid for the line,
// after its discount and with the deposit. Discount is what was taken off,
// as a positive amount.
type Line struct {
	Name      string  `json:"name"`
	Product   string  `json:"product,omitempty"`
	Size      string  `json:"size,omitempty"`
	EAN       string  `json:"ean,omitempty"`
	Group     string  `json:"group,omitempty"`
	GroupCode string  `json:"groupCode,omitempty"`
	Pieces    int     `json:"pieces"`
	Quantity  float64 `json:"quantity"`
	Unit      string  `json:"unit,omitempty"`
	UnitPrice float64 `json:"unitPrice"`
	Price     float64 `json:"price"`
	Discount  float64 `json:"discount,omitempty"`
	Deposit   float64 `json:"deposit,omitempty"`
}

// Receipt is one purchase with its lines.
type Receipt struct {
	Purchase
	Discount float64 `json:"discount"`
	Lines    []Line  `json:"lines"`
}

// Lines fetches the lines of one purchase. REMA 1000 answers an id it does
// not know with 400 and an empty body.
func (c *Client) Lines(ctx context.Context, id string) ([]Line, error) {
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return nil, ctlkit.NotFoundf("%s has no purchase with the id %q", service, id)
	}
	var answer struct {
		Rows []struct {
			Description string  `json:"productDescription"`
			Product     string  `json:"prodtxt1"`
			Size        string  `json:"prodtxt2"`
			EAN         string  `json:"prodtxt3"`
			Group       string  `json:"productGroupDescription"`
			GroupCode   string  `json:"productGroupCode"`
			Pieces      int     `json:"pieces"`
			Volume      float64 `json:"volume"`
			Unit        string  `json:"unit"`
			UnitPrice   float64 `json:"unitPrice"`
			Amount      float64 `json:"amount"`
			Discount    float64 `json:"discount"`
			Deposit     float64 `json:"deposit"`
		} `json:"rows"`
	}
	err := c.do(ctx, "/v1/bella/transaction/v2/rows/"+id, &answer)
	if s := httpx.Status(err); s == http.StatusBadRequest || s == http.StatusNotFound {
		return nil, ctlkit.NotFoundf("%s has no purchase with the id %q", service, id)
	}
	if err != nil {
		return nil, err
	}
	out := []Line{}
	for _, r := range answer.Rows {
		group := r.Group
		if group == r.GroupCode {
			// A group without a name has its code in the name.
			group = ""
		}
		out = append(out, Line{
			Name: r.Description, Product: r.Product, Size: r.Size, EAN: r.EAN, Group: group, GroupCode: r.GroupCode,
			Pieces: r.Pieces, Quantity: r.Volume, Unit: r.Unit, UnitPrice: r.UnitPrice, Price: r.Amount,
			Discount: -r.Discount, Deposit: r.Deposit,
		})
	}
	return out, nil
}

// NewReceipt puts a purchase and its lines together.
func NewReceipt(p Purchase, lines []Line) *Receipt {
	r := &Receipt{Purchase: p, Lines: lines}
	for _, l := range lines {
		r.Discount += l.Discount
	}
	r.Discount = math.Round(r.Discount*100) / 100
	return r
}

func (c *Client) do(ctx context.Context, path string, into any) error {
	send := func() error {
		answer, err := c.get(ctx, path)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(answer, into); err != nil {
			return fmt.Errorf("%s: read the answer to %s: %w", service, path, err)
		}
		return nil
	}
	err := send()
	if httpx.Status(err) != http.StatusUnauthorized || c.Renew == nil {
		return err
	}
	token, renewErr := c.Renew(ctx)
	if renewErr != nil {
		return renewErr
	}
	c.Token = token
	return send()
}

func (c *Client) get(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.APIURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Ocp-Apim-Subscription-Key", c.APIKey)
	req.Header.Set("X-App", "Bella")
	req.Header.Set("X-App-Version", appVersion)
	req.Header.Set("X-Platform", "iOS")
	if c.DeviceID != "" {
		req.Header.Set("X-Device-ID", c.DeviceID)
	}
	return httpx.Do(c.HTTP, req, service, c.UserAgent)
}

func random(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// NewDeviceID is a new random UUID, which the app sends in X-Device-ID.
func NewDeviceID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%X-%X-%X-%X-%X", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
