package http

import "net/http"

// Figures answers GET /v1/billing-figures?brand_id=&from=&to=: sums only, no
// customer's own data.
func (h *RecurringHandler) Figures(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	brand := orOwnBrand(q.Get("brand_id"), r)
	if !ids(w, map[string]string{"brand_id": brand}) {
		return
	}
	f, err := h.uc.Figures(r.Context(), tenantID(r), brand, q.Get("from"), q.Get("to"))
	reply(w, http.StatusOK, f, err)
}
