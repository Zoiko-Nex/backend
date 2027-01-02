package http

import (
	"net/http"

	uc "github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/recurring"
)

// HoldBilling answers POST /v1/subscriptions/{id}/hold: no bill is made from
// the plan until the hold is ended.
func (h *RecurringHandler) HoldBilling(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	var b struct {
		Reason string `json:"reason"`
	}
	if !ok || !decode(w, r, &b) {
		return
	}
	s, err := h.uc.HoldBilling(r.Context(), tenantID(r), id, b.Reason, subject(r))
	replyPlan(w, http.StatusOK, s, err)
}

// ReleaseBilling answers POST /v1/subscriptions/{id}/end-hold.
func (h *RecurringHandler) ReleaseBilling(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	var b uc.Release
	if !ok || !decode(w, r, &b) {
		return
	}
	b.TenantID, b.ID, b.Actor = tenantID(r), id, subject(r)
	s, err := h.uc.ReleaseBilling(r.Context(), b)
	replyPlan(w, http.StatusOK, s, err)
}

// TrialBills answers GET /v1/trial-bills?brand_id=&month=YYYY-MM.
func (h *RecurringHandler) TrialBills(w http.ResponseWriter, r *http.Request) {
	brand := orOwnBrand(r.URL.Query().Get("brand_id"), r)
	if !ids(w, map[string]string{"brand_id": brand}) {
		return
	}
	out, err := h.uc.TrialBills(r.Context(), tenantID(r), brand, r.URL.Query().Get("month"))
	reply(w, http.StatusOK, out, err)
}
