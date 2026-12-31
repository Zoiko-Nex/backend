package privacy

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/money"
	"github.com/zoiko/zoikonex/packages/platform/piivault"

	"zoikonex/customer-account/internal/domain/account"
	"zoikonex/customer-account/internal/domain/consent"
	"zoikonex/customer-account/internal/domain/contact"
	dom "zoikonex/customer-account/internal/domain/privacy"
	"zoikonex/customer-account/internal/domain/record"
	"zoikonex/customer-account/internal/domain/ticket"
)

// maxTickets is how many of the customer's tickets are read, newest first.
const maxTickets = 500

// notIncluded is said the same way to everyone, so that it gives nothing away
// about one customer.
var notIncluded = []string{
	"Records of calls, texts and data use. Ask for them if you want them.",
	"Copies of identity documents. Ask for them if you want them.",
	"Records about safety, fraud checks or legal matters, if there are any.",
	"Notes that staff wrote for each other.",
}

// kept is what this service has about the customer.
type kept struct {
	name       string // vault token
	methods    []contact.Method
	addresses  []contact.Address
	accounts   []account.Account
	accountIDs []string
	consents   []consent.Record
	tickets    []ticket.Ticket
	entries    map[string][]ticket.Entry
	elsewhere  record.Record // requests and messages, which this service keeps
}

func (u *Usecase) read(ctx context.Context, h *contact.Holder) (k kept, err error) {
	t, c := h.TenantID, h.CustomerID
	k.entries = map[string][]ticket.Entry{}
	for _, step := range []func() error{
		func() (err error) { k.name, err = u.Checks.NameToken(ctx, t, c); return err },
		func() (err error) { k.methods, err = u.Customers.ListMethods(ctx, h); return err },
		func() (err error) { k.addresses, err = u.Customers.ListAddresses(ctx, h); return err },
		func() (err error) { k.accounts, err = u.Accounts.ListByCustomer(ctx, t, c); return err },
		func() (err error) { k.accountIDs, err = u.Checks.Accounts(ctx, t, c); return err },
		func() (err error) { k.consents, err = u.Consents.List(ctx, t, c); return err },
		func() (err error) { k.elsewhere.Requests, err = u.Checks.Requests(ctx, t, c); return err },
		func() (err error) { k.elsewhere.Messages, err = u.Checks.Messages(ctx, t, c); return err },
		func() (err error) {
			k.tickets, err = u.Tickets.Tickets(ctx, t, ticket.Filter{CustomerID: c, Limit: maxTickets})
			return err
		},
	} {
		if err := step(); err != nil {
			return k, err
		}
	}
	for _, x := range k.tickets {
		if k.entries[x.ID], err = u.Tickets.Entries(ctx, t, x.ID); err != nil {
			return k, err
		}
	}
	return k, nil
}

// copyOf writes the copy from what is kept here, in the vault and elsewhere.
func (u *Usecase) copyOf(ctx context.Context, tenantID, customerID string, k kept) *dom.Copy {
	c := &dom.Copy{NotIncluded: notIncluded, Missing: []string{}, Newest: []string{}}
	add := func(title string, columns []string, rows [][]string) {
		if rows == nil {
			rows = [][]string{}
		}
		c.Sections = append(c.Sections, dom.Section{Title: title, Columns: columns, Rows: rows})
	}
	details := func(part, token string) map[string]string {
		if token == "" {
			return nil
		}
		f, err := u.Vault.Read(ctx, tenantID, token, piivault.PurposeCustomerCare)
		if err != nil && !slices.Contains(c.Missing, part) {
			c.Missing = append(c.Missing, part)
		}
		return f
	}

	var rows [][]string
	name := details("name", k.name)
	for _, f := range [][2]string{{"legal_name", "Legal name"}, {"first_name", "First name"}, {"middle_name", "Middle name"}, {"last_name", "Last name"}} {
		if name[f[0]] != "" {
			rows = append(rows, []string{f[1], name[f[0]]})
		}
	}
	add("Name", []string{"What", "Value"}, rows)

	rows = nil
	for _, m := range k.methods {
		f := details("contact details", m.Token)
		rows = append(rows, []string{words(m.Type), f["email"] + f["phone"], yes(m.Verified), at(&m.CreatedAt), at(m.EndedAt)})
	}
	add("Contact details", []string{"Kind", "Value", "Confirmed", "Added", "Replaced"}, rows)

	rows = nil
	for _, a := range k.addresses {
		f := details("addresses", a.Token)
		var parts []string
		for _, p := range []string{"address_line_1", "address_line_2", "city", "state", "postal_code", "country_code"} {
			if f[p] != "" {
				parts = append(parts, f[p])
			}
		}
		rows = append(rows, []string{words(a.Type), strings.Join(parts, ", "), at(&a.CreatedAt), at(a.EndedAt)})
	}
	add("Addresses", []string{"Kind", "Address", "Added", "Replaced"}, rows)

	rows = nil
	for _, a := range k.accounts {
		rows = append(rows, []string{a.AccountNumber, words(a.AccountType), a.CurrencyCode, words(a.AccountStatus)})
	}
	add("Accounts", []string{"Number", "Kind", "Currency", "Status"}, rows)

	r := k.elsewhere
	u.Elsewhere.Fill(ctx, tenantID, customerID, k.accountIDs, false, &r)
	c.Missing = append(c.Missing, r.Missing...)

	rows = nil
	for _, l := range r.Lines {
		rows = append(rows, []string{l.MSISDN, l.SIM, words(l.SIMType), words(l.Status), at(&l.CreatedAt)})
	}
	add("Lines", []string{"Number", "SIM", "Kind", "Status", "Added"}, rows)

	rows = nil
	for _, l := range r.LineActions {
		rows = append(rows, []string{at(&l.RequestedAt), l.MSISDN, words(l.Kind), l.PlanName, words(l.Status)})
	}
	add("Changes to lines", []string{"When", "Number", "Change", "New plan", "Status"}, rows)

	rows = nil
	for _, q := range r.Requests {
		rows = append(rows, []string{at(&q.CreatedAt), q.MSISDN, words(q.Kind), words(q.Answer)})
	}
	add("Requests to move a number or change its SIM", []string{"When", "Number", "Request", "Answer"}, rows)

	rows = nil
	for _, o := range r.Orders {
		rows = append(rows, []string{at(&o.CreatedAt), words(o.OrderType), words(o.Status)})
	}
	add("Orders", []string{"When", "Order", "Status"}, rows)

	rows = nil
	for _, p := range r.Plans {
		rows = append(rows, []string{p.Name, p.LineReference, amount(p.Amount, p.CurrencyCode), words(p.Status), p.StartedOn, p.NextBillOn})
	}
	add("Plans", []string{"Plan", "Line", "Price a month", "Status", "Started", "Next bill"}, rows)

	rows = nil
	for _, b := range r.Bills {
		rows = append(rows, []string{b.Number, at(b.IssuedAt), amount(b.Total, b.CurrencyCode), amount(b.Outstanding, b.CurrencyCode), at(b.DueDate), words(b.Status)})
	}
	add("Bills", []string{"Number", "Issued", "Total", "Still to pay", "Due", "Status"}, rows)

	rows = nil
	for _, p := range r.Payments {
		// A test payment moved no money.
		if !p.Simulated {
			rows = append(rows, []string{at(&p.CreatedAt), amount(p.Amount, p.CurrencyCode), words(p.Status)})
		}
	}
	add("Payments", []string{"When", "Amount", "Status"}, rows)

	rows = nil
	for _, m := range r.Messages {
		rows = append(rows, []string{at(&m.CreatedAt), words(m.Channel), words(m.Kind), words(m.Status)})
	}
	add("Messages we sent", []string{"When", "How", "About", "Status"}, rows)

	rows = nil
	for _, x := range k.consents {
		rows = append(rows, []string{at(&x.RecordedAt), words(x.Topic), words(x.Action), x.Version, x.URL, words(x.How)})
	}
	add("What you agreed to", []string{"When", "About", "Answer", "Version", "Document", "How"}, rows)

	rows = nil
	for _, t := range k.tickets {
		rows = append(rows, []string{t.Display, at(&t.CreatedAt), "Subject", t.Subject})
		for _, e := range k.entries[t.ID] {
			// Staff notes and changes of the ticket itself are not for the customer.
			from := map[string]string{ticket.FromCustomer: "You", ticket.Reply: "Us", ticket.Answer: "Us"}[e.Kind]
			if from != "" {
				rows = append(rows, []string{t.Display, at(&e.CreatedAt), from, e.Body})
			}
		}
	}
	add("Support tickets", []string{"Ticket", "When", "From", "Text"}, rows)

	for _, list := range []struct {
		title   string
		n, most int
	}{{"Lines", len(r.Lines), record.Shown}, {"Orders", len(r.Orders), record.Shown}, {"Bills", len(r.Bills), record.Shown}, {"Plans", len(r.Plans), record.Shown},
		{"Payments", len(r.Payments), record.Shown}, {"Changes to lines", len(r.LineActions), record.Shown}, {"Messages we sent", len(r.Messages), record.Shown},
		{"Requests to move a number or change its SIM", len(r.Requests), record.Shown}, {"Support tickets", len(k.tickets), maxTickets}} {
		if list.n >= list.most {
			c.Newest = append(c.Newest, list.title)
		}
	}
	return c
}

// words writes a code such as PORT_OUT as "Port out".
func words(code string) string {
	s := strings.ToLower(strings.ReplaceAll(code, "_", " "))
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func yes(b bool) string {
	if b {
		return "Yes"
	}
	return "No"
}

func at(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

// amount writes minor units exactly, as "USD 12.50".
func amount(minor int64, currency string) string {
	m, err := money.New(minor, currency)
	if err != nil {
		return fmt.Sprintf("%d minor units %s", minor, currency)
	}
	return m.String()
}
