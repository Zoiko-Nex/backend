package http

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	dom "zoikonex/order-management-provisioning/internal/domain/lineallocation"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	uclineallocation "zoikonex/order-management-provisioning/internal/usecase/lineallocation"
)

// WithLineAllocations attaches the internal lines (#193).
func (h *HTTPHandler) WithLineAllocations(uc *uclineallocation.Usecase) *HTTPHandler {
	h.lineAllocations = uc
	return h
}

// LineAllocations answers GET and POST /v1/line-allocations.
func (h *HTTPHandler) LineAllocations(change bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tenant, brand := GetTenantID(r.Context()), GetBrandID(r.Context())
		if h.lineAllocations == nil {
			writeErrorReq(w, r, http.StatusServiceUnavailable, "NOT_CONFIGURED", "Internal lines are not configured on this deployment.")
			return
		}
		if brand == "" || brand == uuid.Nil.String() {
			writeErrorReq(w, r, http.StatusBadRequest, "BRAND_REQUIRED", "Choose a brand first.")
			return
		}
		var lines []dom.Line
		var err error
		if change {
			var c dom.Change
			if readBody(r, 256<<10, &c) != nil {
				writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", "the body is not valid JSON")
				return
			}
			lines, err = h.lineAllocations.Set(r.Context(), tenant, brand, pgstore.GetActorID(r.Context()), c)
		} else {
			lines, err = h.lineAllocations.List(r.Context(), tenant, brand)
		}
		switch {
		case err == nil:
			respondJSON(w, http.StatusOK, map[string]any{"data": append([]dom.Line{}, lines...)})
		case errors.Is(err, dom.ErrInvalid):
			writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		case errors.Is(err, dom.ErrNotFound):
			writeErrorReq(w, r, http.StatusNotFound, "LINE_NOT_FOUND", err.Error())
		case errors.Is(err, evidenceclient.ErrUnavailable):
			writeErrorReq(w, r, http.StatusServiceUnavailable, "EVIDENCE_UNAVAILABLE", err.Error())
		default:
			slog.ErrorContext(r.Context(), "line allocations", "error", err.Error())
			writeErrorReq(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The request could not be handled.")
		}
	}
}
