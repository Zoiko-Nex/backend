package http

import (
	"errors"
	"net/http"

	"github.com/google/uuid"

	dom "zoikonex/usage-ingestion-mediation/internal/domain/lineusage"
)

// UsageFigures answers GET /v1/usage/figures?brand_id=&from=&to=: totals only,
// no line's own usage.
func (h *Handler) UsageFigures(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if uuid.Validate(q.Get("brand_id")) != nil {
		writeErrorCtx(w, r, http.StatusBadRequest, "INVALID_INPUT", "brand_id must be a UUID", false)
		return
	}
	months, err := h.LineUsage.Months(r.Context(), GetTenantID(r.Context()), q.Get("brand_id"), q.Get("from"), q.Get("to"))
	switch {
	case errors.Is(err, dom.ErrInvalid):
		writeErrorCtx(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error(), false)
	case err != nil:
		h.logger.ErrorContext(r.Context(), "usage figures failed", "error", err.Error())
		writeErrorCtx(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "the usage could not be read", true)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"months": append([]dom.Month{}, months...)})
	}
}
