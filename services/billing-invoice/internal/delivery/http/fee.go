package http

import (
	"net/http"
	"time"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
	uc "github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/recurring"
)

// actionFeeRule writes and publishes a tenant's fees. Tenant admins have it;
// billing:write does not give it.
const actionFeeRule = "billing:fee-rule:manage"

// ScopeFeeEvent lets the service that saw an event report it for a fee.
const ScopeFeeEvent = "platform:billing:fee-event"

func (h *RecurringHandler) ListFeeRules(w http.ResponseWriter, r *http.Request) {
	brand := orOwnBrand(r.URL.Query().Get("brand_id"), r)
	if !ids(w, map[string]string{"brand_id": brand}) {
		return
	}
	rules, err := h.uc.FeeRules(r.Context(), tenantID(r), brand)
	if rules == nil {
		rules = []dom.FeeRule{}
	}
	reply(w, http.StatusOK, map[string]any{"data": rules}, err)
}

func (h *RecurringHandler) DraftFeeRule(w http.ResponseWriter, r *http.Request) {
	var b struct {
		BrandID       string `json:"brand_id"`
		Type          string `json:"fee_type"`
		Kind          string `json:"kind"`
		EffectiveFrom string `json:"effective_from"`
		dom.FeeTerms
	}
	if !decode(w, r, &b) {
		return
	}
	brand := orOwnBrand(b.BrandID, r)
	if !ids(w, map[string]string{"brand_id": brand}) {
		return
	}
	out, err := h.uc.DraftFeeRule(r.Context(), dom.FeeRule{TenantID: tenantID(r), BrandID: brand, Type: b.Type, Kind: b.Kind,
		EffectiveFrom: b.EffectiveFrom, FeeTerms: b.FeeTerms, CreatedBy: person(r)})
	reply(w, http.StatusCreated, out, err)
}

// MoveFeeRule answers POST /v1/fee-rules/{id}/submit, /publish, /suspend and /retire.
func (h *RecurringHandler) MoveFeeRule(to string) http.HandlerFunc {
	return h.withReason(func(r *http.Request, id, reason string) (any, error) {
		return h.uc.MoveFeeRule(r.Context(), tenantID(r), id, to, reason, person(r))
	})
}

func (h *RecurringHandler) withReason(do func(r *http.Request, id, reason string) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		var b struct {
			Reason string `json:"reason"`
		}
		if !ok || !decode(w, r, &b) {
			return
		}
		out, err := do(r, id, b.Reason)
		reply(w, http.StatusOK, out, err)
	}
}

// FeeQuotes answers GET /v1/fee-quotes: what checkout shows before payment.
func (h *RecurringHandler) FeeQuotes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	brand, product, state := orOwnBrand(q.Get("brand_id"), r), q.Get("product_id"), q.Get("jurisdiction_code")
	if brand == "" || product == "" || state == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "brand_id, product_id and jurisdiction_code are required")
		return
	}
	if !ids(w, map[string]string{"brand_id": brand, "product_id": product}) {
		return
	}
	list, err := h.uc.FeeQuotes(r.Context(), tenantID(r), brand, product, state)
	reply(w, http.StatusOK, map[string]any{"data": list}, err)
}

// FeeEvent answers POST /v1/fee-events, for services only.
func (h *RecurringHandler) FeeEvent(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Type           string    `json:"fee_type"`
		Reference      string    `json:"event_reference"`
		SubscriptionID string    `json:"subscription_id"`
		InvoiceID      string    `json:"invoice_id"`
		OccurredAt     time.Time `json:"occurred_at"`
		NoHold         bool      `json:"no_hold"`
	}
	if !decode(w, r, &b) || !ids(w, map[string]string{"subscription_id": b.SubscriptionID, "invoice_id": b.InvoiceID}) {
		return
	}
	out, err := h.uc.ChargeFee(r.Context(), uc.FeeEvent{TenantID: tenantID(r), Type: b.Type, Reference: b.Reference,
		SubscriptionID: b.SubscriptionID, InvoiceID: b.InvoiceID, OccurredAt: b.OccurredAt, NoHold: b.NoHold})
	reply(w, http.StatusOK, out, err)
}

func (h *RecurringHandler) ListFees(w http.ResponseWriter, r *http.Request) {
	invoice, status, limit, offset, ok := billPage(w, r)
	account := r.URL.Query().Get("account_id")
	if !ok || !ids(w, map[string]string{"account_id": account}) {
		return
	}
	list, err := h.uc.FeeCharges(r.Context(), tenantID(r), account, invoice, status, limit, offset)
	if list == nil {
		list = []dom.FeeCharge{}
	}
	reply(w, http.StatusOK, map[string]any{"data": list}, err)
}

func (h *RecurringHandler) WaiveFee() http.HandlerFunc {
	return h.withReason(func(r *http.Request, id, reason string) (any, error) {
		return h.uc.WaiveFee(r.Context(), tenantID(r), id, reason, person(r))
	})
}
