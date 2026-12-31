package contact

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/zoiko/zoikonex/packages/platform/piivault"
	dom "zoikonex/customer-account/internal/domain/contact"
	"zoikonex/customer-account/internal/domain/emailcode"
	"zoikonex/customer-account/internal/domain/record"
)

// Elsewhere reads what a customer has in other services. holders.Client
// implements it.
type Elsewhere interface {
	Fill(ctx context.Context, tenantID, customerID string, accounts []string, withFraud bool, r *record.Record)
}

// Identity runs the identity check of the customer page, and shows the page
// only to the member of staff whose check passed (closure item 12).
type Identity struct {
	*Usecase
	checks    record.Repository
	elsewhere Elsewhere // nil: only what this service keeps is shown
	lines     Lines     // nil: lines cannot be changed
	shipments Shipments // nil: no SIM card can be sent
}

func NewIdentity(u *Usecase, checks record.Repository, elsewhere Elsewhere) *Identity {
	return &Identity{Usecase: u, checks: checks, elsewhere: elsewhere}
}

// Page is the customer page. Record is nil until the check passed.
type Page struct {
	Check *record.Check `json:"check"`
	// Email is where a code would go, masked; "" when none can be sent.
	Email        string         `json:"masked_email"`
	EmailProblem string         `json:"email_problem,omitempty"`
	HasPIN       bool           `json:"has_line_pin"`
	Record       *record.Record `json:"record"`
	// CanChangeLines: this member of staff may change lines.
	CanChangeLines bool `json:"can_change_lines"`
}

// email is the address a code may go to: not a new one, nor one that this
// member of staff could have added to pass the check.
func (i *Identity) email(ctx context.Context, h *dom.Holder, staff string) (*dom.Method, error) {
	all, err := i.repo.ListMethods(ctx, h)
	if err != nil {
		return nil, err
	}
	var now *dom.Method
	replaced := false
	for n, m := range all {
		switch {
		case m.Type != dom.TypeEmail:
		case m.Status == dom.StatusActive && m.Verified:
			now = &all[n]
		case m.Status != dom.StatusActive && m.EndedAt != nil && i.now().Sub(*m.EndedAt) < dom.EarlierContactPeriod:
			replaced = true
		}
	}
	switch {
	case now == nil:
		return nil, record.ErrNoEmail
	case replaced:
		return nil, record.ErrNewEmail
	case now.CreatedBy == staff && i.now().Sub(now.CreatedAt) < dom.EarlierContactPeriod:
		return nil, record.ErrOwnEmail
	}
	return now, nil
}

// Page answers how the check stands and, when it is open, the record. Nothing is
// shown unless the view was logged.
func (i *Identity) Page(ctx context.Context, who Who, withFraud bool) (*Page, error) {
	var p Page
	var name string
	var accounts []string
	err := i.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) error {
		c, err := i.checks.Latest(ctx, who.TenantID, who.CustomerID, who.Actor)
		if err != nil {
			return err
		}
		if !c.Open(i.now()) {
			m, err := i.email(ctx, h, who.Actor)
			switch {
			case errors.Is(err, record.ErrNoEmail), errors.Is(err, record.ErrNewEmail), errors.Is(err, record.ErrOwnEmail):
				p.EmailProblem = err.Error()
			case err != nil:
				return err
			default:
				p.Email = m.Masked
			}
			pins, err := i.checks.PINs(ctx, who.TenantID, who.CustomerID, who.Actor, i.now().Add(-dom.EarlierContactPeriod))
			if err != nil {
				return err
			}
			p.HasPIN = len(pins) > 0
			if c != nil && c.Status == record.Sent && c.CodeExpires != nil && i.now().Before(*c.CodeExpires) {
				p.Check = c
			}
			return nil
		}
		p.Check, p.Record = c, &record.Record{FraudHidden: !withFraud}
		if !h.Erased {
			if name, err = i.checks.NameToken(ctx, who.TenantID, who.CustomerID); err != nil {
				return err
			}
		}
		if accounts, err = i.checks.Accounts(ctx, who.TenantID, who.CustomerID); err != nil {
			return err
		}
		if p.Record.Requests, err = i.checks.Requests(ctx, who.TenantID, who.CustomerID); err != nil {
			return err
		}
		if p.Record.Messages, err = i.checks.Messages(ctx, who.TenantID, who.CustomerID); err != nil {
			return err
		}
		all, err := i.repo.ListAddresses(ctx, h)
		if err != nil {
			return err
		}
		for _, a := range all {
			if a.Status == dom.StatusActive {
				p.Record.Addresses = append(p.Record.Addresses, record.Address{ID: a.ID, Type: a.Type, Area: record.Area(a.State, a.PostalCode, a.CountryCode)})
			}
		}
		return i.checks.LogView(ctx, c)
	})
	if err != nil || p.Record == nil {
		return &p, err
	}
	// The other services are asked after the customer's row is free again.
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	if name != "" {
		if p.Record.Name, err = i.name(ctx, who.TenantID, name); err != nil {
			p.Record.Missing = append(p.Record.Missing, "name")
		}
	}
	if i.elsewhere == nil {
		p.Record.Missing = append(p.Record.Missing, "bills", "fraud", "line changes", "lines", "orders", "payments", "shipments")
		return &p, nil
	}
	i.elsewhere.Fill(ctx, who.TenantID, who.CustomerID, accounts, withFraud, p.Record)
	return &p, nil
}

func (i *Identity) name(ctx context.Context, tenantID, token string) (string, error) {
	if i.vault == nil {
		return "", ErrVaultUnavailable
	}
	f, err := i.vault.Read(ctx, tenantID, token, piivault.PurposeCustomerCare)
	if err != nil {
		return "", err
	}
	if f["legal_name"] != "" {
		return f["legal_name"], nil
	}
	name := f["first_name"]
	if f["last_name"] != "" {
		name += " " + f["last_name"]
	}
	return name, nil
}

// start refuses a check while the customer has had too many wrong answers.
func (i *Identity) start(ctx context.Context, h *dom.Holder, who Who, method string) (*record.Check, error) {
	if h.Erased {
		return nil, dom.ErrErased
	}
	now := i.now().UTC()
	n, err := i.checks.WrongSince(ctx, who.TenantID, who.CustomerID, now.Add(-record.WrongWindow))
	if err != nil {
		return nil, err
	}
	if n >= record.MaxWrong {
		return nil, record.ErrLocked
	}
	return &record.Check{ID: uuid.NewString(), TenantID: who.TenantID, BrandID: h.BrandID, CustomerID: who.CustomerID, Staff: who.Actor,
		Method: method, CreatedAt: now}, nil
}

// pass opens the page and records it in the Evidence Ledger.
func (i *Identity) pass(ctx context.Context, h *dom.Holder, c *record.Check) (err error) {
	until := i.now().UTC().Add(record.OpenFor)
	c.Status, c.OpenUntil, c.CodeHash = record.Passed, &until, ""
	c.EvidenceID, err = i.Usecase.record(ctx, h, "Customer", c.CustomerID, "CustomerRecordOpened", c.Staff, map[string]any{"check_id": c.ID, "method": c.Method})
	return err
}

// SendCheckCode emails the customer a code to read out to the member of staff.
func (i *Identity) SendCheckCode(ctx context.Context, who Who) error {
	if i.vault == nil || i.mail == nil {
		return fmt.Errorf("%w: the vault or the mail server is not set", record.ErrUnavailable)
	}
	code, hash, err := emailcode.New()
	if err != nil {
		return err
	}
	var email string
	err = i.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) error {
		c, err := i.start(ctx, h, who, record.ByEmailCode)
		if err != nil {
			return err
		}
		last, err := i.checks.Latest(ctx, who.TenantID, who.CustomerID, who.Actor)
		if err != nil {
			return err
		}
		if last != nil && last.Method == record.ByEmailCode && i.now().Sub(last.CreatedAt) < emailcode.Interval {
			return dom.ErrTooSoon
		}
		m, err := i.email(ctx, h, who.Actor)
		if err != nil {
			return err
		}
		f, err := i.vault.Read(ctx, who.TenantID, m.Token, piivault.PurposeSecurityAlert)
		if err != nil {
			return err
		}
		email = f["email"]
		expires := c.CreatedAt.Add(emailcode.Lifetime)
		c.Status, c.CodeHash, c.CodeExpires = record.Sent, hash, &expires
		return i.checks.Add(ctx, c)
	})
	if err != nil {
		return err
	}
	text := emailcode.SupportText(code)
	if err := i.mail.Send(ctx, email, "Your customer support code", "<p>"+text+"</p>", text); err != nil {
		return fmt.Errorf("%w: %v", ErrEmailNotSent, err)
	}
	return nil
}

// ConfirmCode checks the code the customer read out. A wrong one is counted.
func (i *Identity) ConfirmCode(ctx context.Context, who Who, code string) error {
	right := false
	err := i.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) error {
		if _, err := i.start(ctx, h, who, ""); err != nil {
			return err
		}
		c, err := i.checks.Latest(ctx, who.TenantID, who.CustomerID, who.Actor)
		if err != nil {
			return err
		}
		if c == nil || c.Status != record.Sent || c.CodeExpires == nil || !i.now().Before(*c.CodeExpires) {
			return nil
		}
		if right = emailcode.Matches(c.CodeHash, code); right {
			err = i.pass(ctx, h, c)
		} else {
			c.WrongTries++
		}
		if err != nil {
			return err
		}
		return i.checks.Save(ctx, c)
	})
	if err == nil && !right {
		return record.ErrWrong
	}
	return err
}

// ConfirmPIN checks the PIN of any of the customer's lines.
func (i *Identity) ConfirmPIN(ctx context.Context, who Who, pin string) error {
	right := false
	err := i.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) error {
		c, err := i.start(ctx, h, who, record.ByLinePIN)
		if err != nil {
			return err
		}
		pins, err := i.checks.PINs(ctx, who.TenantID, who.CustomerID, who.Actor, i.now().Add(-dom.EarlierContactPeriod))
		if err != nil {
			return err
		}
		if len(pins) == 0 {
			return record.ErrNoPIN
		}
		right = pin != "" && slices.ContainsFunc(pins, func(hash string) bool { return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pin)) == nil })
		if !right {
			c.Status, c.WrongTries = record.Failed, 1
		} else if err := i.pass(ctx, h, c); err != nil {
			return err
		}
		return i.checks.Add(ctx, c)
	})
	if err == nil && !right {
		return record.ErrWrong
	}
	return err
}

// OpenWithout opens the page with no check, for staff who may, with a reason.
func (i *Identity) OpenWithout(ctx context.Context, who Who, allowed bool, reason string) error {
	if !allowed {
		return record.ErrNotAllowed
	}
	reason, err := record.CleanReason(reason)
	if err != nil {
		return err
	}
	return i.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) error {
		c := &record.Check{ID: uuid.NewString(), TenantID: who.TenantID, BrandID: h.BrandID, CustomerID: who.CustomerID, Staff: who.Actor,
			Method: record.WithoutCustomer, Reason: reason, CreatedAt: i.now().UTC()}
		if err := i.pass(ctx, h, c); err != nil {
			return err
		}
		return i.checks.Add(ctx, c)
	})
}

// Close ends the member of staff's open check, when the talk is over.
func (i *Identity) Close(ctx context.Context, who Who) error {
	return i.inTx(ctx, who, func(ctx context.Context, _ *dom.Holder) error {
		c, err := i.checks.Latest(ctx, who.TenantID, who.CustomerID, who.Actor)
		if err != nil || !c.Open(i.now()) {
			return err
		}
		c.Status = record.Ended
		return i.checks.Save(ctx, c)
	})
}
