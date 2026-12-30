// Package privacy handles a customer's request for a copy of their data or for
// its erasure, and legal holds (closure item 34).
package privacy

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"zoikonex/customer-account/internal/domain/account"
	"zoikonex/customer-account/internal/domain/consent"
	"zoikonex/customer-account/internal/domain/contact"
	dom "zoikonex/customer-account/internal/domain/privacy"
	"zoikonex/customer-account/internal/domain/record"
	"zoikonex/customer-account/internal/domain/ticket"
	"zoikonex/customer-account/internal/repository/postgres"
	contactUC "zoikonex/customer-account/internal/usecase/contact"
	"zoikonex/customer-account/internal/usecase/facts"
)

// Vault reads the details for the copy. piivault.Client implements it.
type Vault interface {
	Read(ctx context.Context, tenantID, token, purpose string) (map[string]string, error)
}

// Eraser destroys the customer's details. The customer use case implements it.
type Eraser interface {
	EraseCustomer(ctx context.Context, tenantID, customerID, erasureKeyID, evidenceID, causationID, updatedBy string) error
}

type Deps struct {
	Repo      dom.Repository
	Customers contact.Repository
	Checks    record.Repository // the identity checks of the customer page
	Accounts  account.AccountRepository
	Consents  consent.Repository
	Tickets   ticket.Repository
	Eraser    Eraser
	Vault     Vault               // nil: no copy can be made and nothing erased
	Elsewhere contactUC.Elsewhere // nil: as Vault
	Facts     facts.Recorder
	Tx        postgres.TxManager
}

type Usecase struct{ Deps }

func New(d Deps) *Usecase { return &Usecase{Deps: d} }

// Who is the member of staff. MayApprove: they may erase and work on holds.
type Who struct {
	TenantID, Actor        string
	MayApprove, SuperAdmin bool
}

// View is a customer's privacy requests and legal holds, newest first.
type View struct {
	Requests     []dom.Request `json:"requests"`
	Holds        []dom.Hold    `json:"legal_holds"`
	SecondPerson bool          `json:"second_person_required"`
	// Checked: this member of staff has checked the customer's identity just now.
	Checked    bool `json:"identity_checked"`
	MayApprove bool `json:"may_approve"`
}

func (u *Usecase) customer(ctx context.Context, who Who, customerID string, fn func(ctx context.Context, h *contact.Holder) error) error {
	if uuid.Validate(customerID) != nil {
		return contact.ErrNotFound
	}
	return u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		h, err := u.Customers.Lock(ctx, who.TenantID, customerID)
		if err != nil {
			return err
		}
		return fn(ctx, h)
	})
}

// request runs fn with the customer and the request locked, in that order.
func (u *Usecase) request(ctx context.Context, who Who, customerID, id string, fn func(ctx context.Context, h *contact.Holder, r *dom.Request) error) error {
	if uuid.Validate(id) != nil {
		return dom.ErrNotFound
	}
	return u.customer(ctx, who, customerID, func(ctx context.Context, h *contact.Holder) error {
		r, err := u.Repo.Lock(ctx, who.TenantID, id)
		if err != nil {
			return err
		}
		if r.CustomerID != h.CustomerID {
			return dom.ErrNotFound
		}
		return fn(ctx, h, r)
	})
}

// check answers the staff member's own check of the customer that is open now,
// or nil. Opening the page without the customer proves nothing about who asks.
func (u *Usecase) check(ctx context.Context, who Who, customerID string) (*record.Check, error) {
	c, err := u.Checks.Latest(ctx, who.TenantID, customerID, who.Actor)
	if err != nil || !c.Open(u.Facts.Now()) || c.Method == record.WithoutCustomer {
		return nil, err
	}
	return c, nil
}

func (u *Usecase) fact(ctx context.Context, h *contact.Holder, event string, who Who, more map[string]any) (string, error) {
	fact := map[string]any{"customer_id": h.CustomerID, "actor": who.Actor}
	for k, v := range more {
		fact[k] = v
	}
	return u.Facts.Record(ctx, "Customer", h.CustomerID, event, h.TenantID, h.BrandID, fact)
}

// save records the step in the Evidence Ledger, then keeps it. A note is typed
// by hand, so it stays out of the ledger and the event.
func (u *Usecase) save(ctx context.Context, h *contact.Holder, who Who, event string, r *dom.Request, more map[string]any) (err error) {
	fact := map[string]any{"request_id": r.ID, "kind": r.Kind, "status": r.Status}
	for k, v := range more {
		fact[k] = v
	}
	if r.EvidenceID, err = u.fact(ctx, h, event, who, fact); err != nil {
		return err
	}
	return u.Repo.Save(ctx, r)
}

func (u *Usecase) View(ctx context.Context, who Who, customerID string) (*View, error) {
	v := &View{MayApprove: who.MayApprove}
	err := u.customer(ctx, who, customerID, func(ctx context.Context, h *contact.Holder) (err error) {
		if v.Requests, err = u.Repo.OfCustomer(ctx, who.TenantID, customerID); err != nil {
			return err
		}
		if v.Holds, err = u.Repo.Holds(ctx, who.TenantID, customerID); err != nil {
			return err
		}
		if v.SecondPerson, err = u.Repo.SecondPerson(ctx, who.TenantID); err != nil {
			return err
		}
		c, err := u.check(ctx, who, customerID)
		v.Checked = c != nil
		return err
	})
	return v, err
}

// Waiting lists the tenant's requests that are not closed, first due first.
func (u *Usecase) Waiting(ctx context.Context, who Who) ([]dom.Request, error) {
	return u.Repo.Waiting(ctx, who.TenantID)
}

// Open records that the customer asked. It counts as proved when this member of
// staff has just checked their identity; otherwise Verify does that later.
func (u *Usecase) Open(ctx context.Context, who Who, customerID, kind, receivedOn string) (*dom.Request, error) {
	now := u.Facts.Now().UTC().Truncate(time.Microsecond)
	r, err := dom.New(kind, receivedOn, now)
	if err != nil {
		return nil, err
	}
	err = u.customer(ctx, who, customerID, func(ctx context.Context, h *contact.Holder) error {
		if h.Erased {
			return contact.ErrErased
		}
		r.ID, r.TenantID, r.BrandID, r.CustomerID, r.CreatedBy, r.CreatedAt = uuid.NewString(), h.TenantID, h.BrandID, h.CustomerID, who.Actor, now
		c, err := u.check(ctx, who, customerID)
		if err != nil {
			return err
		}
		if c != nil {
			r.CheckID, r.Verified, r.CheckedBy = c.ID, true, who.Actor
		}
		if r.EvidenceID, err = u.fact(ctx, h, "PrivacyRequestOpened", who, map[string]any{"request_id": r.ID, "kind": kind,
			"received_on": r.ReceivedOn, "due_on": r.DueOn, "check_id": r.CheckID}); err != nil {
			return err
		}
		return u.Repo.Add(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return r, nil
}

// Verify ties the request to the identity check this member of staff just made.
func (u *Usecase) Verify(ctx context.Context, who Who, customerID, id string) error {
	return u.request(ctx, who, customerID, id, func(ctx context.Context, h *contact.Holder, r *dom.Request) error {
		if r.Status != dom.Open || r.Verified {
			return dom.ErrState
		}
		c, err := u.check(ctx, who, customerID)
		if err != nil {
			return err
		}
		if c == nil {
			return dom.ErrNotVerified
		}
		r.CheckID, r.Verified, r.CheckedBy = c.ID, true, who.Actor
		return u.save(ctx, h, who, "PrivacyRequestVerified", r, map[string]any{"check_id": c.ID, "method": c.Method})
	})
}

// Close ends a request as done, refused or withdrawn.
func (u *Usecase) Close(ctx context.Context, who Who, customerID, id, status, refusal, note string) error {
	return u.request(ctx, who, customerID, id, func(ctx context.Context, h *contact.Holder, r *dom.Request) error {
		if err := r.Close(status, refusal, note, who.Actor, u.Facts.Now().UTC()); err != nil {
			return err
		}
		return u.save(ctx, h, who, "PrivacyRequestClosed", r, map[string]any{"refusal": r.Refusal})
	})
}

// off are the statuses of a line that has ended.
var off = map[string]bool{"TERMINATED": true, "REPLACED": true, "DEACTIVATED": true}

// Erase approves the request and destroys the customer's details. When the
// customer had a line, the request then waits until the carrier was asked too.
func (u *Usecase) Erase(ctx context.Context, who Who, customerID, id string) error {
	if u.Vault == nil || u.Elsewhere == nil {
		return contactUC.ErrVaultUnavailable
	}
	may := func(ctx context.Context, h *contact.Holder, r *dom.Request) error {
		if h.Erased {
			return contact.ErrErased
		}
		second, err := u.Repo.SecondPerson(ctx, who.TenantID)
		if err != nil {
			return err
		}
		if err := r.MayErase(who.Actor, who.SuperAdmin || !second); err != nil {
			return err
		}
		held, err := u.Repo.Held(ctx, who.TenantID, h.PartyID)
		if err == nil && held {
			return dom.ErrHold
		}
		return err
	}
	if err := u.request(ctx, who, customerID, id, may); err != nil {
		return err
	}
	// The other services are asked while the customer's row is free.
	var has record.Record
	asked, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	u.Elsewhere.Fill(asked, who.TenantID, customerID, nil, false, &has)
	if err := mayEnd(&has); err != nil {
		return err
	}
	return u.request(ctx, who, customerID, id, func(ctx context.Context, h *contact.Holder, r *dom.Request) error {
		if err := may(ctx, h, r); err != nil {
			return err
		}
		if err := u.Eraser.EraseCustomer(ctx, who.TenantID, customerID, "", r.ID, postgres.GetCorrelationID(ctx), who.Actor); err != nil {
			return err
		}
		now := u.Facts.Now().UTC()
		r.Status, r.ErasedAt, r.ErasedBy = dom.Carrier, &now, who.Actor
		if len(has.Lines) == 0 {
			r.Status, r.ClosedAt, r.ClosedBy = dom.Done, &now, who.Actor
		}
		return u.save(ctx, h, who, "PrivacyErasureApproved", r, map[string]any{"checked_by": r.CheckedBy, "lines": len(has.Lines)})
	})
}

// mayEnd refuses while the customer has a line that works or a bill to pay. A
// full list may be cut short, so it does not show that there is none.
func mayEnd(r *record.Record) error {
	for _, l := range r.Lines {
		if !off[l.Status] {
			return dom.ErrLinesOn
		}
	}
	for _, b := range r.Bills {
		if b.Outstanding > 0 {
			return dom.ErrOwes
		}
	}
	for _, m := range r.Missing {
		if m == "lines" || m == "bills" {
			return dom.ErrUnreadable
		}
	}
	if len(r.Lines) >= record.Shown || len(r.Bills) >= record.Shown {
		return dom.ErrTooMany
	}
	return nil
}

// Hold puts the customer under a legal hold.
func (u *Usecase) Hold(ctx context.Context, who Who, customerID, reason string) error {
	reason, err := dom.CleanText(reason)
	if err != nil {
		return err
	}
	return u.customer(ctx, who, customerID, func(ctx context.Context, h *contact.Holder) error {
		if h.Erased {
			return contact.ErrErased
		}
		x := &dom.Hold{ID: uuid.NewString(), Reason: reason, PlacedBy: who.Actor, PlacedAt: u.Facts.Now().UTC()}
		if x.EvidenceID, err = u.fact(ctx, h, "LegalHoldPlaced", who, map[string]any{"hold_id": x.ID}); err != nil {
			return err
		}
		return u.Repo.AddHold(ctx, h.TenantID, h.BrandID, h.CustomerID, x)
	})
}

// Lift ends a legal hold.
func (u *Usecase) Lift(ctx context.Context, who Who, customerID, id, reason string) error {
	reason, err := dom.CleanText(reason)
	if err != nil {
		return err
	}
	if uuid.Validate(id) != nil {
		return dom.ErrNotFound
	}
	return u.customer(ctx, who, customerID, func(ctx context.Context, h *contact.Holder) error {
		now := u.Facts.Now().UTC()
		x := &dom.Hold{ID: id, LiftReason: reason, LiftedBy: who.Actor, LiftedAt: &now}
		if x.EvidenceID, err = u.fact(ctx, h, "LegalHoldLifted", who, map[string]any{"hold_id": id}); err != nil {
			return err
		}
		return u.Repo.LiftHold(ctx, h.TenantID, h.CustomerID, x)
	})
}

// SetSecondPerson chooses whether another person must approve an erasure.
func (u *Usecase) SetSecondPerson(ctx context.Context, who Who, required bool) error {
	return u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		evidenceID, err := u.Facts.Record(ctx, "PrivacySettings", who.TenantID, "PrivacySettingsSaved", who.TenantID, "",
			map[string]any{"second_person_required": required, "actor": who.Actor})
		if err != nil {
			return err
		}
		return u.Repo.SaveSecondPerson(ctx, who.TenantID, required, who.Actor, evidenceID)
	})
}

// Export makes the copy. It is recorded before it is answered, with the parts
// that are missing: the request cannot be closed as done on an incomplete one.
func (u *Usecase) Export(ctx context.Context, who Who, customerID, id string) (*dom.Copy, error) {
	if u.Vault == nil || u.Elsewhere == nil {
		return nil, contactUC.ErrVaultUnavailable
	}
	var held kept
	may := func(h *contact.Holder, r *dom.Request) error {
		if h.Erased {
			return contact.ErrErased
		}
		return r.MayExport()
	}
	err := u.request(ctx, who, customerID, id, func(ctx context.Context, h *contact.Holder, r *dom.Request) (err error) {
		if err := may(h, r); err != nil {
			return err
		}
		held, err = u.read(ctx, h)
		return err
	})
	if err != nil {
		return nil, err
	}
	asked, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c := u.copyOf(asked, who.TenantID, customerID, held)
	c.RequestID, c.MadeAt = id, u.Facts.Now().UTC().Truncate(time.Second)
	err = u.request(ctx, who, customerID, id, func(ctx context.Context, h *contact.Holder, r *dom.Request) error {
		if err := may(h, r); err != nil {
			return err
		}
		r.ExportedAt, r.ExportedBy, r.ExportMissing = &c.MadeAt, who.Actor, strings.Join(c.Missing, ", ")
		return u.save(ctx, h, who, "PrivacyCopyMade", r, map[string]any{"missing": c.Missing})
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}
