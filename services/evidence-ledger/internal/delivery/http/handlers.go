package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"zoikonex/evidence-ledger/internal/delivery/http/mapper"
	"zoikonex/evidence-ledger/internal/domain/evidence"
	"zoikonex/evidence-ledger/internal/usecase"
)

type HTTPHandler struct {
	logger        *slog.Logger
	appendUsecase *usecase.AppendUseCase
	verifyUsecase *usecase.VerifyUseCase
	repo          evidence.Repository
}

func NewHTTPHandler(
	logger *slog.Logger,
	appendUsecase *usecase.AppendUseCase,
	verifyUsecase *usecase.VerifyUseCase,
	repo evidence.Repository,
) *HTTPHandler {
	return &HTTPHandler{
		logger:        logger,
		appendUsecase: appendUsecase,
		verifyUsecase: verifyUsecase,
		repo:          repo,
	}
}

// POST /v1/evidence — append a new evidence record.
// Architecture rule: tenant_id comes from JWT (authMiddleware), never the request body.
func (h *HTTPHandler) Append(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantID(r.Context())
	brandID := getBrandID(r.Context())
	if tenantID == "" {
		writeErrorFull(w, r, http.StatusBadRequest, "MISSING_TENANT_ID", "tenant context is required", false)
		return
	}

	var req struct {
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
		writeErrorFull(w, r, http.StatusBadRequest, "INVALID_INPUT", "invalid request body: "+err.Error(), false)
		return
	}
	if req.DataResidencyRegion == "" {
		req.DataResidencyRegion = "us-east-1"
	}
	if req.OccurredAt.IsZero() {
		req.OccurredAt = time.Now().UTC()
	}

	out, err := h.appendUsecase.Execute(r.Context(), &usecase.AppendInput{
		TenantID:            tenantID,
		BrandID:             brandID,
		AggregateType:       req.AggregateType,
		AggregateID:         req.AggregateID,
		ProducerService:     req.ProducerService,
		EventID:             req.EventID,
		OccurredAt:          req.OccurredAt,
		JurisdictionCode:    req.JurisdictionCode,
		DataResidencyRegion: req.DataResidencyRegion,
		PolicyVersionID:     req.PolicyVersionID,
		CorrelationID:       getCorrelationID(r.Context()),
		CausationID:         getCausationID(r.Context()),
		Payload:             req.Payload,
	})
	if err != nil {
		h.handleDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, mapper.MapFromAppendOutput(out))
}

// GET /v1/evidence/{id} — retrieve a single evidence record.
func (h *HTTPHandler) GetByID(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantID(r.Context())
	evidenceID := r.PathValue("id")
	if evidenceID == "" {
		writeErrorFull(w, r, http.StatusBadRequest, "INVALID_INPUT", "evidence_id path parameter is required", false)
		return
	}
	rec, err := h.repo.GetByID(r.Context(), tenantID, evidenceID)
	if err != nil {
		h.handleDomainError(w, r, err)
		return
	}
	if rec == nil {
		writeErrorFull(w, r, http.StatusNotFound, "NOT_FOUND", "evidence record not found", false)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapToEvidenceResponse(rec))
}

// GET /v1/evidence?aggregate_type=X&aggregate_id=Y — list evidence for an aggregate.
func (h *HTTPHandler) GetByAggregate(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantID(r.Context())
	aggregateType := r.URL.Query().Get("aggregate_type")
	aggregateID := r.URL.Query().Get("aggregate_id")
	if aggregateType == "" || aggregateID == "" {
		writeErrorFull(w, r, http.StatusBadRequest, "INVALID_INPUT", "aggregate_type and aggregate_id query params are required", false)
		return
	}
	records, err := h.repo.GetByAggregate(r.Context(), tenantID, aggregateType, aggregateID)
	if err != nil {
		h.handleDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": mapper.MapToEvidenceList(records), "count": len(records)})
}

// GET /v1/evidence/{id}/verify — cryptographic verification of a single record.
func (h *HTTPHandler) VerifySingle(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantID(r.Context())
	evidenceID := r.PathValue("id")
	if evidenceID == "" {
		writeErrorFull(w, r, http.StatusBadRequest, "INVALID_INPUT", "evidence_id path parameter is required", false)
		return
	}
	out, err := h.verifyUsecase.VerifySingle(r.Context(), tenantID, evidenceID)
	if err != nil {
		h.handleDomainError(w, r, err)
		return
	}
	if out == nil {
		writeErrorFull(w, r, http.StatusNotFound, "NOT_FOUND", "evidence record not found", false)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapFromVerifyOutput(out))
}

// GET /v1/evidence/verify-range?from=1&to=100 — verify a contiguous chain range.
func (h *HTTPHandler) VerifyChainRange(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantID(r.Context())
	fromStr := r.URL.Query().Get("from")
	toStr := r.URL.Query().Get("to")
	fromSeq, err := strconv.ParseInt(fromStr, 10, 64)
	if err != nil || fromSeq < 1 {
		writeErrorFull(w, r, http.StatusBadRequest, "INVALID_INPUT", "valid 'from' query parameter required (integer >= 1)", false)
		return
	}
	toSeq, err := strconv.ParseInt(toStr, 10, 64)
	if err != nil || toSeq < fromSeq {
		writeErrorFull(w, r, http.StatusBadRequest, "INVALID_INPUT", "valid 'to' query parameter required (integer >= from)", false)
		return
	}
	out, err := h.verifyUsecase.VerifyChainRange(r.Context(), tenantID, fromSeq, toSeq)
	if err != nil {
		h.handleDomainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapFromVerifyOutput(out))
}

func (h *HTTPHandler) handleDomainError(w http.ResponseWriter, r *http.Request, err error) {
	h.logger.Error("domain error", slog.String("error", err.Error()))
	switch {
	case errors.Is(err, evidence.ErrMissingTenantID),
		errors.Is(err, evidence.ErrMissingAggregateType),
		errors.Is(err, evidence.ErrMissingAggregateID),
		errors.Is(err, evidence.ErrMissingProducerService),
		errors.Is(err, evidence.ErrMissingPayload),
		errors.Is(err, evidence.ErrMissingSigningKey):
		writeErrorFull(w, r, http.StatusBadRequest, "INVALID_INPUT", unwrapMessage(err), false)
	case errors.Is(err, evidence.ErrEventIDConflict):
		writeErrorFull(w, r, http.StatusConflict, "EVENT_ID_CONFLICT", unwrapMessage(err), false)
	case errors.Is(err, evidence.ErrChainBreak):
		writeErrorFull(w, r, http.StatusConflict, "CHAIN_BREAK", unwrapMessage(err), false)
	case errors.Is(err, evidence.ErrPayloadTampered):
		writeErrorFull(w, r, http.StatusConflict, "PAYLOAD_TAMPERED", unwrapMessage(err), false)
	case errors.Is(err, evidence.ErrSignatureInvalid):
		writeErrorFull(w, r, http.StatusUnprocessableEntity, "SIGNATURE_INVALID", unwrapMessage(err), false)
	default:
		writeErrorFull(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "internal error: "+err.Error(), true)
	}
}

// unwrapMessage returns the innermost error message for cleaner API responses.
func unwrapMessage(err error) string {
	var target interface{ Unwrap() error }
	for errors.As(err, &target) {
		if inner := target.Unwrap(); inner != nil {
			err = inner
		} else {
			break
		}
	}
	return err.Error()
}
