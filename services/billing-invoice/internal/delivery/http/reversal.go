package http

import (
	"net/http"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func (h *RecurringHandler) ListReversals(w http.ResponseWriter, r *http.Request) {
	invoice, status, limit, offset, ok := billPage(w, r)
	if !ok {
		return
	}
	list, err := h.uc.Reversals(r.Context(), tenantID(r), invoice, status, limit, offset)
	if list == nil {
		list = []dom.Reversal{}
	}
	reply(w, http.StatusOK, map[string]any{"data": list}, err)
}

// DecideReversal answers POST /v1/payment-reversals/{id}/decide.
func (h *RecurringHandler) DecideReversal(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	var d dom.ReversalDecision
	if !ok || !decode(w, r, &d) {
		return
	}
	v, err := h.uc.DecideReversal(r.Context(), tenantID(r), id, d, person(r))
	reply(w, http.StatusOK, v, err)
}
