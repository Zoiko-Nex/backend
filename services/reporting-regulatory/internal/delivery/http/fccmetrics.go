package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"zoikonex/reporting-regulatory/internal/usecase/fccmetrics"
)

// GenerateFCCSIMChangeMetrics answers POST /v1/fcc/sim-change-metrics
// {from, to} (RFC 3339): generates the FCC SIM-change record (47 CFR
// 64.2010(h)(8)) for the caller's tenant and keeps it as a READY export.
func (h *HTTPHandler) GenerateFCCSIMChangeMetrics(w http.ResponseWriter, r *http.Request) {
	if h.fccUC == nil {
		writeError(w, r, http.StatusServiceUnavailable, "NOT_CONFIGURED",
			"set CUSTOMER_ACCOUNT_URL, INTEGRATION_URL and FRAUD_RISK_URL to generate this report", false)
		return
	}
	var req struct {
		From time.Time `json:"from"`
		To   time.Time `json:"to"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.From.IsZero() || req.To.IsZero() {
		writeError(w, r, http.StatusBadRequest, "INVALID_INPUT", "body must be JSON with from and to as RFC 3339 times", false)
		return
	}
	e, content, err := h.fccUC.Generate(r.Context(), fccmetrics.GenerateInput{
		TenantID: GetTenantID(r.Context()), BrandID: GetBrandID(r.Context()), DataResidencyRegion: "us-east-1",
		From: req.From, To: req.To, Actor: actorOf(r), CorrelationID: r.Header.Get("X-Correlation-Id"),
	})
	switch {
	case errors.Is(err, fccmetrics.ErrInvalidPeriod):
		writeError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error(), false)
	case errors.Is(err, fccmetrics.ErrSource):
		h.logger.ErrorContext(r.Context(), "FCC SIM-change record not generated", "error", err.Error())
		writeError(w, r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error(), true)
	case err != nil:
		h.logger.ErrorContext(r.Context(), "FCC SIM-change record failed", "error", err.Error())
		writeError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "the report could not be stored", true)
	default:
		writeJSON(w, http.StatusCreated, map[string]any{
			"export": e, "content_sha256": content.ContentSHA256, "content": json.RawMessage(content.Content),
		})
	}
}

// GetExportContent answers GET /v1/exports/{id}/content: the stored bytes,
// unchanged, with their SHA-256 in X-Content-SHA256.
func (h *HTTPHandler) GetExportContent(w http.ResponseWriter, r *http.Request) {
	if h.fccUC == nil {
		writeError(w, r, http.StatusNotFound, "NOT_FOUND", "no stored content", false)
		return
	}
	c, err := h.fccUC.GetContent(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "export content read failed", "error", err.Error())
		writeError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "content could not be read", true)
		return
	}
	if c == nil {
		writeError(w, r, http.StatusNotFound, "NOT_FOUND", "this export has no stored content", false)
		return
	}
	w.Header().Set("Content-Type", c.ContentType)
	w.Header().Set("X-Content-SHA256", c.ContentSHA256)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(c.Content)
}
