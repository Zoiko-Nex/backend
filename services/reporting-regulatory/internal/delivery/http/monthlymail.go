package http

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"

	dom "zoikonex/reporting-regulatory/internal/domain/monthlymail"
)

// GetMonthlyMail answers GET /v1/monthly-mail?brand_id=.
func (h *HTTPHandler) GetMonthlyMail(w http.ResponseWriter, r *http.Request) {
	brand := normalizeID(r.URL.Query().Get("brand_id"))
	if uuid.Validate(brand) != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_INPUT", "brand_id must be a UUID", false)
		return
	}
	v, err := h.MonthlyMail.View(r.Context(), GetTenantID(r.Context()), brand)
	h.replyMonthlyMail(w, r, v, err)
}

// SaveMonthlyMail answers POST /v1/monthly-mail.
func (h *HTTPHandler) SaveMonthlyMail(w http.ResponseWriter, r *http.Request) {
	var b struct {
		BrandID    string   `json:"brand_id"`
		BrandName  string   `json:"brand_name"`
		Recipients []string `json:"recipients"`
		Enabled    *bool    `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil || b.Enabled == nil || uuid.Validate(normalizeID(b.BrandID)) != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_INPUT", "body must be JSON with brand_id, brand_name, recipients and enabled", false)
		return
	}
	s := &dom.Settings{TenantID: GetTenantID(r.Context()), BrandID: normalizeID(b.BrandID), BrandName: b.BrandName, Recipients: b.Recipients,
		Enabled: *b.Enabled, UpdatedBy: actorOf(r), CorrelationID: GetCorrelationID(r.Context())}
	err := h.MonthlyMail.Save(r.Context(), s)
	if err != nil {
		h.replyMonthlyMail(w, r, nil, err)
		return
	}
	v, err := h.MonthlyMail.View(r.Context(), s.TenantID, s.BrandID)
	h.replyMonthlyMail(w, r, v, err)
}

func (h *HTTPHandler) replyMonthlyMail(w http.ResponseWriter, r *http.Request, v any, err error) {
	switch {
	case errors.Is(err, dom.ErrInvalid):
		writeError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error(), false)
	case err != nil:
		h.logger.ErrorContext(r.Context(), "monthly email settings", "error", err.Error())
		writeError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "the monthly email settings could not be read or saved", true)
	default:
		writeJSON(w, http.StatusOK, v)
	}
}
