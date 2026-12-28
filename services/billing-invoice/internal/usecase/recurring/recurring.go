// Package recurring runs monthly billing: it keeps each line's running plan and
// offers, makes the invoices on the 1st, and records what is paid or written off.
package recurring

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/postgres"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/tax"
)

// serviceActor makes and submits the invoices of a run. The approver is always
// a person: whoever approved the run, or switched on automatic issue.
const serviceActor = "service:billing-invoice"

const source = "billing-invoice"

// Catalogue reads a plan's current monthly price. The caller never sends one.
type Catalogue interface {
	MonthlyPrice(ctx context.Context, productID, priceRuleID string) (dom.Price, error)
}

// Accounts reads where an account is, and refuses one of another customer.
type Accounts interface {
	AccountLocation(ctx context.Context, accountID, customerID string) (jurisdiction, region string, err error)
}

// Tax decides the tax on an amount for a tenant, as a platform service.
type Tax interface {
	DetermineTaxFor(ctx context.Context, tenantID string, req *tax.DecisionRequest) (*tax.DecisionResponse, error)
}

type Deps struct {
	Repo      dom.Repository
	Invoices  postgres.InvoiceRepository
	Tx        postgres.TxManager
	Catalogue Catalogue
	Accounts  Accounts
	Tax       Tax
	Evidence  evidenceclient.Client
	Now       func() time.Time
}

type Usecase struct {
	Deps
	kick chan struct{}
}

func New(d Deps) *Usecase {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Usecase{Deps: d, kick: make(chan struct{}, 1)}
}

// Ready reports whether this server can run monthly billing: without real tax
// and evidence no invoice is made.
func (u *Usecase) Ready() bool { return u.Tax != nil && u.Evidence != nil }

func correlation(ctx context.Context) string {
	if id, ok := contextkeys.CorrelationID(ctx); ok && id != "" {
		return id
	}
	return uuid.NewString()
}

func (u *Usecase) emit(ctx context.Context, kind, id, event, tenantID, brandID string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return u.Invoices.CreateOutbox(ctx, kind, id, event, string(b), tenantID, brandID)
}

// ─── Settings ────────────────────────────────────────────────────────────────

// SaveSettings switches monthly billing on or off for a brand. The person
// saving it is recorded as the approver, with the reason.
func (u *Usecase) SaveSettings(ctx context.Context, s dom.Settings) (*dom.Settings, error) {
	if s.BrandID == "" || strings.TrimSpace(s.Reason) == "" {
		return nil, dom.Invalid("brand_id and reason are required")
	}
	if s.ApprovedBy == "" {
		return nil, dom.ErrIdentityRequired
	}
	if _, err := s.Today(u.Now()); err != nil {
		return nil, err
	}
	if s.Enabled && !u.Ready() {
		return nil, dom.ErrNotConfigured
	}
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.Repo.SaveSettings(ctx, &s); err != nil {
			return err
		}
		return u.emit(ctx, "RecurringSettings", s.BrandID, "billing.recurring_settings.saved.v1", s.TenantID, s.BrandID,
			map[string]any{"tenant_id": s.TenantID, "settings": s, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
	})
	return &s, err
}

func (u *Usecase) Settings(ctx context.Context, tenantID, brandID string) (*dom.Settings, error) {
	return u.Repo.GetSettings(ctx, tenantID, brandID)
}

// today is the brand's date. A brand needs settings, for its time zone, before
// a plan can start.
func (u *Usecase) today(ctx context.Context, tenantID, brandID string) (time.Time, error) {
	s, err := u.Repo.GetSettings(ctx, tenantID, brandID)
	if err != nil {
		return time.Time{}, fmt.Errorf("monthly billing settings of the brand: %w", err)
	}
	return s.Today(u.Now())
}

// ─── Running plans ───────────────────────────────────────────────────────────

// Quote is what a customer joining today pays now and from the next 1st.
type Quote struct {
	PlanName          string    `json:"plan_name"`
	CurrencyCode      string    `json:"currency_code"`
	MonthlyMinorUnits int64     `json:"monthly_minor_units"`
	DueNowMinorUnits  int64     `json:"due_now_minor_units"`
	DaysCharged       int       `json:"days_charged"`
	DaysInMonth       int       `json:"days_in_month"`
	JoinedOn          time.Time `json:"joined_on"`
	NextBillOn        time.Time `json:"next_bill_on"`
}

// SignupQuote prices the part month at sign-up, before discounts and tax.
func (u *Usecase) SignupQuote(ctx context.Context, tenantID, brandID, productID, priceRuleID string) (*Quote, error) {
	today, err := u.today(ctx, tenantID, brandID)
	if err != nil {
		return nil, err
	}
	p, err := u.Catalogue.MonthlyPrice(ctx, productID, priceRuleID)
	if err != nil {
		return nil, err
	}
	due, days, in, err := dom.Prorate(p, today)
	if err != nil {
		return nil, err
	}
	return &Quote{PlanName: p.PlanName, CurrencyCode: p.CurrencyCode, MonthlyMinorUnits: p.AmountMinorUnits,
		DueNowMinorUnits: due, DaysCharged: days, DaysInMonth: in, JoinedOn: today, NextBillOn: dom.FirstOfNextMonth(today)}, nil
}

// Start is a new running plan.
type Start struct {
	TenantID, BrandID, AccountID, CustomerID, LineReference, ProductID, PriceRuleID, Actor string
}

// StartPlan begins a line's plan. Its first monthly bill is the next 1st: the
// time before it is covered by the sign-up payment.
func (u *Usecase) StartPlan(ctx context.Context, in Start) (*dom.Subscription, error) {
	for name, v := range map[string]string{"brand_id": in.BrandID, "account_id": in.AccountID, "customer_id": in.CustomerID,
		"line_reference": in.LineReference, "product_id": in.ProductID, "price_rule_id": in.PriceRuleID} {
		if strings.TrimSpace(v) == "" {
			return nil, dom.Invalid("%s is required", name)
		}
	}
	today, err := u.today(ctx, in.TenantID, in.BrandID)
	if err != nil {
		return nil, err
	}
	jurisdiction, region, err := u.Accounts.AccountLocation(ctx, in.AccountID, in.CustomerID)
	if err != nil {
		return nil, err
	}
	price, err := u.Catalogue.MonthlyPrice(ctx, in.ProductID, in.PriceRuleID)
	if err != nil {
		return nil, err
	}
	s := &dom.Subscription{ID: uuid.NewString(), TenantID: in.TenantID, BrandID: in.BrandID, DataResidencyRegion: region,
		JurisdictionCode: jurisdiction, AccountID: in.AccountID, CustomerID: in.CustomerID, LineReference: in.LineReference,
		Price: price, Status: dom.SubActive, StartedOn: today, NextBillOn: dom.FirstOfNextMonth(today), Version: 1,
		CorrelationID: correlation(ctx), CreatedBy: in.Actor, UpdatedBy: in.Actor}
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.Repo.CreateSubscription(ctx, s); err != nil {
			return err
		}
		return u.emitPlan(ctx, s, "billing.subscription.started.v1")
	})
	return s, err
}

func (u *Usecase) emitPlan(ctx context.Context, s *dom.Subscription, event string) error {
	return u.emit(ctx, "Subscription", s.ID, event, s.TenantID, s.BrandID, map[string]any{
		"subscription_id": s.ID, "tenant_id": s.TenantID, "brand_id": s.BrandID, "account_id": s.AccountID,
		"customer_id": s.CustomerID, "line_reference": s.LineReference, "product_id": s.ProductID,
		"amount_minor_units": s.AmountMinorUnits, "currency_code": s.CurrencyCode, "status": s.Status,
		"reason": s.StatusReason, "next_bill_on": s.NextBillOn.Format(time.DateOnly), "updated_by": s.UpdatedBy,
		"data_residency_region": s.DataResidencyRegion, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC(),
	})
}

func (u *Usecase) Plan(ctx context.Context, tenantID, id string) (*dom.Subscription, []dom.Enrolment, error) {
	s, err := u.Repo.GetSubscription(ctx, tenantID, id)
	if err != nil {
		return nil, nil, err
	}
	e, err := u.Repo.Enrolments(ctx, tenantID, id)
	return s, e, err
}

func (u *Usecase) Plans(ctx context.Context, tenantID, accountID string, limit, offset int) ([]dom.Subscription, error) {
	return u.Repo.ListSubscriptions(ctx, tenantID, accountID, limit, offset)
}

// change locks a plan, applies fn and records the event.
func (u *Usecase) change(ctx context.Context, tenantID, id, event string, fn func(ctx context.Context, s *dom.Subscription) error) (*dom.Subscription, error) {
	var out *dom.Subscription
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := u.Repo.GetSubscriptionForUpdate(ctx, tenantID, id)
		if err != nil {
			return err
		}
		if err := fn(ctx, s); err != nil {
			return err
		}
		if err := u.Repo.UpdateSubscription(ctx, s); err != nil {
			return err
		}
		out = s
		return u.emitPlan(ctx, s, event)
	})
	return out, err
}

func (u *Usecase) Suspend(ctx context.Context, tenantID, id, reason, actor string) (*dom.Subscription, error) {
	return u.change(ctx, tenantID, id, "billing.subscription.suspended.v1", func(_ context.Context, s *dom.Subscription) error {
		return s.Suspend(reason, actor)
	})
}

func (u *Usecase) Resume(ctx context.Context, tenantID, id, reason, actor string) (*dom.Subscription, error) {
	return u.change(ctx, tenantID, id, "billing.subscription.resumed.v1", func(ctx context.Context, s *dom.Subscription) error {
		today, err := u.today(ctx, tenantID, s.BrandID)
		if err != nil {
			return err
		}
		return s.Resume(reason, actor, today)
	})
}

func (u *Usecase) Cancel(ctx context.Context, tenantID, id, reason, actor string) (*dom.Subscription, error) {
	return u.change(ctx, tenantID, id, "billing.subscription.cancelled.v1", func(ctx context.Context, s *dom.Subscription) error {
		if err := s.Cancel(reason, actor, u.Now().UTC()); err != nil {
			return err
		}
		return u.endOffers(ctx, s, "the plan was cancelled", func(dom.Enrolment) bool { return true })
	})
}

// ChangePlan changes what is billed from the next bill on. Offers that include
// the new plan keep their remaining cycles; the others end, nothing taken back.
func (u *Usecase) ChangePlan(ctx context.Context, tenantID, id, productID, priceRuleID, actor string) (*dom.Subscription, error) {
	price, err := u.Catalogue.MonthlyPrice(ctx, productID, priceRuleID)
	if err != nil {
		return nil, err
	}
	return u.change(ctx, tenantID, id, "billing.subscription.plan_changed.v1", func(ctx context.Context, s *dom.Subscription) error {
		if err := s.ChangePlan(price, actor); err != nil {
			return err
		}
		return u.endOffers(ctx, s, "changed to a plan outside the offer", func(e dom.Enrolment) bool {
			return !slices.Contains(e.Promotion.ProductIDs, s.ProductID)
		})
	})
}

func (u *Usecase) endOffers(ctx context.Context, s *dom.Subscription, reason string, ends func(dom.Enrolment) bool) error {
	list, err := u.Repo.Enrolments(ctx, s.TenantID, s.ID)
	if err != nil {
		return err
	}
	for _, e := range list {
		if e.Status == dom.EnrolmentActive && ends(e) {
			if err := u.Repo.EndEnrolment(ctx, s.TenantID, e.ID, dom.EnrolmentEnded, reason); err != nil {
				return err
			}
		}
	}
	return nil
}

// ─── Offers ──────────────────────────────────────────────────────────────────

// CreatePromotion adds the next version of an offer, as a draft.
func (u *Usecase) CreatePromotion(ctx context.Context, p dom.Promotion) (*dom.Promotion, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	p.ID = uuid.NewString()
	return &p, u.Repo.CreatePromotion(ctx, &p)
}

func (u *Usecase) Promotions(ctx context.Context, tenantID string) ([]dom.Promotion, error) {
	return u.Repo.ListPromotions(ctx, tenantID)
}

// ApprovePromotion makes a draft offer usable; its terms are fixed from then on.
// A super admin may approve an offer they wrote; anyone else needs a second person.
func (u *Usecase) ApprovePromotion(ctx context.Context, tenantID, id, actor string, superAdmin bool) (*dom.Promotion, error) {
	if actor == "" {
		return nil, dom.ErrIdentityRequired
	}
	return u.movePromotion(ctx, tenantID, id, dom.PromotionDraft, dom.PromotionActive, func(p *dom.Promotion) error {
		if p.CreatedBy == actor && !superAdmin {
			return dom.ErrSelfApproval
		}
		now := u.Now().UTC()
		p.ApprovedBy, p.ApprovedAt = actor, &now
		return nil
	})
}

// ClosePromotion stops new enrolments. Customers already in keep their cycles.
func (u *Usecase) ClosePromotion(ctx context.Context, tenantID, id string) (*dom.Promotion, error) {
	return u.movePromotion(ctx, tenantID, id, dom.PromotionActive, dom.PromotionClosed, func(*dom.Promotion) error { return nil })
}

func (u *Usecase) movePromotion(ctx context.Context, tenantID, id, from, to string, set func(*dom.Promotion) error) (*dom.Promotion, error) {
	var out *dom.Promotion
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		p, err := u.Repo.GetPromotion(ctx, tenantID, id)
		if err != nil {
			return err
		}
		if p.Status != from {
			return fmt.Errorf("%w: the offer is %s, not %s", dom.ErrConflict, p.Status, from)
		}
		p.Status = to
		if err := set(p); err != nil {
			return err
		}
		if err := u.Repo.SetPromotionStatus(ctx, p, from); err != nil {
			return err
		}
		out = p
		return u.emit(ctx, "Promotion", p.ID, "billing.promotion."+strings.ToLower(to)+".v1", tenantID, p.BrandID,
			map[string]any{"tenant_id": tenantID, "promotion": p, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
	})
	return out, err
}

// Enrol puts a plan in an offer.
func (u *Usecase) Enrol(ctx context.Context, tenantID, subscriptionID, promotionID, actor string) ([]dom.Enrolment, error) {
	var out []dom.Enrolment
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := u.Repo.GetSubscriptionForUpdate(ctx, tenantID, subscriptionID)
		if err != nil {
			return err
		}
		p, err := u.Repo.GetPromotion(ctx, tenantID, promotionID)
		if err != nil {
			return err
		}
		if err := p.CanEnrol(s, u.Now()); err != nil {
			return err
		}
		if err := u.Repo.Enrol(ctx, tenantID, promotionID, subscriptionID, actor); err != nil {
			return err
		}
		if out, err = u.Repo.Enrolments(ctx, tenantID, subscriptionID); err != nil {
			return err
		}
		return u.emit(ctx, "Subscription", s.ID, "billing.promotion.enrolled.v1", tenantID, s.BrandID, map[string]any{
			"tenant_id": tenantID, "subscription_id": s.ID, "promotion_id": p.ID, "code": p.Code, "promotion_version": p.Version,
			"terms_reference": p.TermsReference, "enrolled_by": actor, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
	})
	return out, err
}

// ─── Payments and write-offs ─────────────────────────────────────────────────

// Settle records settled money against an invoice. The same settlement twice
// changes nothing. A discount cycle counts here, and only when the invoice is
// paid in full.
func (u *Usecase) Settle(ctx context.Context, tenantID, invoiceID, settlementID string, amount int64, currency string, at time.Time) error {
	if settlementID == "" || amount <= 0 {
		return dom.Invalid("a settlement needs its id and an amount above zero")
	}
	_, err := u.receive(ctx, &dom.Receipt{TenantID: tenantID, InvoiceID: invoiceID, Kind: dom.ReceiptSettlement, Reference: settlementID,
		AmountMinorUnits: amount, CurrencyCode: currency, CreatedBy: serviceActor, OccurredAt: at}, false)
	return err
}

// WriteOff forgives what an invoice still owes, or part of it. amount 0 is all
// of it. The reason goes to the Evidence Ledger first.
func (u *Usecase) WriteOff(ctx context.Context, tenantID, invoiceID, reference string, amount int64, reason, actor string) (*billing.Invoice, error) {
	switch {
	case actor == "":
		return nil, dom.ErrIdentityRequired
	case strings.TrimSpace(reason) == "":
		return nil, dom.Invalid("reason is required")
	case amount < 0:
		return nil, dom.Invalid("amount_minor_units cannot be negative")
	}
	return u.receive(ctx, &dom.Receipt{TenantID: tenantID, InvoiceID: invoiceID, Kind: dom.ReceiptWriteOff, Reference: reference,
		AmountMinorUnits: amount, Reason: reason, CreatedBy: actor, OccurredAt: u.Now().UTC()}, true)
}

// Refresh recomputes what an invoice owes after a credit or debit note, inside
// the note's transaction. It never counts a discount cycle: how a credited
// invoice counts is for Finance to approve.
func (u *Usecase) Refresh(ctx context.Context, tenantID, invoiceID string) error {
	b, err := u.Repo.LockBalance(ctx, tenantID, invoiceID)
	if err != nil {
		return err
	}
	return u.Repo.SetPaymentStatus(ctx, tenantID, invoiceID, b.Status())
}

func (u *Usecase) receive(ctx context.Context, r *dom.Receipt, writeOff bool) (*billing.Invoice, error) {
	var out *billing.Invoice
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		before, err := u.Repo.LockBalance(ctx, r.TenantID, r.InvoiceID)
		if err != nil {
			return err
		}
		inv, err := u.Invoices.GetInvoice(ctx, r.TenantID, r.InvoiceID)
		if err != nil {
			return err
		}
		if inv == nil {
			return dom.ErrNotFound
		}
		if inv.Status != billing.StatusIssued {
			return fmt.Errorf("%w: the invoice is %s, not ISSUED", dom.ErrConflict, inv.Status)
		}
		if writeOff {
			r.CurrencyCode = inv.CurrencyCode
			if r.AmountMinorUnits == 0 {
				r.AmountMinorUnits = before.Outstanding()
			}
			if before.Outstanding() <= 0 || r.AmountMinorUnits > before.Outstanding() {
				return fmt.Errorf("%w: the invoice owes %d minor units", dom.ErrConflict, max(before.Outstanding(), 0))
			}
			if r.EvidenceID, err = u.record(ctx, inv, "write_off", map[string]any{"reference": r.Reference,
				"amount_minor_units": r.AmountMinorUnits, "reason": r.Reason, "written_off_by": r.CreatedBy}); err != nil {
				return err
			}
		} else if r.CurrencyCode != inv.CurrencyCode {
			return fmt.Errorf("%w: settled in %s, invoiced in %s", dom.ErrConflict, r.CurrencyCode, inv.CurrencyCode)
		}
		added, err := u.Repo.AddReceipt(ctx, r)
		if err != nil {
			return err
		}
		if !added {
			out = inv
			return nil
		}
		after, err := u.Repo.LockBalance(ctx, r.TenantID, r.InvoiceID)
		if err != nil {
			return err
		}
		if err := u.Repo.SetPaymentStatus(ctx, r.TenantID, r.InvoiceID, after.Status()); err != nil {
			return err
		}
		if after.Status() == dom.Paid {
			if err := u.Repo.CountCycles(ctx, r.TenantID, r.InvoiceID); err != nil {
				return err
			}
		}
		event := "billing.invoice.payment_recorded.v1"
		if writeOff {
			event = "billing.invoice.written_off.v1"
		}
		if err := u.emit(ctx, "Invoice", inv.InvoiceID, event, r.TenantID, inv.BrandID, map[string]any{
			"invoice_id": inv.InvoiceID, "invoice_number": inv.InvoiceNumber, "tenant_id": r.TenantID, "brand_id": inv.BrandID,
			"account_id": inv.AccountID, "reference": r.Reference, "amount_minor_units": r.AmountMinorUnits,
			"outstanding_minor_units": after.Outstanding(), "currency_code": inv.CurrencyCode, "payment_status": after.Status(),
			"reason": r.Reason, "evidence_id": r.EvidenceID, "recorded_by": r.CreatedBy,
			"data_residency_region": inv.DataResidencyRegion, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC(),
		}); err != nil {
			return err
		}
		out, err = u.Invoices.GetInvoice(ctx, r.TenantID, r.InvoiceID)
		return err
	})
	return out, err
}

// record writes an invoice fact to the Evidence Ledger. Without evidence the
// action does not happen (ZN-ADR-012).
func (u *Usecase) record(ctx context.Context, inv *billing.Invoice, action string, facts map[string]any) (string, error) {
	facts["action"] = action
	facts["invoice_id"] = inv.InvoiceID
	facts["invoice_number"] = inv.InvoiceNumber
	facts["total_minor_units"] = inv.TotalMinorUnits
	facts["currency_code"] = inv.CurrencyCode
	return evidenceclient.Record(ctx, u.Evidence, &evidenceclient.AppendRequest{TenantID: inv.TenantID, AggregateType: "Invoice",
		AggregateID: inv.InvoiceID, ProducerService: source, OccurredAt: u.Now().UTC(), JurisdictionCode: inv.JurisdictionCode,
		DataResidencyRegion: inv.DataResidencyRegion, CorrelationID: correlation(ctx), Payload: facts})
}
