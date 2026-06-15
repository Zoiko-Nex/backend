package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/zoiko/zoikonex/services/evidence-ledger/internal/domain/evidence"
	"github.com/zoiko/zoikonex/services/evidence-ledger/internal/usecase"
)

type HTTPHandler struct {
	logger        *slog.Logger
	appendUsecase *usecase.AppendUseCase
	verifyUsecase *usecase.VerifyUseCase
}

func NewHTTPHandler(
	logger *slog.Logger,
	appendUsecase *usecase.AppendUseCase,
	verifyUsecase *usecase.VerifyUseCase,
) *HTTPHandler {
	return &HTTPHandler{
		logger:        logger,
		appendUsecase: appendUsecase,
		verifyUsecase: verifyUsecase,
	}
}

// POST /v1/evidence
func (h *HTTPHandler) Append(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TenantID            string      `json:"tenant_id"`
		BrandID             string      `json:"brand_id"`
		AggregateType       string      `json:"aggregate_type"`
		AggregateID         string      `json:"aggregate_id"`
		ProducerService     string      `json:"producer_service"`
		EventID             string      `json:"event_id"`
		OccurredAt          time.Time   `json:"occurred_at"`
		JurisdictionCode    string      `json:"jurisdiction_code"`
		DataResidencyRegion string      `json:"data_residency_region"`
		PolicyVersionID     string      `json:"policy_version_id"`
		Payload             interface{} `json:"payload"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error())
		return
	}

	in := &usecase.AppendInput{
		TenantID:            req.TenantID,
		BrandID:             req.BrandID,
		AggregateType:       req.AggregateType,
		AggregateID:         req.AggregateID,
		ProducerService:     req.ProducerService,
		EventID:             req.EventID,
		OccurredAt:          req.OccurredAt,
		JurisdictionCode:    req.JurisdictionCode,
		DataResidencyRegion: req.DataResidencyRegion,
		PolicyVersionID:     req.PolicyVersionID,
		Payload:             req.Payload,
	}

	out, err := h.appendUsecase.Execute(r.Context(), in)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, out)
}

// GET /v1/evidence/{id}/verify
func (h *HTTPHandler) VerifySingle(w http.ResponseWriter, r *http.Request) {
	tenantID := r.URL.Query().Get("tenant_id")
	if tenantID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "tenant_id query parameter is required")
		return
	}

	evidenceID := r.PathValue("id")
	if evidenceID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "evidence_id path parameter is required")
		return
	}

	out, err := h.verifyUsecase.VerifySingle(r.Context(), tenantID, evidenceID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, out)
}

// GET /v1/evidence/verify-range
func (h *HTTPHandler) VerifyChainRange(w http.ResponseWriter, r *http.Request) {
	fromStr := r.URL.Query().Get("from")
	toStr := r.URL.Query().Get("to")

	fromSeq, err := strconv.ParseInt(fromStr, 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "valid 'from' query parameter required")
		return
	}

	toSeq, err := strconv.ParseInt(toStr, 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "valid 'to' query parameter required")
		return
	}

	out, err := h.verifyUsecase.VerifyChainRange(r.Context(), fromSeq, toSeq)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, out)
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":      code,
		"message":   message,
		"retryable": false,
	})
}

func (h *HTTPHandler) handleDomainError(w http.ResponseWriter, err error) {
	h.logger.Error("domain error encountered", slog.String("error", err.Error()))

	switch err {
	case evidence.ErrMissingTenantID, evidence.ErrMissingAggregateType,
		evidence.ErrMissingAggregateID, evidence.ErrMissingProducerService,
		evidence.ErrMissingPayload, evidence.ErrMissingSigningKey:
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case evidence.ErrChainBreak:
		writeError(w, http.StatusConflict, "CHAIN_BREAK", err.Error())
	case evidence.ErrPayloadTampered:
		writeError(w, http.StatusConflict, "PAYLOAD_TAMPERED", err.Error())
	case evidence.ErrSignatureInvalid:
		writeError(w, http.StatusUnauthorized, "SIGNATURE_INVALID", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An internal error occurred: "+err.Error())
	}
}
