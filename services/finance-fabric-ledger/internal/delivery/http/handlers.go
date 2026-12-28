package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"zoikonex/finance-fabric-ledger/internal/delivery/http/mapper"
	"zoikonex/finance-fabric-ledger/internal/domain/journal"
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
		CreatedBy:           actorOf(r),
		Lines:               lines,
	})
	if err != nil {
		h.logger.Error("PostJournalEntry failed", slog.String("error", err.Error()))
		code := "INVALID_INPUT"
		if errors.Is(err, journal.ErrPeriodClosed) {
			code = "PERIOD_CLOSED"
		}
		respondError(w, r, http.StatusUnprocessableEntity, code, fmt.Sprintf("Journal posting failed: %s", err.Error()))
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

// ListForReconciliation godoc
// GET /v1/reconciliation/journal-entries?from=&to=&limit=
//
// The third leg of INT-REC-001, served to the integration domain.
//
// It exists as its own route rather than a filter on ListJournalEntries because
// the shapes differ in a way that matters: that route filters on ledger_period —
// a month — and pages newest-first, so a reconciler asking about a six-hour
// window would fetch a month and walk pages backwards. A reconciliation that has
// to paginate is one that will silently miss the page it never asked for.
//
// This is a read. It does not compute a reconciliation, and it must not: the
// ledger is the authority on what it posted, not on whether that agrees with
// another domain.
func (h *HTTPHandler) ListForReconciliation(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	from, err := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
	if err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT",
			"from is required and must be RFC3339")
		return
	}
	to, err := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
	if err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT",
			"to is required and must be RFC3339")
		return
	}

	limit := queryInt(r, "limit", 10000)
	entries, err := h.journalUC.ListForReconciliation(r.Context(), tenantID, from, to, limit)
	if err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		return
	}

	// truncated tells the caller the safety bound was hit. A reconciler handed a
	// short list that looked complete would report a completeness result over data
	// it did not have, which is worse than an error.
	truncated := len(entries) >= limit

	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		out = append(out, map[string]any{
			"journal_entry_id":      e.JournalEntryID,
			"entry_type":            e.EntryType,
			"source_aggregate_type": e.SourceAggregateType,
			"source_aggregate_id":   e.SourceAggregateID,
			// Debit equals credit by CHECK constraint, so one figure is the entry's
			// value. Both are sent anyway: a reconciler asserting they balance is a
			// cheap check on the wire, and the constraint could be relaxed one day.
			"total_debit_minor_units":  e.TotalDebitMinorUnits,
			"total_credit_minor_units": e.TotalCreditMinorUnits,
			"currency_code":            e.CurrencyCode,
			// The cross-domain join key. Not the aggregate id: the integration
			// domain never sees a payment id, but it does carry the correlation id
			// through the call that caused this entry.
			"correlation_id": e.CorrelationID,
			"causation_id":   e.CausationID,
			"posted_at":      e.PostedAt.UTC().Format(time.RFC3339),
			"evidence_id":    e.EvidenceID,
		})
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"journal_entries": out,
		"count":           len(out),
		"from":            from.UTC().Format(time.RFC3339),
		"to":              to.UTC().Format(time.RFC3339),
		"truncated":       truncated,
	})
}

type postReversalRequest struct {
	CausationID string `json:"causation_id"`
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

	createdBy := actorOf(r)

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
