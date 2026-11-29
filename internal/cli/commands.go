package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/langtind/ctlkit"
	"github.com/langtind/ctlkit/keystore"
	"github.com/langtind/ctlkit/session"

	"github.com/langtind/remactl/internal/rema"
)

const (
	defaultLimit = 50
	maxLimit     = 1000
)

// pause is the wait between two receipts in export, to be polite to REMA 1000.
var pause = 300 * time.Millisecond

var (
	yearFlag  = ctlkit.Flag{Name: "year", Kind: ctlkit.Int, Value: "year", Help: "only purchases from this year"}
	monthFlag = ctlkit.Flag{Name: "month", Kind: ctlkit.Int, Value: "month", Help: "with --year, only purchases from this month, 1 to 12"}
)

// commands is the command table, the single description of the command
// line. Add a command or a flag here and nowhere else.
func (a *App) commands() []ctlkit.Command {
	return []ctlkit.Command{
		{
			Name:    "login",
			Summary: "Log in with the login page of the REMA 1000 app and store the login",
			Long:    loginSteps,
			Flags: []ctlkit.Flag{
				{Name: "print-url", Kind: ctlkit.Bool, Help: "start a login and print the address to open, for a browser driven by an agent"},
				{Name: "callback-stdin", Kind: ctlkit.Bool, Help: "finish a login started with --print-url, with the address the browser ended on from stdin"},
				{Name: "callback", Kind: ctlkit.String, Value: "address", Help: "the address the browser ended on"},
				ctlkit.JSONFlag,
			},
			Run: a.login,
		},
		// A login is moved to a server, never copied: REMA 1000 ends a
		// login whose old refresh token is used again.
		session.MoveCommand(a.Session, Name),
		session.ReceiveCommand(a.Session, Name),
		{
			Name:    "set-api-key",
			Summary: "Store the subscription key of the app's API gateway",
			Long:    "Every request to the API needs the key the app sends in Ocp-Apim-Subscription-Key, besides the login. It is the same for every user of the app. Pipe it in with --stdin, or type it at the prompt.",
			Flags:   []ctlkit.Flag{{Name: "stdin", Kind: ctlkit.Bool, Help: "read the key from stdin"}},
			Run:     a.setAPIKey,
		},
		{
			Name:    "logout",
			Summary: "Remove the stored login",
			Run:     a.logout,
		},
		{
			Name:    "status",
			Summary: "Show whether a login is stored and how long it lasts, without calling REMA 1000",
			Flags:   []ctlkit.Flag{ctlkit.JSONFlag},
			Run:     a.status,
		},
		{
			Name:    "refresh",
			Summary: "Renew the stored login now",
			Flags:   []ctlkit.Flag{ctlkit.JSONFlag},
			Run:     a.refresh,
		},
		{
			Name:    "purchases",
			Summary: "List the purchases, newest first",
			Long:    "Lists every purchase made with the member card: time, store and total. REMA 1000 answers with the whole history at once, and --year and --month only narrow what is shown. The id of each purchase is what receipt takes.",
			Flags:   []ctlkit.Flag{yearFlag, monthFlag, ctlkit.LimitFlag(defaultLimit, maxLimit), ctlkit.JSONFlag, ctlkit.FieldsFlag},
			Run:     a.purchases,
		},
		{
			Name:    "receipt",
			Summary: "Show one receipt with every line",
			Args:    []ctlkit.Arg{{Name: "purchase-id", Required: true, Help: "the id, as purchases prints it"}},
			Flags:   []ctlkit.Flag{ctlkit.JSONFlag, ctlkit.FieldsFlag},
			Run:     a.receipt,
		},
		{
			Name:    "export",
			Summary: "Print every receipt, with its lines, as one JSON document",
			Long:    "Fetches the purchases and then each receipt, one request at a time. Give --year, and --month with it, to export part of the history.",
			Flags:   []ctlkit.Flag{yearFlag, monthFlag},
			Run:     a.export,
		},
	}
}

const loginSteps = `The REMA 1000 app logs in with a phone number and a code sent by SMS, and may ask for a code sent by email, on its own login page. Nothing secret passes through ` + Name + `. Log in with the phone number: the Vipps button does not work outside the app.

In a terminal: "` + Name + ` login" prints an address. Open it, log in, and paste the address of the page the browser ends on. That page does not load, which is expected: the code is in its address.

For an agent driving a browser: "` + Name + ` login --print-url --json" prints the address and keeps the rest of the login in the store. Open it with "playwright-cli open <url> --headed", let the user log in, read the address with "playwright-cli --raw eval location.href", and pipe it to "` + Name + ` login --callback-stdin".

The login is kept in the system keyring, or in an encrypted file on a server (see the README), and renews itself. "--profile <name>" keeps a second login apart, such as another person's account. REMA 1000 hands out a new refresh token at every renewal and ends the login when an old one is used again, so a login is never copied to another machine: "` + Name + ` login move" moves it. The API also needs the app's subscription key, stored once with "` + Name + ` set-api-key".`

type loginURL struct {
	URL string `json:"url"`
}

func (a *App) login(ctx context.Context, c *ctlkit.Call) error {
	switch {
	case c.Bool("print-url") && (c.Bool("callback-stdin") || c.Given("callback")):
		return ctlkit.Usagef("--print-url starts a login, and takes no callback")
	case c.Bool("print-url"):
		address, pending, err := a.Client.StartLogin()
		if err != nil {
			return err
		}
		data, err := json.Marshal(pending)
		if err != nil {
			return err
		}
		if err := a.Pending.Set(string(data)); err != nil {
			return fmt.Errorf("keep the started login: %w", err)
		}
		return c.Print(loginURL{URL: address}, func(w io.Writer) {
			fmt.Fprintf(w, "Open this address and log in:\n%s\n\nThen run \"%s login --callback-stdin\" with the address the browser ended on.\n", address, Name)
		})
	case c.Bool("callback-stdin"), c.Given("callback"):
		pending, err := a.pending()
		if err != nil {
			return err
		}
		callback := c.String("callback")
		if c.Bool("callback-stdin") {
			if callback, err = c.ReadLine(); err != nil {
				return fmt.Errorf("read the address: %w", err)
			}
		}
		return a.finish(ctx, c, pending, callback)
	}

	address, pending, err := a.Client.StartLogin()
	if err != nil {
		return err
	}
	c.Note("Open this address and log in:\n%s\n", address)
	callback, err := c.Ask("Address the browser ended on", "callback")
	if err != nil {
		return err
	}
	return a.finish(ctx, c, pending, callback)
}

func (a *App) pending() (rema.Pending, error) {
	var pending rema.Pending
	data, err := a.Pending.Get()
	if errors.Is(err, keystore.ErrNotFound) || data == "" {
		return pending, ctlkit.Usagef("no login has been started").WithHint(`run "%s login --print-url" first.`, Name)
	}
	if err != nil {
		return pending, err
	}
	return pending, json.Unmarshal([]byte(data), &pending)
}

func (a *App) finish(ctx context.Context, c *ctlkit.Call, pending rema.Pending, callback string) error {
	login, err := a.Client.FinishLogin(ctx, pending, callback)
	if err != nil {
		return err
	}
	if err := a.Pending.Delete(); err != nil && !errors.Is(err, keystore.ErrNotFound) {
		c.Note("could not remove the started login: %v", err)
	}
	if err := a.Session.Save(login); err != nil {
		return fmt.Errorf("store the login: %w", err)
	}
	if a.Getenv(envToken) != "" {
		c.Note("%s is set and takes precedence over the stored login.", envToken)
	}
	fmt.Fprintf(c.Stdout, "Logged in. The login is in %s, and renews itself.\n", keystore.Describe(Name))
	if _, err := a.apiKey(); err != nil {
		c.Note("No subscription key is stored yet. Run \"%s set-api-key\" before the first purchases.", Name)
	}
	return nil
}

func (a *App) setAPIKey(ctx context.Context, c *ctlkit.Call) error {
	key, err := c.Secret("Subscription key", "stdin")
	if err != nil {
		return err
	}
	if len(key) != 32 || strings.Trim(key, "0123456789abcdef") != "" {
		return ctlkit.Usagef("that is not a subscription key").WithHint("the key is 32 characters, 0 to 9 and a to f.")
	}
	if err := a.APIKey.Set(key); err != nil {
		return fmt.Errorf("store the key: %w", err)
	}
	fmt.Fprintf(c.Stdout, "Stored the subscription key in %s. Every profile uses it.\n", keystore.Describe(Name))
	return nil
}

func (a *App) logout(ctx context.Context, c *ctlkit.Call) error {
	if err := a.Session.Clear(); err != nil {
		return fmt.Errorf("remove the login: %w", err)
	}
	if a.Getenv(envToken) != "" {
		c.Note("%s is still set and keeps working.", envToken)
	}
	fmt.Fprintln(c.Stdout, "Removed the stored login. The subscription key is kept.")
	return nil
}

// loginStatus is what status and refresh print.
type loginStatus struct {
	LoggedIn bool `json:"loggedIn"`
	// Source is "keyring" or "file", where the login is stored, or
	// "environment" when the variable is set.
	Source string `json:"source,omitempty"`
	// Profile is the profile the login is kept under.
	Profile string `json:"profile"`
	// AccessExpires is when the access token runs out. It is renewed
	// before then with the refresh token.
	AccessExpires string `json:"accessExpires,omitempty"`
	Renewable     bool   `json:"renewable"`
	APIKey        bool   `json:"apiKey"`
}

func (a *App) loginStatus() (loginStatus, error) {
	_, keyErr := a.apiKey()
	if strings.TrimSpace(a.Getenv(envToken)) != "" {
		return loginStatus{LoggedIn: true, Source: "environment", APIKey: keyErr == nil}, nil
	}
	login, err := a.Session.Load()
	if errors.Is(err, session.ErrNotLoggedIn) {
		return loginStatus{APIKey: keyErr == nil}, nil
	}
	if err != nil {
		return loginStatus{}, err
	}
	status := loginStatus{Source: a.storeKind(), Renewable: login.RefreshToken != "", APIKey: keyErr == nil}
	if !login.AccessExpires.IsZero() {
		status.AccessExpires = login.AccessExpires.UTC().Format(time.RFC3339)
	}
	status.LoggedIn = status.Renewable || login.AccessExpires.IsZero() || a.Now().Before(login.AccessExpires)
	return status, nil
}

func (a *App) status(ctx context.Context, c *ctlkit.Call) error {
	status, err := a.loginStatus()
	if err != nil {
		return err
	}
	status.Profile = keystore.CurrentProfile(Name)
	return c.Print(status, func(w io.Writer) { a.renderStatus(w, status) })
}

func (a *App) refresh(ctx context.Context, c *ctlkit.Call) error {
	if strings.TrimSpace(a.Getenv(envToken)) != "" {
		return ctlkit.Usagef("%s is set, and a token from the environment cannot be renewed", envToken)
	}
	login, err := a.Session.Load()
	if err != nil {
		return loginError(err)
	}
	if _, err := a.Session.Refresh(ctx, login.AccessToken); err != nil {
		return loginError(err)
	}
	return a.status(ctx, c)
}

// period reads --year and --month into the start of a time to keep, such
// as "2026" or "2026-11". Empty keeps everything.
func (a *App) period(c *ctlkit.Call) (string, error) {
	now := a.Now().In(a.Zone)
	if c.Given("month") && !c.Given("year") {
		return "", ctlkit.Usagef("--month needs --year")
	}
	if !c.Given("year") {
		return "", nil
	}
	year := c.Int("year")
	if year < 2000 || year > now.Year() {
		return "", ctlkit.Usagef("--year takes 2000 to %d, not %d", now.Year(), year)
	}
	if !c.Given("month") {
		return strconv.Itoa(year), nil
	}
	month := c.Int("month")
	if month < 1 || month > 12 {
		return "", ctlkit.Usagef("--month takes 1 to 12, not %d", month)
	}
	return fmt.Sprintf("%d-%02d", year, month), nil
}

func within(list []rema.Purchase, period string) []rema.Purchase {
	out := []rema.Purchase{}
	for _, p := range list {
		if strings.HasPrefix(p.Time, period) {
			out = append(out, p)
		}
	}
	return out
}

// purchaseList is what purchases prints. Total is the sum of every purchase
// in the period, also those cut off by --limit, which Truncated tells.
type purchaseList struct {
	Period    string          `json:"period,omitempty"`
	Count     int             `json:"count"`
	Total     float64         `json:"total"`
	Items     []rema.Purchase `json:"items"`
	Truncated bool            `json:"truncated"`
}

func (a *App) purchases(ctx context.Context, c *ctlkit.Call) error {
	period, err := a.period(c)
	if err != nil {
		return err
	}
	limit := c.Int("limit")
	if limit < 1 || limit > maxLimit {
		return ctlkit.Usagef("--limit takes 1 to %d, not %d", maxLimit, limit)
	}
	if err := a.authorize(ctx); err != nil {
		return err
	}
	all, err := a.Client.Purchases(ctx, a.Zone)
	if err != nil {
		return err
	}
	kept := within(all, period)
	list := purchaseList{Period: period, Count: len(kept), Items: kept}
	for _, p := range kept {
		list.Total += p.Total
	}
	list.Total = math.Round(list.Total*100) / 100
	if len(kept) > limit {
		list.Items, list.Truncated = kept[:limit], true
	}
	return c.Print(list, func(w io.Writer) { renderPurchases(w, list) })
}

func (a *App) receipt(ctx context.Context, c *ctlkit.Call) error {
	id := strings.TrimSpace(c.Arg(0))
	if err := a.authorize(ctx); err != nil {
		return err
	}
	// The lines come without the store and the time, which are in the list.
	all, err := a.Client.Purchases(ctx, a.Zone)
	if err != nil {
		return err
	}
	var head *rema.Purchase
	for i := range all {
		if all[i].ID == id {
			head = &all[i]
		}
	}
	if head == nil {
		return withIDHint(ctlkit.NotFoundf("REMA 1000 has no purchase with the id %q", id))
	}
	lines, err := a.Client.Lines(ctx, id)
	if err != nil {
		return withIDHint(err)
	}
	r := rema.NewReceipt(*head, lines)
	return c.Print(r, func(w io.Writer) { renderReceipt(w, r) })
}

// exported is what export prints.
type exported struct {
	Period   string          `json:"period,omitempty"`
	Receipts []*rema.Receipt `json:"receipts"`
}

func (a *App) export(ctx context.Context, c *ctlkit.Call) error {
	period, err := a.period(c)
	if err != nil {
		return err
	}
	if err := a.authorize(ctx); err != nil {
		return err
	}
	all, err := a.Client.Purchases(ctx, a.Zone)
	if err != nil {
		return err
	}
	kept := within(all, period)
	c.Note("%d purchases", len(kept))
	out := exported{Period: period, Receipts: []*rema.Receipt{}}
	for _, p := range kept {
		time.Sleep(pause)
		lines, err := a.Client.Lines(ctx, p.ID)
		if err != nil {
			return fmt.Errorf("receipt %s: %w", p.ID, err)
		}
		out.Receipts = append(out.Receipts, rema.NewReceipt(p, lines))
	}
	return c.PrintJSON(out)
}

// withIDHint tells where the ids come from when REMA 1000 does not know one.
func withIDHint(err error) error {
	if ctlkit.KindOf(err) != ctlkit.KindNotFound {
		return err
	}
	return ctlkit.NotFoundf("%w", err).WithHint(`run "%s purchases" to see the ids.`, Name)
}

// money writes an amount the Norwegian way, with a comma.
func money(f float64) string {
	return strings.Replace(strconv.FormatFloat(f, 'f', 2, 64), ".", ",", 1)
}

// storeKind is where a stored login is: "keyring" or "file".
func (a *App) storeKind() string {
	if config, err := keystore.ConfigFrom(a.Getenv, Name); err == nil {
		return string(config.Kind)
	}
	return "keyring"
}
