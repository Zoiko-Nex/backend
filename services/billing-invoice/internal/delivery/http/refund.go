package http

import (
	"net/http"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/recurring"
)

// actionRefundPolicy publishes a tenant's refund terms. Tenant admins have it.
// billing:write does not give it: someone who may refund must not be able to
// write their own rules.
const actionRefundPolicy = "billing:refund-policy:manage"

func (h *RecurringHandler) ListRefundPolicies(w http.ResponseWriter, r *http.Request) {
	brand := orOwnBrand(r.URL.Query().Get("brand_id"), r)
	if !ids(w, map[string]string{"brand_id": brand}) {
		return
	}
	list, err := h.uc.RefundPolicies(r.Context(), tenantID(r), brand)
	if list == nil {
		list = []dom.RefundPolicy{}
	}
	reply(w, http.StatusOK, map[string]any{"data": list}, err)
}

func (h *RecurringHandler) PublishRefundPolicy(w http.ResponseWriter, r *http.Request) {
	var b struct {
		BrandID              string           `json:"brand_id"`
		EffectiveFrom        string           `json:"effective_from"`
		Rules                []dom.RefundRule `json:"rules"`
		Disclosure           string           `json:"disclosure"`
		TermsReference       string           `json:"terms_reference"`
		SecondPersonRequired *bool            `json:"second_person_required"`
		Reason               string           `json:"reason"`
	}
	if !decode(w, r, &b) {
		return
	}
	brand := orOwnBrand(b.BrandID, r)
	if !ids(w, map[string]string{"brand_id": brand}) {
		return
	}
	p, err := h.uc.PublishRefundPolicy(r.Context(), dom.RefundPolicy{TenantID: tenantID(r), BrandID: brand, EffectiveFrom: b.EffectiveFrom,
		Rules: b.Rules, Disclosure: b.Disclosure, TermsReference: b.TermsReference, PublishedBy: person(r), Reason: b.Reason,
		SecondPersonRequired: b.SecondPersonRequired == nil || *b.SecondPersonRequired})
	reply(w, http.StatusCreated, p, err)
}

func (h *RecurringHandler) WithdrawRefundPolicy(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	var b struct {
		BrandID string `json:"brand_id"`
		Reason  string `json:"reason"`
	}
	if !ok || !decode(w, r, &b) {
		return
	}
	brand := orOwnBrand(b.BrandID, r)
	if !ids(w, map[string]string{"brand_id": brand}) {
		return
	}
	p, err := h.uc.WithdrawRefundPolicy(r.Context(), tenantID(r), brand, id, b.Reason, person(r))
	reply(w, http.StatusOK, p, err)
}

// QuoteRefund answers GET /v1/invoices/{id}/refund-quote.
func (h *RecurringHandler) QuoteRefund(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	q := r.URL.Query()
	ask := recurring.RefundRequest{TenantID: tenantID(r), InvoiceID: id, Case: q.Get("case"), PaymentID: q.Get("payment_id"),
		SubscriptionID: q.Get("subscription_id"), ServiceEndedOn: q.Get("service_ended_on")}
	if !ok || !ids(w, map[string]string{"payment_id": ask.PaymentID, "subscription_id": ask.SubscriptionID}) {
		return
	}
	if !dom.KnownRefundCase(ask.Case) {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "case is not one of the refund cases")
		return
	}
	out, err := h.uc.QuoteRefund(r.Context(), ask)
	reply(w, http.StatusOK, out, err)
}

// RequestRefund answers POST /v1/invoices/{id}/refunds: 201 when it is decided,
// 202 when it waits for a second person.
func (h *RecurringHandler) RequestRefund(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	var b struct {
		PaymentID           string `json:"payment_id"`
		SubscriptionID      string `json:"subscription_id"`
		Case                string `json:"case"`
		AmountMinorUnits    *int64 `json:"amount_minor_units"`
		ServiceEndedOn      string `json:"service_ended_on"`
		ServiceNotAvailable bool   `json:"service_not_available"`
		Reason              string `json:"reason"`
		Proof               string `json:"proof"`
		ExceptionReason     string `json:"exception_reason"`
	}
	if !ok || !decode(w, r, &b) || !ids(w, map[string]string{"payment_id": b.PaymentID, "subscription_id": b.SubscriptionID}) {
		return
	}
	amount, ok := optionalAmount(w, b.AmountMinorUnits, "refund all the policy allows")
	if !ok {
		return
	}
	out, err := h.uc.RequestRefund(r.Context(), recurring.RefundRequest{TenantID: tenantID(r), InvoiceID: id, PaymentID: b.PaymentID,
		SubscriptionID: b.SubscriptionID, Reference: r.Header.Get("Idempotency-Key"), Case: b.Case, Amount: amount, ServiceEndedOn: b.ServiceEndedOn,
		ServiceNotAvailable: b.ServiceNotAvailable, Reason: b.Reason, Proof: b.Proof, ExceptionReason: b.ExceptionReason,
		Actor: person(r), SuperAdmin: isSuperAdmin(r)})
	status := http.StatusCreated
	if err == nil && out.Status == dom.RefundPending {
		status = http.StatusAccepted
	}
	reply(w, status, out, err)
}

// DecideRefund answers POST /v1/bill-refunds/{id}/approve and /reject.
func (h *RecurringHandler) DecideRefund(approve bool) http.HandlerFunc {
	return h.decide(func(r *http.Request, id, note string) (any, error) {
		return h.uc.DecideRefund(r.Context(), tenantID(r), id, approve, note, person(r), isSuperAdmin(r))
	})
}

func (h *RecurringHandler) SendRefund(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	out, err := h.uc.SendRefund(r.Context(), tenantID(r), id)
	reply(w, http.StatusOK, out, err)
}

func (h *RecurringHandler) ListRefunds(w http.ResponseWriter, r *http.Request) {
	invoice, status, limit, offset, ok := billPage(w, r)
	if !ok {
		return
	}
	list, err := h.uc.BillRefunds(r.Context(), tenantID(r), invoice, status, limit, offset)
	if list == nil {
		list = []dom.BillRefund{}
	}
	reply(w, http.StatusOK, map[string]any{"data": list}, err)
}
