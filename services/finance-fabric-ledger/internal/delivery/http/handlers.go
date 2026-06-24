package http

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"zoikonex/finance-fabric-ledger/internal/delivery/http/mapper"
	journalUC "zoikonex/finance-fabric-ledger/internal/usecase/journal"
)

type HTTPHandler struct {
	logger    *slog.Logger
	journalUC journalUC.JournalUsecase
}

func NewHTTPHandler(logger *slog.Logger, journalUC journalUC.JournalUsecase) *HTTPHandler {
	return &HTTPHandler{logger: logger, journalUC: journalUC}
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

func (h *HTTPHandler) respondJSON(w http.ResponseWriter, status int, data any) {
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

// ─── Journal Entry Handlers ───────────────────────────────────────────────────

type postLineRequest struct {
	AccountCode      string `json:"account_code"`
	AccountName      string `json:"account_name"`
	DebitCredit      string `json:"debit_credit"`
	AmountMinorUnits int64  `json:"amount_minor_units"`
	CurrencyCode     string `json:"currency_code"`
	TaxCategory      string `json:"tax_category"`
	Description      string `json:"description"`
}

type postJournalRequest struct {
	EntryType           string            `json:"entry_type"`
	SourceAggregateType string            `json:"source_aggregate_type"`
	SourceAggregateID   string            `json:"source_aggregate_id"`
	CurrencyCode        string            `json:"currency_code"`
	Description         string            `json:"description"`
	DataResidencyRegion string            `json:"data_residency_region"`
	JurisdictionCode    string            `json:"jurisdiction_code"`
	PolicyVersionID     string            `json:"policy_version_id"`
	LedgerPeriod        string            `json:"ledger_period"`
	CausationID         string            `json:"causation_id"`
	Lines               []postLineRequest `json:"lines"`
}

func (h *HTTPHandler) PostJournalEntry(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	brandID := GetBrandID(r.Context())
	correlationID := GetCorrelationID(r.Context())

	var req postJournalRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	if req.EntryType == "" || req.SourceAggregateType == "" || req.SourceAggregateID == "" || req.CurrencyCode == "" {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT",
			"entry_type, source_aggregate_type, source_aggregate_id, and currency_code are required.")
		return
	}
	if len(req.Lines) < 2 {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "At least two ledger lines are required.")
		return
	}

	lines := make([]journalUC.PostLineCmd, len(req.Lines))
	for i, l := range req.Lines {
		lines[i] = journalUC.PostLineCmd{
			AccountCode:      l.AccountCode,
			AccountName:      l.AccountName,
			DebitCredit:      l.DebitCredit,
			AmountMinorUnits: l.AmountMinorUnits,
			CurrencyCode:     l.CurrencyCode,
			TaxCategory:      l.TaxCategory,
			Description:      l.Description,
		}
	}

	region := req.DataResidencyRegion
	if region == "" {
		region = "us-east-1"
	}

	created, err := h.journalUC.PostJournalEntry(r.Context(), journalUC.PostJournalCmd{
		TenantID:            tenantID,
		BrandID:             brandID,
		DataResidencyRegion: region,
		JurisdictionCode:    req.JurisdictionCode,
		EntryType:           req.EntryType,
		SourceAggregateType: req.SourceAggregateType,
		SourceAggregateID:   req.SourceAggregateID,
		CurrencyCode:        req.CurrencyCode,
		Description:         req.Description,
		PolicyVersionID:     req.PolicyVersionID,
		LedgerPeriod:        req.LedgerPeriod,
		CorrelationID:       correlationID,
		CausationID:         req.CausationID,
		CreatedBy:           "API",
		Lines:               lines,
	})
	if err != nil {
		h.logger.Error("PostJournalEntry failed", slog.String("error", err.Error()))
		respondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", fmt.Sprintf("Journal posting failed: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, mapper.MapToJournalEntryResponse(created))
}

func (h *HTTPHandler) GetJournalEntry(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	entryID := r.PathValue("id")

	entry, err := h.journalUC.GetJournalEntry(r.Context(), tenantID, entryID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if entry == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Journal entry not found.")
		return
	}

	h.respondJSON(w, http.StatusOK, mapper.MapToJournalEntryResponse(entry))
}

func (h *HTTPHandler) ListJournalEntries(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	ledgerPeriod := r.URL.Query().Get("ledger_period")
	limit := queryInt(r, "limit", 20)
	offset := queryInt(r, "offset", 0)

	entries, err := h.journalUC.ListJournalEntries(r.Context(), tenantID, ledgerPeriod, limit, offset)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"journal_entries": mapper.MapToJournalList(entries), "count": len(entries)})
}

type postReversalRequest struct {
	CausationID string `json:"causation_id"`
	CreatedBy   string `json:"created_by"`
}

func (h *HTTPHandler) PostReversal(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	correlationID := GetCorrelationID(r.Context())
	entryID := r.PathValue("id")

	var req postReversalRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}

	createdBy := req.CreatedBy
	if createdBy == "" {
		createdBy = "API"
	}

	rev, err := h.journalUC.PostReversal(r.Context(), tenantID, entryID, correlationID, req.CausationID, createdBy)
	if err != nil {
		h.logger.Error("PostReversal failed", slog.String("error", err.Error()))
		respondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", fmt.Sprintf("Reversal failed: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, mapper.MapToJournalEntryResponse(rev))
}

// ─── Ledger Lines Handler ─────────────────────────────────────────────────────

func (h *HTTPHandler) GetLedgerLines(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	accountCode := r.URL.Query().Get("account_code")
	ledgerPeriod := r.URL.Query().Get("ledger_period")
	limit := queryInt(r, "limit", 50)
	offset := queryInt(r, "offset", 0)

	if accountCode == "" {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "account_code query parameter is required.")
		return
	}

	lines, err := h.journalUC.GetLedgerLines(r.Context(), tenantID, accountCode, ledgerPeriod, limit, offset)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, mapper.MapToLedgerSummary(accountCode, ledgerPeriod, lines))
}
