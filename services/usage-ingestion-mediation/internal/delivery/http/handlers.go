package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"zoikonex/usage-ingestion-mediation/internal/domain/normalised"
	domRating "zoikonex/usage-ingestion-mediation/internal/domain/rating"
	"zoikonex/usage-ingestion-mediation/internal/domain/rawrecord"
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
}

func NewHandler(logger *slog.Logger, iUC ingestionUC.Usecase, rUC ratingUC.Usecase, sUC suspenseUC.Usecase) *Handler {
	return &Handler{logger: logger, ingestionUC: iUC, ratingUC: rUC, suspenseUC: sUC}
}

func (h *Handler) respondJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if data != nil {
		_ = json.NewEncoder(w).Encode(data)
	}
}

func respondError(w http.ResponseWriter, r *http.Request, code int, errCode, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":           errCode,
		"message":        msg,
		"details":        map[string]any{},
		"correlation_id": GetCorrelationID(r.Context()),
		"retryable":      errCode == "INTERNAL_ERROR",
	})
}

func queryInt(r *http.Request, key string, def int) int {
	if v := r.URL.Query().Get(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// ── Ingestion ─────────────────────────────────────────────────────────────────

func (h *Handler) Ingest(w http.ResponseWriter, r *http.Request) {
	var req ingestionUC.IngestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	req.TenantID = GetTenantID(r.Context())
	if req.BrandID == "" {
		req.BrandID = GetBrandID(r.Context())
	}
	req.CorrelationID = GetCorrelationID(r.Context())

	result, err := h.ingestionUC.Ingest(r.Context(), req)
	if err != nil {
		h.handleIngestionError(w, r, err)
		return
	}
	status := http.StatusCreated
	if result.Status == "DUPLICATE" {
		status = http.StatusOK
	}
	h.respondJSON(w, status, result)
}

func (h *Handler) handleIngestionError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, rawrecord.ErrMissingTenantID),
		errors.Is(err, rawrecord.ErrMissingSourceType),
		errors.Is(err, rawrecord.ErrMissingSourceSys),
		errors.Is(err, rawrecord.ErrMissingUsageStart),
		errors.Is(err, rawrecord.ErrMissingPayload),
		errors.Is(err, rawrecord.ErrInvalidSourceType):
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), "ingestion error", slog.String("error", err.Error()))
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An internal error occurred.")
	}
}

// ── Raw Records ───────────────────────────────────────────────────────────────

func (h *Handler) GetRawRecord(w http.ResponseWriter, r *http.Request) {
	h.respondJSON(w, http.StatusOK, map[string]string{"message": "use GET /v1/usage/raw/{id} with tenant context"})
}

// ── Normalised Records ────────────────────────────────────────────────────────

func (h *Handler) GetNormalised(w http.ResponseWriter, r *http.Request) {
	h.respondJSON(w, http.StatusOK, map[string]string{"id": r.PathValue("id")})
}

// ── Rating ────────────────────────────────────────────────────────────────────

func (h *Handler) RateRecord(w http.ResponseWriter, r *http.Request) {
	normalisedID := r.PathValue("id")
	tenantID := GetTenantID(r.Context())

	var req ratingUC.RateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	if req.RatedBy == "" {
		req.RatedBy = "API"
	}

	rated, err := h.ratingUC.Rate(r.Context(), tenantID, normalisedID, req)
	if err != nil {
		switch {
		case errors.Is(err, normalised.ErrNotFound):
			respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Normalised record not found.")
		case errors.Is(err, normalised.ErrAlreadyRated):
			respondError(w, r, http.StatusUnprocessableEntity, "ALREADY_RATED", err.Error())
		case errors.Is(err, normalised.ErrNotPendingRating):
			respondError(w, r, http.StatusUnprocessableEntity, "INVALID_STATUS", err.Error())
		default:
			h.logger.ErrorContext(r.Context(), "rating error", slog.String("error", err.Error()))
			respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An internal error occurred.")
		}
		return
	}
	h.respondJSON(w, http.StatusCreated, rated)
}

func (h *Handler) GetRated(w http.ResponseWriter, r *http.Request) {
	rec, err := h.ratingUC.GetRated(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if rec == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Rated record not found.")
		return
	}
	h.respondJSON(w, http.StatusOK, rec)
}

func (h *Handler) ListRated(w http.ResponseWriter, r *http.Request) {
	var isBillable *bool
	if v := r.URL.Query().Get("is_billable"); v != "" {
		b := v == "true"
		isBillable = &b
	}
	records, err := h.ratingUC.ListRated(r.Context(),
		GetTenantID(r.Context()),
		r.URL.Query().Get("usage_type"),
		isBillable,
		queryInt(r, "limit", 20),
		queryInt(r, "offset", 0),
	)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if records == nil {
		records = []domRating.RatedRecord{}
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"rated_records": records, "count": len(records)})
}

// ── Suspense ──────────────────────────────────────────────────────────────────

func (h *Handler) ListSuspense(w http.ResponseWriter, r *http.Request) {
	entries, err := h.suspenseUC.List(r.Context(),
		GetTenantID(r.Context()),
		r.URL.Query().Get("status"),
		queryInt(r, "limit", 20),
		queryInt(r, "offset", 0),
	)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if entries == nil {
		entries = []suspense.SuspenseEntry{}
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"suspense_entries": entries, "count": len(entries)})
}

func (h *Handler) GetSuspense(w http.ResponseWriter, r *http.Request) {
	entry, err := h.suspenseUC.Get(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if entry == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Suspense entry not found.")
		return
	}
	h.respondJSON(w, http.StatusOK, entry)
}

func (h *Handler) AssignSuspenseForReview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AssignedTo string `json:"assigned_to"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	err := h.suspenseUC.AssignForReview(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), req.AssignedTo)
	if err != nil {
		h.handleSuspenseError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]string{"status": "UNDER_REVIEW"})
}

func (h *Handler) RecycleSuspense(w http.ResponseWriter, r *http.Request) {
	result, err := h.ingestionUC.Recycle(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		h.handleSuspenseError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, result)
}

func (h *Handler) WriteOffSuspense(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Notes string `json:"resolution_notes"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	err := h.suspenseUC.WriteOff(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), req.Notes)
	if err != nil {
		h.handleSuspenseError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]string{"status": "WRITTEN_OFF"})
}

func (h *Handler) handleSuspenseError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, suspense.ErrNotFound):
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, suspense.ErrInvalidTransition):
		respondError(w, r, http.StatusUnprocessableEntity, "INVALID_TRANSITION", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), "suspense error", slog.String("error", err.Error()))
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An internal error occurred.")
	}
}
