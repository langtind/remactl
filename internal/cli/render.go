package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/langtind/ctlkit/keystore"

	"github.com/langtind/remactl/internal/rema"
)

// Output is Markdown, which reads well both in a terminal and when an agent
// relays it into a chat. What the service returned is printed on one line,
// so that a line break in a name cannot pass for structure.

func renderPurchases(w io.Writer, list purchaseList) {
	title := "# Purchases"
	if list.Period != "" {
		title += " " + list.Period
	}
	fmt.Fprintln(w, title)
	if list.Count == 0 {
		fmt.Fprintln(w, "\nNo purchases.")
		return
	}
	fmt.Fprintf(w, "\n%d purchases, %s kr in all\n\n", list.Count, money(list.Total))
	for _, p := range list.Items {
		fmt.Fprintf(w, "- %s %s: %s kr\n", p.Time, oneLine(p.Store), money(p.Total))
		field(w, "id", p.ID)
	}
	if list.Truncated {
		fmt.Fprintln(w, "\nThere are more. Raise --limit to see them.")
	}
}

func renderReceipt(w io.Writer, r *rema.Receipt) {
	fmt.Fprintf(w, "# %s, %s\n\n", oneLine(r.Store), r.Time)
	for _, l := range r.Lines {
		line := fmt.Sprintf("- %s: %s kr", oneLine(l.Name), money(l.Price))
		if q := quantity(l); q != "" {
			line += " (" + q + ")"
		}
		if l.Discount != 0 {
			line += fmt.Sprintf(", %s kr off", money(l.Discount))
		}
		if l.Deposit != 0 {
			line += fmt.Sprintf(", with %s kr deposit", money(l.Deposit))
		}
		fmt.Fprintln(w, line)
	}
	fmt.Fprintf(w, "\nTotal: %s kr, of which discount %s kr\n", money(r.Total), money(r.Discount))
	if r.Bonus != 0 {
		fmt.Fprintf(w, "Bonus: %s kr\n", money(r.Bonus))
	}
	fmt.Fprintf(w, "id: %s\n", r.ID)
}

// quantity says how much of a line was bought, when it was more than one
// piece or sold by weight.
func quantity(l rema.Line) string {
	switch {
	case l.Unit != "" && !strings.EqualFold(l.Unit, "EA"):
		return strconv.FormatFloat(l.Quantity, 'f', -1, 64) + " " + strings.ToLower(oneLine(l.Unit)) + " at " + money(l.UnitPrice) + " kr"
	case l.Pieces > 1:
		return fmt.Sprintf("%d at %s kr", l.Pieces, money(l.UnitPrice))
	}
	return ""
}

func (a *App) renderStatus(w io.Writer, status loginStatus) {
	if status.Profile != "" && status.Profile != keystore.DefaultProfile {
		fmt.Fprintf(w, "Profile: %s\n", status.Profile)
	}
	switch {
	case !status.LoggedIn && status.Source == "":
		fmt.Fprintf(w, "Not logged in. Run \"%s login\".\n", Name)
	case !status.LoggedIn:
		fmt.Fprintf(w, "The login ran out at %s. Run \"%s login\" again.\n", a.local(status.AccessExpires), Name)
	case status.Source == "environment":
		fmt.Fprintf(w, "Logged in with the token in %s. It is used as it is and never renewed.\n", envToken)
	default:
		fmt.Fprintln(w, "Logged in.")
		if status.AccessExpires != "" {
			fmt.Fprintf(w, "Access token until: %s\n", a.local(status.AccessExpires))
		}
		if status.Renewable {
			fmt.Fprintln(w, "It renews itself with the refresh token.")
		}
		fmt.Fprintf(w, "Kept in %s.\n", keystore.Describe(Name))
	}
	if !status.APIKey {
		fmt.Fprintf(w, "No subscription key is stored. Run \"%s set-api-key\", or set %s.\n", Name, envAPIKey)
	}
}

// local shows a time from the service in the user's zone, still as RFC 3339. A
// value that is not a time is shown as it is.
func (a *App) local(stamp string) string {
	t, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return stamp
	}
	return t.In(a.Zone).Format(time.RFC3339)
}

// field writes one indented line under a list item, and nothing for an
// empty value.
func field(w io.Writer, label, value string) {
	if value != "" {
		fmt.Fprintf(w, "  %s: %s\n", label, oneLine(value))
	}
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
