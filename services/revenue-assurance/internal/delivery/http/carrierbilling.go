package http

import "net/http"

// RunCarrierToBilling godoc
// POST /v1/reconciliation-runs/carrier-to-billing
//
// Checks every line ZoikoNex bills against what the carrier reports, records
// a CARRIER_TO_BILLING run, and opens a leakage case per difference. Check
// only: nothing is charged, refunded or changed.
func (h *HTTPHandler) RunCarrierToBilling(w http.ResponseWriter, r *http.Request) {
	if h.carrierBilling == nil {
		writeError(w, http.StatusServiceUnavailable, "NOT_CONFIGURED", "set ORDERING_URL and INTEGRATION_URL to run the carrier to billing check", false)
		return
	}
	res, err := h.carrierBilling.Run(r.Context(), getTenantIDFromCtx(r.Context()), getBrandIDFromCtx(r.Context()), actorOf(r))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "carrier to billing check failed", "error", err.Error())
		writeError(w, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error(), true)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
