package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"

	"zoikonex/usage-ingestion-mediation/internal/delivery/http/dto"
	"zoikonex/usage-ingestion-mediation/internal/delivery/http/mapper"
	"zoikonex/usage-ingestion-mediation/internal/domain/suspense"
	ingestionUC "zoikonex/usage-ingestion-mediation/internal/usecase/ingestion"
	ratingUC "zoikonex/usage-ingestion-mediation/internal/usecase/rating"
	suspenseUC "zoikonex/usage-ingestion-mediation/internal/usecase/suspense"
)

type Handler struct {
	logger      *slog.Logger
	ingestionUC ingestionUC.Usecase
	ratingUC    ratingUC.Usecase
	suspenseUC  suspenseUC.Usecase
	version     string
}

func NewHandler(logger *slog.Logger, iUC ingestionUC.Usecase, rUC ratingUC.Usecase, sUC suspenseUC.Usecase) *Handler {
	return &Handler{
		logger:      logger,
		ingestionUC: iUC,
		ratingUC:    rUC,
		suspenseUC:  sUC,
		version:     "v1.2.0-lean",
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// Ingestion
// ─────────────────────────────────────────────────────────────────────────────

func (h *Handler) Ingest(w http.ResponseWriter, r *http.Request) {
	var req dto.IngestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse ingest batch.")
		return
	}

	ucReq := ingestionUC.IngestRequest{
		CorrelationID: GetCorrelationID(r.Context()),
		SourceSystem:  req.NetworkElement,
	}

	if len(req.Events) > 0 {
		e := req.Events[0]
		ucReq.SubscriberID = e.SubscriberID
		ucReq.UsageType = e.UsageType
		ucReq.Quantity = e.Quantity
		ucReq.QuantityUnit = e.Unit
		ucReq.UsageStartAt = e.StartAt
		ucReq.UsageEndAt = e.EndAt
	}

	result, err := h.ingestionUC.Ingest(r.Context(), ucReq)
	if err != nil {
		h.respondError(w, r, http.StatusInternalServerError, "INGESTION_FAILED", err.Error())
		return
	}

	h.respondJSON(w, http.StatusAccepted, dto.IngestResponse{
		AcceptedCount: 1,
		PipelineJobID: result.RawRecordID,
		CorrelationID: GetCorrelationID(r.Context()),
	})
}

// ─────────────────────────────────────────────────────────────────────────────
// Normalised Usage history retrieval
// ─────────────────────────────────────────────────────────────────────────────

func (h *Handler) ListNormalised(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	status := r.URL.Query().Get("status")
	usageType := r.URL.Query().Get("usage_type")
	limit := h.queryInt(r, "limit", 20)
	offset := h.queryInt(r, "offset", 0)

	records, total, err := h.ingestionUC.ListNormalised(r.Context(), tenantID, status, usageType, limit, offset)
	if err != nil {
		h.respondError(w, r, http.StatusInternalServerError, "RETRIEVAL_FAILED", "Failed to fetch usage history.")
		return
	}

	response := mapper.ToNormalisedUsageListResponse(
		records, offset, limit, total, GetCorrelationID(r.Context()), h.version,
	)

	h.respondJSON(w, http.StatusOK, response)
}

func (h *Handler) RateRecord(w http.ResponseWriter, r *http.Request) {
	h.respondJSON(w, http.StatusOK, map[string]string{"status": "PENDING_MAPPING"})
}

func (h *Handler) ListRated(w http.ResponseWriter, r *http.Request) {
	h.respondJSON(w, http.StatusOK, map[string]string{"status": "PENDING_MAPPING"})
}

func (h *Handler) GetRated(w http.ResponseWriter, r *http.Request) {
	h.respondJSON(w, http.StatusOK, map[string]string{"status": "PENDING_MAPPING"})
}

// ─────────────────────────────────────────────────────────────────────────────
// Suspense Queue
// ─────────────────────────────────────────────────────────────────────────────

func (h *Handler) ListSuspense(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	limit := h.queryInt(r, "limit", 20)
	offset := h.queryInt(r, "offset", 0)

	entries, err := h.suspenseUC.List(r.Context(), tenantID, "", limit, offset)
	if err != nil {
		h.respondError(w, r, http.StatusInternalServerError, "SUSPENSE_FETCH_FAILED", err.Error())
		return
	}

	// Conversion to []*suspense.SuspenseEntry for the mapper
	ptrs := make([]*suspense.SuspenseEntry, 0, len(entries))
	for i := range entries {
		ptrs = append(ptrs, &entries[i])
	}

	response := mapper.ToSuspenseListResponse(
		ptrs, offset, limit, totalRecords(entries), GetCorrelationID(r.Context()), h.version,
	)

	h.respondJSON(w, http.StatusOK, response)
}

func (h *Handler) GetSuspense(w http.ResponseWriter, r *http.Request) {
	h.respondJSON(w, http.StatusOK, map[string]string{"status": "PENDING_MAPPING"})
}

// ─────────────────────────────────────────────────────────────────────────────
// Helpers
// ─────────────────────────────────────────────────────────────────────────────

func (h *Handler) respondJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func (h *Handler) respondError(w http.ResponseWriter, r *http.Request, code int, errCode, msg string) {
	h.respondJSON(w, code, dto.ErrorResponse{
		Code:     errCode,
		Message:  msg,
		TraceRef: GetCorrelationID(r.Context()),
	})
}

func (h *Handler) queryInt(r *http.Request, key string, def int) int {
	if v := r.URL.Query().Get(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func totalRecords[T any](s []T) int {
	return len(s)
}
