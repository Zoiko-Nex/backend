package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"zoikonex/dunning-collections-disputes/internal/delivery/http/mapper"
	"zoikonex/dunning-collections-disputes/internal/domain/dunningcase"
	"zoikonex/dunning-collections-disputes/internal/domain/dispute"
	"zoikonex/dunning-collections-disputes/internal/domain/evidence"
	dcUC "zoikonex/dunning-collections-disputes/internal/usecase/dunningcase"
	dispUC "zoikonex/dunning-collections-disputes/internal/usecase/dispute"
	evUC "zoikonex/dunning-collections-disputes/internal/usecase/evidence"
)

type Handler struct {
	logger     *slog.Logger
	dunningUC  dcUC.Usecase
	disputeUC  dispUC.Usecase
	evidenceUC evUC.Usecase
}

func NewHandler(logger *slog.Logger, dUC dcUC.Usecase, disUC dispUC.Usecase, evU evUC.Usecase) *Handler {
	return &Handler{logger: logger, dunningUC: dUC, disputeUC: disUC, evidenceUC: evU}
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

// ─── Dunning Case Handlers ────────────────────────────────────────────────────

func (h *Handler) OpenDunningCase(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InvoiceID               string `json:"invoice_id"`
		CustomerID              string `json:"customer_id"`
		AccountID               string `json:"account_id"`
		JurisdictionCode        string `json:"jurisdiction_code"`
		OverdueAmountMinorUnits int64  `json:"overdue_amount_minor_units"`
		CurrencyCode            string `json:"currency_code"`
		CausationID             string `json:"causation_id"`
		CreatedBy               string `json:"created_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	dc, err := h.dunningUC.Open(r.Context(),
		GetTenantID(r.Context()), GetBrandID(r.Context()), req.JurisdictionCode,
		req.InvoiceID, req.CustomerID, req.AccountID,
		req.CurrencyCode, GetCorrelationID(r.Context()), req.CausationID, req.CreatedBy,
		req.OverdueAmountMinorUnits,
	)
	if err != nil {
		h.handleDunningError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusCreated, mapper.MapToDunningCaseResponse(dc))
}

func (h *Handler) GetDunningCase(w http.ResponseWriter, r *http.Request) {
	dc, err := h.dunningUC.Get(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if dc == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Dunning case not found.")
		return
	}
	h.respondJSON(w, http.StatusOK, mapper.MapToDunningCaseResponse(dc))
}

func (h *Handler) ListDunningCases(w http.ResponseWriter, r *http.Request) {
	cases, err := h.dunningUC.List(r.Context(),
		GetTenantID(r.Context()),
		r.URL.Query().Get("status"),
		r.URL.Query().Get("invoice_id"),
		queryInt(r, "limit", 20),
		queryInt(r, "offset", 0),
	)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"dunning_cases": mapper.MapToDunningCaseList(cases), "count": len(cases)})
}

func (h *Handler) dunningTransition(w http.ResponseWriter, r *http.Request, newStatus string, fn func(updatedBy string) error) {
	var req struct{ UpdatedBy string `json:"updated_by"` }
	_ = json.NewDecoder(r.Body).Decode(&req)
	if err := fn(req.UpdatedBy); err != nil {
		h.handleDunningError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]string{"status": newStatus})
}

func (h *Handler) StartGracePeriod(w http.ResponseWriter, r *http.Request) {
	h.dunningTransition(w, r, dunningcase.StatusGracePeriod, func(by string) error {
		return h.dunningUC.StartGracePeriod(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), by)
	})
}

func (h *Handler) IssueWarning(w http.ResponseWriter, r *http.Request) {
	h.dunningTransition(w, r, dunningcase.StatusWarning, func(by string) error {
		return h.dunningUC.IssueWarning(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), by)
	})
}

func (h *Handler) SendFinalNotice(w http.ResponseWriter, r *http.Request) {
	h.dunningTransition(w, r, dunningcase.StatusFinalNotice, func(by string) error {
		return h.dunningUC.SendFinalNotice(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), by)
	})
}

func (h *Handler) RestrictService(w http.ResponseWriter, r *http.Request) {
	h.dunningTransition(w, r, dunningcase.StatusRestricted, func(by string) error {
		return h.dunningUC.RestrictService(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), by)
	})
}

func (h *Handler) SuspendService(w http.ResponseWriter, r *http.Request) {
	h.dunningTransition(w, r, dunningcase.StatusSuspended, func(by string) error {
		return h.dunningUC.SuspendService(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), by)
	})
}

func (h *Handler) HandToCollections(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CollectionsRef string `json:"collections_ref"`
		UpdatedBy      string `json:"updated_by"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if err := h.dunningUC.HandToCollections(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), req.CollectionsRef, req.UpdatedBy); err != nil {
		h.handleDunningError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]string{"status": dunningcase.StatusCollections})
}

func (h *Handler) ResolveDunningCase(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reason    string `json:"reason"`
		UpdatedBy string `json:"updated_by"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if err := h.dunningUC.Resolve(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), req.Reason, req.UpdatedBy); err != nil {
		h.handleDunningError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]string{"status": dunningcase.StatusResolved})
}

func (h *Handler) WriteOffDunningCase(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WriteOffJournalID string `json:"write_off_journal_id"`
		UpdatedBy         string `json:"updated_by"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if err := h.dunningUC.WriteOff(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), req.WriteOffJournalID, req.UpdatedBy); err != nil {
		h.handleDunningError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]string{"status": dunningcase.StatusWrittenOff})
}

func (h *Handler) RetryPayment(w http.ResponseWriter, r *http.Request) {
	var req struct{ UpdatedBy string `json:"updated_by"` }
	_ = json.NewDecoder(r.Body).Decode(&req)
	if err := h.dunningUC.RetryPayment(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), req.UpdatedBy); err != nil {
		h.handleDunningError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]string{"action": "PaymentRetryAttempted"})
}

func (h *Handler) handleDunningError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, dunningcase.ErrCaseNotFound):
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, dunningcase.ErrInvalidTransition):
		respondError(w, r, http.StatusUnprocessableEntity, "INVALID_TRANSITION", err.Error())
	case errors.Is(err, dunningcase.ErrRetryLimitReached):
		respondError(w, r, http.StatusUnprocessableEntity, "RETRY_LIMIT_REACHED", err.Error())
	case errors.Is(err, dunningcase.ErrMissingTenantID),
		errors.Is(err, dunningcase.ErrMissingInvoiceID),
		errors.Is(err, dunningcase.ErrMissingCurrency),
		errors.Is(err, dunningcase.ErrNegativeAmount):
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), "dunning case error", slog.String("error", err.Error()))
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An internal error occurred.")
	}
}

// ─── Dispute Handlers ─────────────────────────────────────────────────────────

func (h *Handler) OpenDispute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InvoiceID                string `json:"invoice_id"`
		CustomerID               string `json:"customer_id"`
		DunningCaseID            string `json:"dunning_case_id"`
		DisputeReason            string `json:"dispute_reason"`
		Description              string `json:"description"`
		DisputedAmountMinorUnits int64  `json:"disputed_amount_minor_units"`
		CurrencyCode             string `json:"currency_code"`
		CausationID              string `json:"causation_id"`
		CreatedBy                string `json:"created_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	d, err := h.disputeUC.Open(r.Context(),
		GetTenantID(r.Context()), GetBrandID(r.Context()),
		req.InvoiceID, req.CustomerID, req.DunningCaseID,
		req.DisputeReason, req.Description, req.CurrencyCode,
		GetCorrelationID(r.Context()), req.CausationID, req.CreatedBy,
		req.DisputedAmountMinorUnits,
	)
	if err != nil {
		h.handleDisputeError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusCreated, mapper.MapToDisputeResponse(d))
}

func (h *Handler) GetDispute(w http.ResponseWriter, r *http.Request) {
	d, err := h.disputeUC.Get(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if d == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Dispute not found.")
		return
	}
	h.respondJSON(w, http.StatusOK, mapper.MapToDisputeResponse(d))
}

func (h *Handler) ListDisputes(w http.ResponseWriter, r *http.Request) {
	disputes, err := h.disputeUC.List(r.Context(),
		GetTenantID(r.Context()),
		r.URL.Query().Get("status"),
		r.URL.Query().Get("invoice_id"),
		queryInt(r, "limit", 20),
		queryInt(r, "offset", 0),
	)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"disputes": mapper.MapToDisputeList(disputes), "count": len(disputes)})
}

func (h *Handler) disputeTransition(w http.ResponseWriter, r *http.Request, newStatus string, fn func() error) {
	if err := fn(); err != nil {
		h.handleDisputeError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]string{"status": newStatus})
}

func (h *Handler) InvestigateDispute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AssignedTo string `json:"assigned_to"`
		UpdatedBy  string `json:"updated_by"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	h.disputeTransition(w, r, dispute.StatusInvestigating, func() error {
		return h.disputeUC.Investigate(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), req.AssignedTo, req.UpdatedBy)
	})
}

func (h *Handler) ResolveDisputeInFavour(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Notes      string `json:"resolution_notes"`
		EvidenceID string `json:"evidence_id"`
		UpdatedBy  string `json:"updated_by"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	h.disputeTransition(w, r, dispute.StatusResolvedInFavour, func() error {
		return h.disputeUC.ResolveInFavour(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), req.Notes, req.EvidenceID, req.UpdatedBy)
	})
}

func (h *Handler) ResolveDisputeAgainst(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Notes     string `json:"resolution_notes"`
		UpdatedBy string `json:"updated_by"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	h.disputeTransition(w, r, dispute.StatusResolvedAgainst, func() error {
		return h.disputeUC.ResolveAgainst(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), req.Notes, req.UpdatedBy)
	})
}

func (h *Handler) PartiallyAdjustDispute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AdjustedAmountMinorUnits int64  `json:"adjusted_amount_minor_units"`
		Notes                    string `json:"resolution_notes"`
		UpdatedBy                string `json:"updated_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	h.disputeTransition(w, r, dispute.StatusPartiallyAdjusted, func() error {
		return h.disputeUC.PartiallyAdjust(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), req.AdjustedAmountMinorUnits, req.Notes, req.UpdatedBy)
	})
}

func (h *Handler) WriteOffDispute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Notes     string `json:"resolution_notes"`
		UpdatedBy string `json:"updated_by"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	h.disputeTransition(w, r, dispute.StatusWrittenOff, func() error {
		return h.disputeUC.WriteOff(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), req.Notes, req.UpdatedBy)
	})
}

func (h *Handler) CloseDispute(w http.ResponseWriter, r *http.Request) {
	var req struct{ UpdatedBy string `json:"updated_by"` }
	_ = json.NewDecoder(r.Body).Decode(&req)
	h.disputeTransition(w, r, dispute.StatusClosed, func() error {
		return h.disputeUC.Close(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), req.UpdatedBy)
	})
}

func (h *Handler) handleDisputeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, dispute.ErrDisputeNotFound):
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, dispute.ErrInvalidTransition):
		respondError(w, r, http.StatusUnprocessableEntity, "INVALID_TRANSITION", err.Error())
	case errors.Is(err, dispute.ErrMissingTenantID),
		errors.Is(err, dispute.ErrMissingInvoiceID),
		errors.Is(err, dispute.ErrInvalidReason),
		errors.Is(err, dispute.ErrNegativeAmount):
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	default:
		h.logger.ErrorContext(r.Context(), "dispute error", slog.String("error", err.Error()))
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An internal error occurred.")
	}
}

// ─── Evidence Handlers ────────────────────────────────────────────────────────

func (h *Handler) AddEvidence(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EvidenceType string `json:"evidence_type"`
		Description  string `json:"description"`
		FileRef      string `json:"file_ref"`
		AddedBy      string `json:"added_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	item, err := h.evidenceUC.Add(r.Context(),
		r.PathValue("id"), GetTenantID(r.Context()),
		req.EvidenceType, req.Description, req.FileRef, req.AddedBy,
	)
	if err != nil {
		if errors.Is(err, evidence.ErrInvalidType) {
			respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
			return
		}
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An internal error occurred.")
		return
	}
	h.respondJSON(w, http.StatusCreated, item)
}

func (h *Handler) ListEvidence(w http.ResponseWriter, r *http.Request) {
	items, err := h.evidenceUC.List(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"evidence_items": items, "count": len(items)})
}
