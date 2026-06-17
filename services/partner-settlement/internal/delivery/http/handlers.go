package http

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	costlineUC "zoikonex/partner-settlement/internal/usecase/costline"
	disputeUC "zoikonex/partner-settlement/internal/usecase/dispute"
	settlementrunUC "zoikonex/partner-settlement/internal/usecase/settlementrun"
)

// IdempotencyStore defines the interface for idempotency key lookups.
type IdempotencyStore interface {
	Exists(ctx context.Context, key string) (bool, error)
	Set(ctx context.Context, key string, ttl time.Duration) error
}

type HTTPHandler struct {
<<<<<<< HEAD
	logger          *slog.Logger
	costlineUC      costlineUC.CostLineUsecase
	runUC           settlementrunUC.SettlementRunUsecase
	disputeUC       disputeUC.DisputeUsecase
	idempotency     IdempotencyStore
	evidenceURL     string
	jurisdictionURL string
=======
	logger     *slog.Logger
	costlineUC costlineUC.CostLineUsecase
	runUC      settlementrunUC.SettlementRunUsecase
	disputeUC  disputeUC.DisputeUsecase
>>>>>>> 131db72af56a5ad2cbbd9f08b3b0ca3dced0a37a
}

func NewHTTPHandler(
	logger *slog.Logger,
	costlineUC costlineUC.CostLineUsecase,
	runUC settlementrunUC.SettlementRunUsecase,
	disputeUC disputeUC.DisputeUsecase,
	idempotency IdempotencyStore,
	evidenceURL, jurisdictionURL string,
) *HTTPHandler {
	return &HTTPHandler{
		logger:          logger,
		costlineUC:      costlineUC,
		runUC:           runUC,
		disputeUC:       disputeUC,
		idempotency:     idempotency,
		evidenceURL:     evidenceURL,
		jurisdictionURL: jurisdictionURL,
	}
}

// ═══════════════════════════════════════════════════════════════════════════
// PARTNER COST LINE HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

func (h *HTTPHandler) RecordCostLine(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	brandID := getBrandIDFromCtx(r.Context())

	var req struct {
<<<<<<< HEAD
		PartnerID        string     `json:"partner_id"`
		PartnerName      string     `json:"partner_name"`
		RatedChargeID    string     `json:"rated_charge_id"`
		SettlementType   string     `json:"settlement_type"`
		CostMinorUnits   int64      `json:"cost_amount_minor_units"`
		RevenueMinorUnits *int64    `json:"revenue_amount_minor_units"`
		SharePct         *string    `json:"share_percentage"`
		CurrencyCode     string     `json:"currency_code"`
		RoundingPolicyID string     `json:"rounding_policy_id"`
		SettlementPeriod string     `json:"settlement_period"`
		FxRateID         string     `json:"fx_rate_id"`
		FxRateSource     string     `json:"fx_rate_source"`
		FxRateTimestamp  *time.Time `json:"fx_rate_timestamp"`
		PolicyVersionID  string     `json:"policy_version_id"`
		CreatedBy        string     `json:"created_by"`
=======
		PartnerID         string  `json:"partner_id"`
		PartnerName       string  `json:"partner_name"`
		RatedChargeID     string  `json:"rated_charge_id"`
		SettlementType    string  `json:"settlement_type"`
		CostMinorUnits    int64   `json:"cost_amount_minor_units"`
		RevenueMinorUnits *int64  `json:"revenue_amount_minor_units"`
		SharePct          *string `json:"share_percentage"`
		CurrencyCode      string  `json:"currency_code"`
		RoundingPolicyID  string  `json:"rounding_policy_id"`
		SettlementPeriod  string  `json:"settlement_period"`
		CreatedBy         string  `json:"created_by"`
>>>>>>> 131db72af56a5ad2cbbd9f08b3b0ca3dced0a37a
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}
	if req.RoundingPolicyID == "" {
		req.RoundingPolicyID = "HALF_UP"
	}

	cl, err := h.costlineUC.RecordCostLine(r.Context(), tenantID, brandID, req.PartnerID, req.PartnerName, req.RatedChargeID, req.SettlementType, req.CostMinorUnits, req.RevenueMinorUnits, req.SharePct, req.CurrencyCode, req.RoundingPolicyID, req.SettlementPeriod, req.FxRateID, req.FxRateSource, req.FxRateTimestamp, req.PolicyVersionID, req.CreatedBy)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, cl)
}

func (h *HTTPHandler) GetCostLine(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	cl, err := h.costlineUC.GetCostLine(r.Context(), tenantID, id)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cl)
}

func (h *HTTPHandler) ListCostLines(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	partnerID := r.URL.Query().Get("partner_id")
	settlementType := r.URL.Query().Get("settlement_type")
	status := r.URL.Query().Get("status")
	cursor := r.URL.Query().Get("cursor")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	lines, nextCursor, err := h.costlineUC.ListCostLines(r.Context(), tenantID, partnerID, settlementType, status, limit, cursor)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": lines, "next_cursor": nextCursor})
}

func (h *HTTPHandler) ReverseCostLine(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	var req struct {
		Reason    string `json:"reason"`
		UpdatedBy string `json:"updated_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	reversal, err := h.costlineUC.ReverseCostLine(r.Context(), tenantID, id, req.Reason, req.UpdatedBy)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, reversal)
}

func (h *HTTPHandler) SumByPartner(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	partnerID := r.URL.Query().Get("partner_id")
	currencyCode := r.URL.Query().Get("currency_code")

	// partner_id is cast to ::uuid downstream; reject an empty/missing value with a
	// 400 rather than letting the cast fail as a 500.
	if partnerID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "partner_id query parameter is required", false)
		return
	}

	total, err := h.costlineUC.SumByPartner(r.Context(), tenantID, partnerID, currencyCode)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"partner_id":             partnerID,
		"total_cost_minor_units": total,
		"currency_code":          currencyCode,
	})
}

func (h *HTTPHandler) SumBySettlementType(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	currencyCode := r.URL.Query().Get("currency_code")

	sums, err := h.costlineUC.SumBySettlementType(r.Context(), tenantID, currencyCode)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sums_by_type": sums, "currency_code": currencyCode})
}

// ═══════════════════════════════════════════════════════════════════════════
// SETTLEMENT RUN HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

func (h *HTTPHandler) CreateRun(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	brandID := getBrandIDFromCtx(r.Context())

	var req struct {
		PartnerID    string    `json:"partner_id"`
		PartnerName  string    `json:"partner_name"`
		CurrencyCode string    `json:"currency_code"`
		PeriodStart  time.Time `json:"period_start"`
		PeriodEnd    time.Time `json:"period_end"`
		CreatedBy    string    `json:"created_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	run, err := h.runUC.CreateRun(r.Context(), tenantID, brandID, req.PartnerID, req.PartnerName, req.CurrencyCode, req.CurrencyCode, "", req.PeriodStart, req.PeriodEnd, req.CreatedBy)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, run)
}

func (h *HTTPHandler) GetRun(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	run, err := h.runUC.GetRun(r.Context(), tenantID, id)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (h *HTTPHandler) ListRuns(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	partnerID := r.URL.Query().Get("partner_id")
	status := r.URL.Query().Get("status")
	cursor := r.URL.Query().Get("cursor")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	runs, nextCursor, err := h.runUC.ListRuns(r.Context(), tenantID, partnerID, status, limit, cursor)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": runs, "next_cursor": nextCursor})
}

func (h *HTTPHandler) GetRunDashboard(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	counts, err := h.runUC.GetDashboard(r.Context(), tenantID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status_counts": counts})
}

func (h *HTTPHandler) CloseRun(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	var req struct {
		TotalCost      int64  `json:"total_cost_minor_units"`
		TotalRevenue   int64  `json:"total_revenue_minor_units"`
		NetSettlement  int64  `json:"net_settlement_minor_units"`
		CostLineCount  int    `json:"cost_line_count"`
		FxRateID       string `json:"fx_rate_id"`
		FxRateSource   string `json:"fx_rate_source"`
		FxRateSnapshot string `json:"fx_rate_snapshot"`
		UpdatedBy      string `json:"updated_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.runUC.CloseRun(r.Context(), tenantID, id, req.TotalCost, req.TotalRevenue, req.NetSettlement, req.CostLineCount, req.FxRateID, req.FxRateSource, req.FxRateSnapshot, req.UpdatedBy); err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "CLOSED"})
}

func (h *HTTPHandler) GenerateStatement(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	var req struct {
<<<<<<< HEAD
		StatementRef string `json:"statement_ref"`
		UpdatedBy    string `json:"updated_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}
=======
		UpdatedBy string `json:"updated_by"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
>>>>>>> 131db72af56a5ad2cbbd9f08b3b0ca3dced0a37a

	if err := h.runUC.GenerateStatement(r.Context(), tenantID, id, req.StatementRef, req.UpdatedBy); err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "STATEMENT_GENERATED"})
}

func (h *HTTPHandler) ApproveRun(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	var req struct {
<<<<<<< HEAD
		ApprovedBy string `json:"approved_by"`
		UpdatedBy  string `json:"updated_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}
=======
		UpdatedBy string `json:"updated_by"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
>>>>>>> 131db72af56a5ad2cbbd9f08b3b0ca3dced0a37a

	if err := h.runUC.ApproveRun(r.Context(), tenantID, id, req.ApprovedBy, req.UpdatedBy); err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "APPROVED"})
}

func (h *HTTPHandler) InitiatePayment(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	var req struct{ UpdatedBy string `json:"updated_by"` }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.runUC.InitiatePayment(r.Context(), tenantID, id, req.UpdatedBy); err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "PAYMENT_INITIATED"})
}

func (h *HTTPHandler) SettleRun(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

<<<<<<< HEAD
	var req struct{ UpdatedBy string `json:"updated_by"` }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}
=======
	var req struct {
		UpdatedBy string `json:"updated_by"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
>>>>>>> 131db72af56a5ad2cbbd9f08b3b0ca3dced0a37a

	if err := h.runUC.SettleRun(r.Context(), tenantID, id, req.UpdatedBy); err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "SETTLED"})
}

func (h *HTTPHandler) DisputeRun(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	var req struct {
		Reason    string `json:"reason"`
		UpdatedBy string `json:"updated_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.runUC.DisputeRun(r.Context(), tenantID, id, req.Reason, req.UpdatedBy); err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "DISPUTED"})
}

func (h *HTTPHandler) MarkAdjustmentPending(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	var req struct{ UpdatedBy string `json:"updated_by"` }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.runUC.MarkAdjustmentPending(r.Context(), tenantID, id, req.UpdatedBy); err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ADJUSTMENT_PENDING"})
}

func (h *HTTPHandler) ListRunDisputes(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	disputes, err := h.disputeUC.ListByRun(r.Context(), runID, limit)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": disputes})
}

// ═══════════════════════════════════════════════════════════════════════════
// SETTLEMENT DISPUTE HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

func (h *HTTPHandler) OpenDispute(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	brandID := getBrandIDFromCtx(r.Context())

	var req struct {
		RunID     string `json:"run_id"`
		PartnerID string `json:"partner_id"`
		Reason    string `json:"reason"`
		CreatedBy string `json:"created_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	d, err := h.disputeUC.OpenDispute(r.Context(), tenantID, brandID, req.RunID, req.PartnerID, req.Reason, req.CreatedBy)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, d)
}

func (h *HTTPHandler) GetDispute(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	d, err := h.disputeUC.GetDispute(r.Context(), tenantID, id)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (h *HTTPHandler) ListDisputes(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	status := r.URL.Query().Get("status")
	cursor := r.URL.Query().Get("cursor")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	disputes, nextCursor, err := h.disputeUC.ListDisputes(r.Context(), tenantID, status, limit, cursor)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": disputes, "next_cursor": nextCursor})
}

func (h *HTTPHandler) GetDisputeDashboard(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	counts, err := h.disputeUC.GetDashboard(r.Context(), tenantID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status_counts": counts})
}

func (h *HTTPHandler) InvestigateDispute(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	var req struct {
		AssignedTo string `json:"assigned_to"`
		UpdatedBy  string `json:"updated_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.disputeUC.InvestigateDispute(r.Context(), tenantID, id, req.AssignedTo, req.UpdatedBy); err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "UNDER_INVESTIGATION"})
}

func (h *HTTPHandler) ResolveDispute(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	var req struct {
		ResolutionNotes      string `json:"resolution_notes"`
		AdjustmentMinorUnits *int64 `json:"adjustment_amount_minor_units"`
		CurrencyCode         string `json:"currency_code"`
		UpdatedBy            string `json:"updated_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.disputeUC.ResolveDispute(r.Context(), tenantID, id, req.ResolutionNotes, req.AdjustmentMinorUnits, req.CurrencyCode, req.UpdatedBy); err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "RESOLVED"})
}

func (h *HTTPHandler) RejectDispute(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	var req struct {
		ResolutionNotes string `json:"resolution_notes"`
		UpdatedBy       string `json:"updated_by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.disputeUC.RejectDispute(r.Context(), tenantID, id, req.ResolutionNotes, req.UpdatedBy); err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "REJECTED"})
}

func (h *HTTPHandler) EscalateDispute(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	id := r.PathValue("id")

	var req struct {
		UpdatedBy string `json:"updated_by"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if err := h.disputeUC.EscalateDispute(r.Context(), tenantID, id, req.UpdatedBy); err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ESCALATED"})
}

// ═══════════════════════════════════════════════════════════════════════════
// SHARED RESPONSE HELPERS
// ═══════════════════════════════════════════════════════════════════════════

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, code, message string, retryable bool) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":      code,
		"message":   message,
		"retryable": retryable,
	})
}

func (h *HTTPHandler) handleDomainError(w http.ResponseWriter, err error) {
	msg := err.Error()
	switch msg {
	case "partner cost line not found", "settlement run not found", "settlement dispute not found":
		writeError(w, http.StatusNotFound, "NOT_FOUND", msg, false)
	case "invalid settlement type", "tenant ID is required", "partner ID is required",
		"currency code is required", "cost amount must be non-negative",
		"share percentage must be between 0 and 100",
		"settlement run ID is required", "dispute reason is required",
		"period_start must be before period_end":
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", msg, false)
	case "invalid settlement run state transition", "invalid dispute state transition":
		writeError(w, http.StatusConflict, "STATE_CONFLICT", msg, false)
	case "cannot reverse a reversal", "cost line has already been reversed":
		writeError(w, http.StatusConflict, "REVERSAL_CONFLICT", msg, false)
	case "concurrency conflict: entity version mismatch":
		writeError(w, http.StatusConflict, "CONCURRENCY_CONFLICT", msg, true)
	case "operation not permitted on a deleted run", "operation not permitted on a deleted dispute":
		writeError(w, http.StatusGone, "RESOURCE_DELETED", msg, false)
	default:
		h.logger.Error("unhandled domain error", slog.String("error", msg))
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An internal error occurred", true)
	}
}

func parseIntParam(s string, defaultVal int) int {
	if s == "" {
		return defaultVal
	}
	v, err := strconv.Atoi(s)
	if err != nil || v <= 0 {
		return defaultVal
	}
	return v
}
