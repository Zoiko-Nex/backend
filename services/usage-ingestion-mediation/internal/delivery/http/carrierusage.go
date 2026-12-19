package http

import (
	"encoding/json"
	"errors"
	"net/http"

	dom "zoikonex/usage-ingestion-mediation/internal/domain/carrierusage"
	"zoikonex/usage-ingestion-mediation/internal/repository/integration"
)

// RefreshCarrierUsage answers POST /v1/usage/carrier-usage/refresh
// {msisdn, iccid}: reads the line's usage from the carrier and records it.
func (h *Handler) RefreshCarrierUsage(w http.ResponseWriter, r *http.Request) {
	if h.carrierUC == nil {
		writeErrorCtx(w, r, http.StatusServiceUnavailable, "NOT_CONFIGURED", "set INTEGRATION_URL to read carrier usage", false)
		return
	}
	var req struct {
		MSISDN string `json:"msisdn"`
		ICCID  string `json:"iccid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErrorCtx(w, r, http.StatusBadRequest, "INVALID_INPUT", "body must be JSON with msisdn and iccid", false)
		return
	}
	s, err := h.carrierUC.Refresh(r.Context(), GetTenantID(r.Context()), GetBrandID(r.Context()), req.MSISDN, req.ICCID, actorOf(r))
	if err != nil {
		h.carrierUsageError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, s)
}

// GetCarrierUsage answers GET /v1/usage/carrier-usage?msisdn=: the line's
// latest recorded usage.
func (h *Handler) GetCarrierUsage(w http.ResponseWriter, r *http.Request) {
	if h.carrierUC == nil {
		writeErrorCtx(w, r, http.StatusServiceUnavailable, "NOT_CONFIGURED", "set INTEGRATION_URL to read carrier usage", false)
		return
	}
	s, err := h.carrierUC.Latest(r.Context(), GetTenantID(r.Context()), r.URL.Query().Get("msisdn"))
	if err != nil {
		h.carrierUsageError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s)
}

func (h *Handler) carrierUsageError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, dom.ErrInvalidMSISDN), errors.Is(err, dom.ErrInvalidICCID):
		writeErrorCtx(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error(), false)
	case errors.Is(err, dom.ErrNotFound):
		writeErrorCtx(w, r, http.StatusNotFound, "NOT_FOUND", err.Error(), false)
	case errors.Is(err, integration.ErrGateway):
		h.logger.ErrorContext(r.Context(), "carrier usage read failed", "error", err.Error())
		writeErrorCtx(w, r, http.StatusBadGateway, "CARRIER_UNAVAILABLE", err.Error(), true)
	default:
		h.logger.ErrorContext(r.Context(), "carrier usage failed", "error", err.Error())
		writeErrorCtx(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "carrier usage could not be recorded", true)
	}
}
