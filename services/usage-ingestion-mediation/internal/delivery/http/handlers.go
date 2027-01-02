package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	carrierusageUC "zoikonex/usage-ingestion-mediation/internal/usecase/carrierusage"
	lineusageUC "zoikonex/usage-ingestion-mediation/internal/usecase/lineusage"

	"github.com/google/uuid"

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
	// carrierUC is nil until INTEGRATION_URL is set.
	carrierUC carrierusageUC.Usecase
	version   string
	LineUsage *lineusageUC.Usecase
}

func NewHandler(logger *slog.Logger, iUC ingestionUC.Usecase, rUC ratingUC.Usecase, sUC suspenseUC.Usecase, cUC carrierusageUC.Usecase) *Handler {
	return &Handler{
		logger:      logger,
		ingestionUC: iUC,
		ratingUC:    rUC,
		suspenseUC:  sUC,
		carrierUC:   cUC,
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
		CreatedBy:     actorOf(r),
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

// RateRecord rates a normalised CDR: POST /v1/usage/normalised/{id}/rate.
//
// The rating inputs (rate, currency, tax, allowance, partner cost) are supplied
// by the caller rather than derived here — this domain owns mediation, not
// pricing. Product Catalogue owns the price and Tax & Jurisdiction owns the
// rate; the orchestrator asks them and passes the answers in.
func (h *Handler) RateRecord(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	normalisedID := r.PathValue("id")

	var req ratingUC.RateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse rating request.")
		return
	}
	if req.CurrencyCode == "" {
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "currency_code is required (ISO 4217).")
		return
	}
	// rated_by is the authenticated caller, never a body value or a placeholder.
	req.RatedBy = actorOf(r)

	rated, err := h.ratingUC.Rate(r.Context(), tenantID, normalisedID, req)
	if err != nil {
		h.respondRatingError(w, r, err)
		return
	}

	h.respondJSON(w, http.StatusCreated, mapper.ToRatedUsageResponse(rated))
}

// ListRated returns rated CDRs: GET /v1/usage/rated.
//
// Filters: usage_type, is_billable. is_billable is tri-state — absent means
// "either", which is why it is a *bool rather than defaulting to false. Reading
// an absent filter as false would silently hide every billable record, the
// exact failure this endpoint exists to surface.
func (h *Handler) ListRated(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	usageType := r.URL.Query().Get("usage_type")
	limit := h.queryInt(r, "limit", 20)
	offset := h.queryInt(r, "offset", 0)

	var isBillable *bool
	if raw := r.URL.Query().Get("is_billable"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "is_billable must be true or false.")
			return
		}
		isBillable = &v
	}

	records, err := h.ratingUC.ListRated(r.Context(), tenantID, usageType, isBillable, limit, offset)
	if err != nil {
		h.respondError(w, r, http.StatusInternalServerError, "RETRIEVAL_FAILED", "Failed to fetch rated usage.")
		return
	}

	h.respondJSON(w, http.StatusOK, mapper.ToRatedUsageListResponse(
		records, offset, limit, len(records), GetCorrelationID(r.Context()), h.version,
	))
}

// GetRated returns one rated CDR: GET /v1/usage/rated/{id}.
func (h *Handler) GetRated(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	rated, err := h.ratingUC.GetRated(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.respondRatingError(w, r, err)
		return
	}
	if rated == nil {
		h.respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Rated record not found.")
		return
	}

	h.respondJSON(w, http.StatusOK, mapper.ToRatedUsageResponse(rated))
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

// GetSuspense returns one suspense entry: GET /v1/usage/suspense/{id}.
func (h *Handler) GetSuspense(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	entry, err := h.suspenseUC.Get(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.respondError(w, r, http.StatusInternalServerError, "SUSPENSE_FETCH_FAILED", err.Error())
		return
	}
	if entry == nil {
		h.respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Suspense entry not found.")
		return
	}

	h.respondJSON(w, http.StatusOK, mapper.ToSuspenseItemResponse(entry))
}

// ReviewSuspense assigns a suspense entry to an operator:
// POST /v1/usage/suspense/{id}/review.
func (h *Handler) ReviewSuspense(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req struct {
		AssignedTo string `json:"assigned_to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse review request.")
		return
	}
	if req.AssignedTo == "" {
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "assigned_to is required.")
		return
	}

	if err := h.suspenseUC.AssignForReview(r.Context(), tenantID, r.PathValue("id"), req.AssignedTo); err != nil {
		h.respondSuspenseError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]string{"status": "UNDER_REVIEW", "assigned_to": req.AssignedTo})
}

// WriteOffSuspense closes a suspense entry as unrecoverable:
// POST /v1/usage/suspense/{id}/write-off.
//
// Raw usage is immutable (CLAUDE.md domain 6) — a write-off records that the
// record will not be recycled, it does not delete anything.
func (h *Handler) WriteOffSuspense(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req struct {
		Notes string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse write-off request.")
		return
	}
	if req.Notes == "" {
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "notes is required — a write-off must record why.")
		return
	}

	if err := h.suspenseUC.WriteOff(r.Context(), tenantID, r.PathValue("id"), req.Notes); err != nil {
		h.respondSuspenseError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]string{"status": "WRITTEN_OFF"})
}

// RecycleSuspense re-runs mediation for a suspended record after the operator
// has corrected what made it fail: POST /v1/usage/suspense/{id}/recycle.
//
// The raw record is not changed. Corrected identifiers go on the new
// normalised record and into the suspense resolution notes. If the record
// would still fail mediation the entry stays open and a 422 says why.
func (h *Handler) RecycleSuspense(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req ingestionUC.RecycleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse recycle request.")
		return
	}
	if strings.TrimSpace(req.CorrectedBy) == "" {
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "corrected_by is required.")
		return
	}
	for field, v := range map[string]string{"subscriber_id": req.SubscriberID, "account_id": req.AccountID, "customer_id": req.CustomerID} {
		if v != "" {
			if _, err := uuid.Parse(v); err != nil {
				h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", field+" must be a UUID.")
				return
			}
		}
	}

	result, err := h.ingestionUC.Recycle(r.Context(), tenantID, r.PathValue("id"), req)
	if err != nil {
		switch {
		case errors.Is(err, ingestionUC.ErrRecycleNotesRequired):
			h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		case errors.Is(err, ingestionUC.ErrRecycleStillInvalid):
			h.respondError(w, r, http.StatusUnprocessableEntity, "STILL_INVALID", err.Error())
		case errors.Is(err, ingestionUC.ErrRecycleInputsMissing):
			h.respondError(w, r, http.StatusConflict, "RECYCLE_INPUTS_MISSING", err.Error())
		default:
			h.respondSuspenseError(w, r, err)
		}
		return
	}
	h.respondJSON(w, http.StatusOK, result)
}

// respondRatingError maps rating failures to the right status. A missing
// normalised record and an already-rated record are both caller errors, not
// 500s — re-rating in particular is a legitimate thing to attempt and must come
// back as a 409 the operator can act on.
func (h *Handler) respondRatingError(w http.ResponseWriter, r *http.Request, err error) {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "not found"):
		h.respondError(w, r, http.StatusNotFound, "NOT_FOUND", msg)
	case strings.Contains(msg, "already rated"), strings.Contains(msg, "already"):
		h.respondError(w, r, http.StatusConflict, "STATE_CONFLICT", msg)
	case strings.Contains(msg, "required"), strings.Contains(msg, "invalid"):
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", msg)
	default:
		h.respondError(w, r, http.StatusInternalServerError, "RATING_FAILED", msg)
	}
}

// respondSuspenseError maps suspense lifecycle failures. An illegal transition
// is a 409, not a 500 — the entry is fine, the requested move is not.
func (h *Handler) respondSuspenseError(w http.ResponseWriter, r *http.Request, err error) {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "not found"):
		h.respondError(w, r, http.StatusNotFound, "NOT_FOUND", msg)
	case strings.Contains(msg, "transition"), strings.Contains(msg, "status"):
		h.respondError(w, r, http.StatusConflict, "STATE_CONFLICT", msg)
	default:
		h.respondError(w, r, http.StatusInternalServerError, "SUSPENSE_UPDATE_FAILED", msg)
	}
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
