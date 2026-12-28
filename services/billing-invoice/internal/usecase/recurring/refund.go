package recurring

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// Refunds sends an approved refund to payments. Sending the same one again
// answers with its recorded outcome.
type Refunds interface {
	Send(ctx context.Context, r *dom.BillRefund) (RefundAnswer, error)
}

// RefundAnswer is what payments said. Status is COMPLETED, FAILED, or anything
// else while the provider is still working on it.
type RefundAnswer struct {
	Status, EvidenceID, FailureReason string
	Simulated                         bool
}

// RefundRequest is what staff send. Amount 0 is all the policy allows.
type RefundRequest struct {
	TenantID, InvoiceID, PaymentID, SubscriptionID, Reference string
	Case, ServiceEndedOn, Reason, Proof, ExceptionReason      string
	// ServiceNotAvailable is the person's statement that the service was never
	// provided and could not have been used. No usage alone does not show that.
	ServiceNotAvailable bool
	Amount              int64
	Actor               string
	SuperAdmin          bool
}

// QuoteRefund answers what the policy gives for a case, changing nothing.
func (u *Usecase) QuoteRefund(ctx context.Context, q RefundRequest) (*dom.RefundQuote, error) {
	var out *dom.RefundQuote
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		inv, err := u.issued(ctx, q.TenantID, q.InvoiceID)
		if err != nil {
			return err
		}
		out, _, err = u.quote(ctx, inv, &q)
		return err
	})
	return out, err
}

// quote applies the policy in force on the bill's issue date and picks the
// payment to give back.
func (u *Usecase) quote(ctx context.Context, inv *billing.Invoice, q *RefundRequest) (*dom.RefundQuote, *dom.BillPayment, error) {
	if inv.IssueDate == nil {
		return nil, nil, fmt.Errorf("%w: the invoice has no issue date", dom.ErrConflict)
	}
	today, err := u.today(ctx, inv.TenantID, inv.BrandID)
	if err != nil {
		return nil, nil, err
	}
	ask := dom.RefundAsk{Case: q.Case, SubscriptionID: q.SubscriptionID}
	if q.ServiceEndedOn != "" {
		d, err := time.Parse(time.DateOnly, q.ServiceEndedOn)
		if err != nil || d.After(today) {
			return nil, nil, dom.Invalid("service_ended_on must be a date, today or earlier")
		}
		ask.ServiceEndedOn = &d
	}
	payments, err := u.Repo.BillPayments(ctx, inv.TenantID, inv.InvoiceID)
	if err != nil {
		return nil, nil, err
	}
	var pay *dom.BillPayment
	for i := range payments {
		if payments[i].PaymentID == q.PaymentID || (q.PaymentID == "" && len(payments) == 1) {
			pay = &payments[i]
		}
	}
	switch {
	case len(payments) == 0:
		return nil, nil, fmt.Errorf("%w: no settled payment is recorded on this invoice", dom.ErrConflict)
	case pay == nil && q.PaymentID == "":
		return nil, nil, dom.Invalid("this invoice has %d payments: name one in payment_id", len(payments))
	case pay == nil:
		return nil, nil, dom.ErrNotFound
	}
	s, err := u.Repo.GetSettings(ctx, inv.TenantID, inv.BrandID)
	if err != nil {
		return nil, nil, err
	}
	paidOn, err := s.Today(pay.PaidAt)
	if err != nil {
		return nil, nil, err
	}
	ask.DaysSincePaid = int(today.Sub(paidOn).Hours() / 24)

	lines, err := u.billLines(ctx, inv.TenantID, inv.InvoiceID, q.SubscriptionID)
	if err != nil {
		return nil, nil, err
	}
	if q.Case == dom.CaseGuarantee {
		if ask.CancelledAfter, err = u.cancelledAfter(ctx, inv.TenantID, s, lines); err != nil {
			return nil, nil, err
		}
	}
	policy, err := u.policyOn(ctx, inv.TenantID, inv.BrandID, inv.IssueDate.Format(time.DateOnly))
	if err != nil {
		return nil, nil, err
	}
	allowed, proof, err := policy.Allowed(ask, lines, inv.TotalMinorUnits, inv.CurrencyCode)
	if err != nil {
		return nil, nil, err
	}
	taken, err := u.Repo.RefundTaken(ctx, inv.TenantID, inv.InvoiceID, q.SubscriptionID)
	if err != nil {
		return nil, nil, err
	}
	out := &dom.RefundQuote{Allowed: max(min(allowed-taken, pay.Left), 0), CurrencyCode: inv.CurrencyCode, ProofRequired: proof, Payments: payments}
	if policy != nil {
		out.PolicyID, out.PolicyVersion, out.Disclosure = policy.ID, policy.Version, policy.Disclosure
	}
	return out, pay, nil
}

func (u *Usecase) cancelledAfter(ctx context.Context, tenantID string, s *dom.Settings, lines []dom.BillLine) (map[string]int, error) {
	out := map[string]int{}
	for _, l := range lines {
		if l.SubscriptionID == "" {
			continue
		}
		plan, err := u.Repo.GetSubscription(ctx, tenantID, l.SubscriptionID)
		if err != nil {
			return nil, err
		}
		if plan.CancelledAt == nil {
			continue
		}
		on, err := s.Today(*plan.CancelledAt)
		if err != nil {
			return nil, err
		}
		out[plan.ID] = int(on.Sub(plan.StartedOn).Hours() / 24)
	}
	return out, nil
}

// billLines adds a plan's discounts to its price, tax included. Of the fees only
// the refundable ones are in it.
func (u *Usecase) billLines(ctx context.Context, tenantID, invoiceID, subscriptionID string) ([]dom.BillLine, error) {
	items, err := u.Invoices.GetInvoiceLineItems(ctx, invoiceID)
	if err != nil {
		return nil, err
	}
	var out []dom.BillLine
	at := map[string]int{}
	known := subscriptionID == ""
	for _, it := range items {
		known = known || it.SubscriptionID == subscriptionID
		if it.LineKind == dom.LineFee {
			continue
		}
		key := it.SubscriptionID + "|" + it.ProductID
		i, ok := at[key]
		if !ok {
			i = len(out)
			at[key] = i
			out = append(out, dom.BillLine{SubscriptionID: it.SubscriptionID, ProductID: it.ProductID, From: it.PeriodStart, To: it.PeriodEnd})
		}
		out[i].AmountMinorUnits += it.LineAmountMinorUnits + it.TaxAmountMinorUnits
	}
	if !known {
		return nil, dom.Invalid("subscription_id is not on this invoice")
	}
	fees, err := u.Repo.FeeCharges(ctx, tenantID, "", invoiceID, dom.FeeBilled, 1000, 0)
	for _, f := range fees {
		if f.Refundable {
			out = append(out, dom.BillLine{SubscriptionID: f.SubscriptionID, AmountMinorUnits: f.Amount + f.Tax})
		}
	}
	return out, err
}

// RequestRefund asks for money back on a paid bill. A super admin's is approved
// at once. A tenant's own staff follow the tenant's policy: approved at once, or
// left for a second person.
func (u *Usecase) RequestRefund(ctx context.Context, q RefundRequest) (*dom.BillRefund, error) {
	switch {
	case q.Actor == "":
		return nil, dom.ErrIdentityRequired
	case strings.TrimSpace(q.Reason) == "":
		return nil, dom.Invalid("reason is required")
	case q.Amount < 0:
		return nil, dom.Invalid("amount_minor_units cannot be negative")
	case !dom.KnownRefundCase(q.Case):
		return nil, dom.Invalid("case is not one of the refund cases")
	case q.Case == dom.CaseNoService && !q.ServiceNotAvailable:
		return nil, dom.Invalid("NO_SERVICE needs service_not_available: true. A customer who had service but did not use it is another case")
	}
	// Another service is asked before the transaction: it may be slow.
	if _, err := u.issued(ctx, q.TenantID, q.InvoiceID); err != nil {
		return nil, err
	}
	if err := u.mayRefund(ctx, q.TenantID, q.InvoiceID, ""); err != nil {
		return nil, err
	}
	var x *dom.BillRefund
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if _, err := u.Repo.LockBalance(ctx, q.TenantID, q.InvoiceID); err != nil {
			return err
		}
		if err := u.notReversed(ctx, q.TenantID, q.InvoiceID, ""); err != nil { // one may have come in since
			return err
		}
		inv, err := u.issued(ctx, q.TenantID, q.InvoiceID)
		if err != nil {
			return err
		}
		quote, pay, err := u.quote(ctx, inv, &q)
		if err != nil {
			return err
		}
		amount := q.Amount
		if amount == 0 {
			amount = quote.Allowed
		}
		switch {
		case amount == 0:
			return fmt.Errorf("%w: the policy gives nothing back here; send amount_minor_units and exception_reason to refund anyway", dom.ErrConflict)
		case amount > min(pay.Left, inv.TotalMinorUnits):
			return fmt.Errorf("%w: %d minor units of this payment can still be refunded", dom.ErrConflict, min(pay.Left, inv.TotalMinorUnits))
		case amount > quote.Allowed && strings.TrimSpace(q.ExceptionReason) == "":
			return fmt.Errorf("%w: the policy allows %d minor units; more needs an exception_reason", dom.ErrConflict, quote.Allowed)
		case quote.ProofRequired && strings.TrimSpace(q.Proof) == "":
			return dom.Invalid("proof is required for this case: say what shows it, and where it is kept")
		}
		x = &dom.BillRefund{TenantID: q.TenantID, BrandID: inv.BrandID, Region: inv.DataResidencyRegion, InvoiceID: inv.InvoiceID,
			InvoiceNumber: inv.InvoiceNumber, PaymentID: pay.PaymentID, SubscriptionID: q.SubscriptionID, Reference: q.Reference, Case: q.Case,
			PolicyID: quote.PolicyID, Allowed: quote.Allowed, Amount: amount, CurrencyCode: inv.CurrencyCode, ServiceEndedOn: q.ServiceEndedOn,
			Reason: q.Reason, Proof: strings.TrimSpace(q.Proof), RequestedBy: q.Actor}
		if amount > quote.Allowed {
			x.ExceptionReason = q.ExceptionReason
		}
		if err := u.Repo.AddRefund(ctx, x); err != nil {
			return err
		}
		second, err := u.refundNeedsSecond(ctx, inv.TenantID, inv.BrandID)
		if err != nil {
			return err
		}
		if q.SuperAdmin || !second {
			return u.approveRefund(ctx, inv, x, q.Actor, "")
		}
		return u.emitRefund(ctx, x, "requested")
	})
	if err != nil {
		return nil, err
	}
	return u.sendApproved(ctx, x)
}

// refundNeedsSecond follows the terms in force today: a second person until the
// tenant's policy says otherwise.
func (u *Usecase) refundNeedsSecond(ctx context.Context, tenantID, brandID string) (bool, error) {
	today, err := u.today(ctx, tenantID, brandID)
	if err != nil {
		return false, err
	}
	p, err := u.policyOn(ctx, tenantID, brandID, today.Format(time.DateOnly))
	return p == nil || p.SecondPersonRequired, err
}

// DecideRefund approves or rejects a waiting refund. Whoever asked for it cannot
// approve it, unless they are a super admin. Anyone may reject.
func (u *Usecase) DecideRefund(ctx context.Context, tenantID, id string, approve bool, note, actor string, superAdmin bool) (*dom.BillRefund, error) {
	switch {
	case actor == "":
		return nil, dom.ErrIdentityRequired
	case !approve && strings.TrimSpace(note) == "":
		return nil, dom.Invalid("note is required: say why it is rejected")
	}
	if approve {
		seen, err := u.refund(ctx, tenantID, id)
		if err != nil {
			return nil, err
		}
		if err := u.mayRefund(ctx, tenantID, seen.InvoiceID, seen.PaymentID); err != nil {
			return nil, err
		}
	}
	var x *dom.BillRefund
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		if x, err = u.Repo.LockRefund(ctx, tenantID, id); err != nil {
			return err
		}
		if x.Status != dom.RefundPending {
			return fmt.Errorf("%w: this refund is already %s", dom.ErrConflict, strings.ToLower(x.Status))
		}
		if approve {
			if !superAdmin && strings.EqualFold(x.RequestedBy, actor) {
				return dom.ErrSelfApproval
			}
			inv, err := u.issued(ctx, tenantID, x.InvoiceID)
			if err != nil {
				return err
			}
			return u.approveRefund(ctx, inv, x, actor, note)
		}
		now := u.Now().UTC()
		x.Status, x.DecidedBy, x.DecidedAt, x.DecisionNote = dom.RefundRejected, actor, &now, note
		if err := u.Repo.UpdateRefund(ctx, x, dom.RefundPending); err != nil {
			return err
		}
		return u.emitRefund(ctx, x, "rejected")
	})
	if err != nil {
		return nil, err
	}
	return u.sendApproved(ctx, x)
}

func (u *Usecase) approveRefund(ctx context.Context, inv *billing.Invoice, x *dom.BillRefund, approver, note string) error {
	err := u.notReversed(ctx, x.TenantID, x.InvoiceID, x.PaymentID)
	if err != nil {
		return err
	}
	if x.EvidenceID, err = u.record(ctx, inv, "refund_approved", map[string]any{"bill_refund_id": x.ID, "refund_amount_minor_units": x.Amount,
		"allowed_minor_units": x.Allowed, "policy_id": x.PolicyID, "case": x.Case, "reason": x.Reason, "proof": x.Proof,
		"exception_reason": x.ExceptionReason, "requested_by": x.RequestedBy, "approved_by": approver}); err != nil {
		return err
	}
	now := u.Now().UTC()
	x.Status, x.DecidedBy, x.DecidedAt, x.DecisionNote = dom.RefundApproved, approver, &now, note
	if err := u.Repo.UpdateRefund(ctx, x, dom.RefundPending); err != nil {
		return err
	}
	return u.emitRefund(ctx, x, "approved")
}

// SendRefund sends an approved refund again, for example after payments was down.
func (u *Usecase) SendRefund(ctx context.Context, tenantID, id string) (*dom.BillRefund, error) {
	x, err := u.refund(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	if x.Status != dom.RefundApproved {
		return nil, fmt.Errorf("%w: this refund is %s, not approved and unsent", dom.ErrConflict, strings.ToLower(x.Status))
	}
	if err := u.mayRefund(ctx, tenantID, x.InvoiceID, x.PaymentID); err != nil {
		return nil, err
	}
	return u.sendApproved(ctx, x)
}

func (u *Usecase) refund(ctx context.Context, tenantID, id string) (x *dom.BillRefund, err error) {
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) (err error) {
		x, err = u.Repo.LockRefund(ctx, tenantID, id)
		return err
	})
	return x, err
}

// sendApproved runs after the decision is saved, so a fault here never loses it:
// the refund stays APPROVED with a note, and sending again is safe.
func (u *Usecase) sendApproved(ctx context.Context, x *dom.BillRefund) (*dom.BillRefund, error) {
	if x.Status != dom.RefundApproved {
		return x, nil
	}
	note := "the payments connection is not set up; send it again once it is"
	if u.Refunds != nil {
		a, err := u.Refunds.Send(ctx, x)
		switch {
		case err != nil:
			note = "not confirmed by payments: " + err.Error()
		case a.Simulated:
			note = "payments answered with a simulated refund; no money moved"
		case a.Status == "COMPLETED":
			return u.RefundPaid(ctx, x.TenantID, x.ID, x.InvoiceID, x.Amount, x.CurrencyCode, a.EvidenceID)
		case a.Status == "FAILED":
			return u.closeRefund(ctx, x, dom.RefundFailed, "the payment company refused it: "+a.FailureReason)
		default:
			note = "the payment company is still working on it"
		}
	}
	return u.closeRefund(ctx, x, dom.RefundApproved, note)
}

// closeRefund saves an answer that moved no money. If the money was confirmed
// meanwhile, that stands.
func (u *Usecase) closeRefund(ctx context.Context, x *dom.BillRefund, status, note string) (*dom.BillRefund, error) {
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		now, err := u.Repo.LockRefund(ctx, x.TenantID, x.ID)
		if err != nil {
			return err
		}
		x = now
		if x.Status != dom.RefundApproved {
			return nil
		}
		x.Status, x.StatusNote = status, note
		if err := u.Repo.UpdateRefund(ctx, x, dom.RefundApproved); err != nil || status == dom.RefundApproved {
			return err
		}
		return u.emitRefund(ctx, x, "failed")
	})
	return x, err
}

// RefundPaid records money that has gone back: a credit note, less paid on the
// bill, and the discount month when it is owed. Repeating it changes nothing.
func (u *Usecase) RefundPaid(ctx context.Context, tenantID, id, invoiceID string, amount int64, currency, evidenceID string) (*dom.BillRefund, error) {
	var x *dom.BillRefund
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		// The bill first, as everywhere: two payments' refunds must not each
		// miss the other's credit note.
		owed, err := u.Repo.LockBalance(ctx, tenantID, invoiceID)
		if err != nil {
			return err
		}
		if x, err = u.Repo.LockRefund(ctx, tenantID, id); err != nil {
			return err
		}
		if x.InvoiceID != invoiceID || x.Amount != amount || x.CurrencyCode != currency {
			return fmt.Errorf("%w: payments refunded %d %s, but refund %s is for %d %s", dom.ErrConflict, amount, currency, id, x.Amount, x.CurrencyCode)
		}
		if x.Status == dom.RefundPaid {
			return nil
		}
		if x.Status != dom.RefundApproved {
			return fmt.Errorf("%w: money went back for refund %s, which is %s", dom.ErrConflict, id, x.Status)
		}
		inv, err := u.issued(ctx, tenantID, invoiceID)
		if err != nil {
			return err
		}
		// Money the customer had overpaid goes back first; only the rest lowers
		// the bill.
		if credit := x.Amount - max(-owed.Outstanding(), 0); credit > 0 {
			if x.CreditNoteID, err = u.credit(ctx, inv, "CN-R-"+x.ID, "REFUND_"+x.Case, x.Reason, x.EvidenceID, credit, true); err != nil {
				return err
			}
		}
		now := u.Now().UTC()
		x.Status, x.StatusNote, x.PaidAt = dom.RefundPaid, "", &now
		if err := u.Repo.UpdateRefund(ctx, x, dom.RefundApproved); err != nil {
			return err
		}
		if err := u.receive(ctx, &dom.Receipt{TenantID: tenantID, InvoiceID: invoiceID, Kind: dom.ReceiptRefund, Reference: x.ID, PaymentID: x.PaymentID,
			AmountMinorUnits: x.Amount, CurrencyCode: currency, Reason: x.Reason, EvidenceID: evidenceID, CreatedBy: x.DecidedBy, OccurredAt: now}); err != nil {
			return err
		}
		if err := u.restoreMonth(ctx, x); err != nil {
			return err
		}
		return u.emitRefund(ctx, x, "paid")
	})
	return x, err
}

// credit makes a credit note with its share of the tax, and answers its id.
func (u *Usecase) credit(ctx context.Context, inv *billing.Invoice, number, code, reason, evidenceID string, credit int64, refunded bool) (string, error) {
	notes, err := u.Invoices.ListCreditNotesByInvoice(ctx, inv.TenantID, inv.InvoiceID)
	if err != nil {
		return "", err
	}
	var before, taxBefore int64
	for _, n := range notes {
		if n.Status != billing.NoteVoided {
			before += n.TotalCreditMinorUnits
			taxBefore += n.TaxCreditMinorUnits
		}
	}
	tax, err := dom.CreditTax(credit, before, taxBefore, inv.TaxAmountMinorUnits, inv.TotalMinorUnits, inv.CurrencyCode)
	if err != nil {
		return "", err
	}
	cn, event, err := billing.NewCreditNote(uuid.NewString(), inv, number, code, reason, credit-tax, tax, inv.TaxDecisionID, evidenceID, correlation(ctx))
	if err != nil {
		return "", err
	}
	if refunded {
		cn.Status, event.Status = billing.NoteRefunded, billing.NoteRefunded
	}
	if err := u.Invoices.CreateCreditNote(ctx, cn); err != nil {
		return "", err
	}
	return cn.CreditNoteID, u.emit(ctx, "CreditNote", cn.CreditNoteID, event.EventType, inv.TenantID, inv.BrandID, event)
}

// restoreMonth gives a discount month back when the whole bill was refunded
// because there was no service (Lennox sir, 2026-12-28). Any refund for another
// case on the bill means the customer kept a benefit, so nothing is given back.
func (u *Usecase) restoreMonth(ctx context.Context, x *dom.BillRefund) error {
	owed, err := u.Repo.LockBalance(ctx, x.TenantID, x.InvoiceID)
	if err != nil || owed.Status() != dom.Refunded {
		return err
	}
	all, err := u.Repo.ListRefunds(ctx, x.TenantID, x.InvoiceID, dom.RefundPaid, 1000, 0)
	if err != nil {
		return err
	}
	for _, r := range all {
		if r.Case != dom.CaseNoService {
			return nil
		}
	}
	n, err := u.Repo.RestoreCycles(ctx, x.TenantID, x.InvoiceID, x.ID, "")
	if err != nil || n == 0 {
		return err
	}
	return u.emitRestored(ctx, x.TenantID, x.BrandID, x.InvoiceID, "bill_refund_id", x.ID, n)
}

// emitRestored tells what gave the discount month back: because is the field
// that names it.
func (u *Usecase) emitRestored(ctx context.Context, tenantID, brandID, invoiceID, because, id string, months int64) error {
	return u.emit(ctx, "Invoice", invoiceID, "billing.promotion_cycle.restored.v1", tenantID, brandID, map[string]any{
		"tenant_id": tenantID, "brand_id": brandID, "invoice_id": invoiceID, because: id, "months": months,
		"correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
}

func (u *Usecase) BillRefunds(ctx context.Context, tenantID, invoiceID, status string, limit, offset int) ([]dom.BillRefund, error) {
	return u.Repo.ListRefunds(ctx, tenantID, invoiceID, status, limit, offset)
}

func (u *Usecase) emitRefund(ctx context.Context, x *dom.BillRefund, what string) error {
	return u.emit(ctx, "BillRefund", x.ID, "billing.bill_refund."+what+".v1", x.TenantID, x.BrandID, map[string]any{
		"tenant_id": x.TenantID, "refund": x, "correlation_id": correlation(ctx), "timestamp": u.Now().UTC()})
}
