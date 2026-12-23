package http

import (
	"strings"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"
	carrierbillingUC "zoikonex/revenue-assurance/internal/usecase/carrierbilling"

	"zoikonex/revenue-assurance/internal/delivery/http/mapper"
	leakageUC "zoikonex/revenue-assurance/internal/usecase/leakage"
	reconciliationUC "zoikonex/revenue-assurance/internal/usecase/reconciliation"
	ruleUC "zoikonex/revenue-assurance/internal/usecase/rule"
)

// HTTPHandler aggregates all revenue-assurance REST endpoint handlers.
type HTTPHandler struct {
	logger         *slog.Logger
	reconUsecase   reconciliationUC.ReconciliationUsecase
	leakageUsecase leakageUC.LeakageCaseUsecase
	ruleUsecase    ruleUC.AssuranceRuleUsecase
	// carrierBilling is nil until ORDERING_URL and INTEGRATION_URL are set.
	carrierBilling *carrierbillingUC.Usecase
}

// SetCarrierBilling attaches the carrier to billing check.
func (h *HTTPHandler) SetCarrierBilling(uc *carrierbillingUC.Usecase) { h.carrierBilling = uc }

func NewHTTPHandler(
	logger *slog.Logger,
	reconUsecase reconciliationUC.ReconciliationUsecase,
	leakageUsecase leakageUC.LeakageCaseUsecase,
	ruleUsecase ruleUC.AssuranceRuleUsecase,
) *HTTPHandler {
	return &HTTPHandler{
		logger:         logger,
		reconUsecase:   reconUsecase,
		leakageUsecase: leakageUsecase,
		ruleUsecase:    ruleUsecase,
	}
}

// ═══════════════════════════════════════════════════════════════════════════
// RECONCILIATION RUN HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

// POST /v1/reconciliation-runs
func (h *HTTPHandler) StartRun(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	brandID := getBrandIDFromCtx(r.Context())

	var req struct {
		RunType     string    `json:"run_type"`
		PeriodStart time.Time `json:"period_start"`
		PeriodEnd   time.Time `json:"period_end"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	run, err := h.reconUsecase.StartRun(r.Context(), tenantID, brandID, req.RunType, req.PeriodStart, req.PeriodEnd, actorOf(r))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, mapper.MapToReconciliationResponse(run))
}

// GET /v1/reconciliation-runs/{id}
func (h *HTTPHandler) GetRun(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	runID := r.PathValue("id")

	run, err := h.reconUsecase.GetRun(r.Context(), tenantID, runID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, mapper.MapToReconciliationResponse(run))
}

// GET /v1/reconciliation-runs
func (h *HTTPHandler) ListRuns(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	status := r.URL.Query().Get("status")
	runType := r.URL.Query().Get("run_type")
	cursor := r.URL.Query().Get("cursor")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	runs, nextCursor, err := h.reconUsecase.ListRuns(r.Context(), tenantID, status, runType, limit, cursor)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"data":        mapper.MapToReconciliationList(runs),
		"next_cursor": nextCursor,
	})
}

// GET /v1/reconciliation-runs/dashboard
func (h *HTTPHandler) GetRunDashboard(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())

	counts, err := h.reconUsecase.GetDashboard(r.Context(), tenantID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"status_counts": counts})
}

// POST /v1/reconciliation-runs/{id}/complete
func (h *HTTPHandler) CompleteRun(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	runID := r.PathValue("id")
	if !reportedByService(w, r) {
		return
	}

	var req struct {
		RecordsChecked     int64  `json:"records_checked"`
		RecordsMatched     int64  `json:"records_matched"`
		RecordsMismatched  int64  `json:"records_mismatched"`
		RecordsMissing     int64  `json:"records_missing"`
		LeakageCasesOpened int    `json:"leakage_cases_opened"`
		SummaryNotes       string `json:"summary_notes"`
		EvidenceID         string `json:"evidence_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}
	if strings.TrimSpace(req.EvidenceID) == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "evidence_id is required: the run result must name the evidence it was computed from", false)
		return
	}

	if err := h.reconUsecase.CompleteRun(r.Context(), tenantID, runID, req.RecordsChecked, req.RecordsMatched, req.RecordsMismatched, req.RecordsMissing, req.LeakageCasesOpened, req.SummaryNotes, req.EvidenceID, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "COMPLETED"})
}

// POST /v1/reconciliation-runs/{id}/fail
func (h *HTTPHandler) FailRun(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	runID := r.PathValue("id")

	var req struct {
		ErrorDetails string `json:"error_details"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.reconUsecase.FailRun(r.Context(), tenantID, runID, req.ErrorDetails, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "FAILED"})
}

// POST /v1/reconciliation-runs/{id}/partial
func (h *HTTPHandler) PartialRun(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	runID := r.PathValue("id")
	if !reportedByService(w, r) {
		return
	}

	var req struct {
		RecordsChecked     int64  `json:"records_checked"`
		RecordsMatched     int64  `json:"records_matched"`
		RecordsMismatched  int64  `json:"records_mismatched"`
		RecordsMissing     int64  `json:"records_missing"`
		LeakageCasesOpened int    `json:"leakage_cases_opened"`
		SummaryNotes       string `json:"summary_notes"`
		EvidenceID         string `json:"evidence_id"`
		ErrorDetails       string `json:"error_details"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}
	if strings.TrimSpace(req.EvidenceID) == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "evidence_id is required: the run result must name the evidence it was computed from", false)
		return
	}

	if err := h.reconUsecase.PartialRun(r.Context(), tenantID, runID, req.RecordsChecked, req.RecordsMatched, req.RecordsMismatched, req.RecordsMissing, req.LeakageCasesOpened, req.SummaryNotes, req.ErrorDetails, req.EvidenceID, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "PARTIAL"})
}

// ═══════════════════════════════════════════════════════════════════════════
// LEAKAGE CASE HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

// POST /v1/leakage-cases
func (h *HTTPHandler) OpenLeakageCase(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	brandID := getBrandIDFromCtx(r.Context())

	var req struct {
		RunID               string `json:"run_id"`
		LeakageType         string `json:"leakage_type"`
		Severity            string `json:"severity"`
		Description         string `json:"description"`
		AmountMinorUnits    *int64 `json:"leakage_amount_minor_units"`
		CurrencyCode        string `json:"currency_code"`
		SourceAggregateType string `json:"source_aggregate_type"`
		SourceAggregateID   string `json:"source_aggregate_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	lc, err := h.leakageUsecase.OpenCase(r.Context(), tenantID, brandID, req.RunID, req.LeakageType, req.Severity, req.Description, req.AmountMinorUnits, req.CurrencyCode, req.SourceAggregateType, req.SourceAggregateID, actorOf(r))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, mapper.MapToLeakageResponse(lc))
}

// GET /v1/leakage-cases/{id}
func (h *HTTPHandler) GetLeakageCase(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	caseID := r.PathValue("id")

	lc, err := h.leakageUsecase.GetCase(r.Context(), tenantID, caseID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, mapper.MapToLeakageResponse(lc))
}

// GET /v1/leakage-cases
func (h *HTTPHandler) ListLeakageCases(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	status := r.URL.Query().Get("status")
	leakageType := r.URL.Query().Get("leakage_type")
	severity := r.URL.Query().Get("severity")
	cursor := r.URL.Query().Get("cursor")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	cases, nextCursor, err := h.leakageUsecase.ListCases(r.Context(), tenantID, status, leakageType, severity, limit, cursor)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"data":        mapper.MapToLeakageList(cases),
		"next_cursor": nextCursor,
	})
}

// GET /v1/leakage-cases/dashboard
func (h *HTTPHandler) GetLeakageDashboard(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())

	dashboard, err := h.leakageUsecase.GetDashboard(r.Context(), tenantID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, dashboard)
}

// GET /v1/reconciliation-runs/{id}/leakage-cases
func (h *HTTPHandler) ListLeakageCasesByRun(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	runID := r.PathValue("id")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	cases, err := h.leakageUsecase.ListByRun(r.Context(), tenantID, runID, limit)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"data": mapper.MapToLeakageList(cases)})
}

// POST /v1/leakage-cases/{id}/investigate
func (h *HTTPHandler) InvestigateCase(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	caseID := r.PathValue("id")

	var req struct {
		AssignedTo string `json:"assigned_to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.leakageUsecase.InvestigateCase(r.Context(), tenantID, caseID, req.AssignedTo, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "UNDER_INVESTIGATION"})
}

// POST /v1/leakage-cases/{id}/resolve
func (h *HTTPHandler) ResolveCase(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	caseID := r.PathValue("id")

	var req struct {
		ResolutionNotes string `json:"resolution_notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.leakageUsecase.ResolveCase(r.Context(), tenantID, caseID, req.ResolutionNotes, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "RESOLVED"})
}

// POST /v1/leakage-cases/{id}/write-off
func (h *HTTPHandler) WriteOffCase(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	caseID := r.PathValue("id")

	var req struct {
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.leakageUsecase.WriteOffCase(r.Context(), tenantID, caseID, req.Reason, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "WRITTEN_OFF"})
}

// POST /v1/leakage-cases/{id}/false-positive
func (h *HTTPHandler) MarkFalsePositive(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	caseID := r.PathValue("id")

	var req struct {
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.leakageUsecase.MarkFalsePositive(r.Context(), tenantID, caseID, req.Reason, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "FALSE_POSITIVE"})
}

// ═══════════════════════════════════════════════════════════════════════════
// ASSURANCE RULE HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

// POST /v1/assurance-rules
func (h *HTTPHandler) CreateRule(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	brandID := getBrandIDFromCtx(r.Context())

	var req struct {
		Name              string `json:"name"`
		Description       string `json:"description"`
		RuleType          string `json:"rule_type"`
		ConfigJSON        string `json:"config_json"`
		ApplicableRunType string `json:"applicable_run_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	rule, err := h.ruleUsecase.CreateRule(r.Context(), tenantID, brandID, req.Name, req.Description, req.RuleType, req.ConfigJSON, req.ApplicableRunType, actorOf(r))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, mapper.MapToRuleResponse(rule))
}

// GET /v1/assurance-rules/{id}
func (h *HTTPHandler) GetRule(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	ruleID := r.PathValue("id")

	rule, err := h.ruleUsecase.GetRule(r.Context(), tenantID, ruleID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, mapper.MapToRuleResponse(rule))
}

// GET /v1/assurance-rules
func (h *HTTPHandler) ListRules(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	cursor := r.URL.Query().Get("cursor")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	rules, nextCursor, err := h.ruleUsecase.ListRules(r.Context(), tenantID, limit, cursor)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"data":        mapper.MapToRuleList(rules),
		"next_cursor": nextCursor,
	})
}

// GET /v1/assurance-rules/active
func (h *HTTPHandler) ListActiveRules(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())

	rules, err := h.ruleUsecase.ListActiveRules(r.Context(), tenantID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"data": mapper.MapToRuleList(rules)})
}

// PUT /v1/assurance-rules/{id}
func (h *HTTPHandler) UpdateRuleConfig(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	ruleID := r.PathValue("id")

	var req struct {
		Name              string `json:"name"`
		Description       string `json:"description"`
		ConfigJSON        string `json:"config_json"`
		ApplicableRunType string `json:"applicable_run_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.ruleUsecase.UpdateRuleConfig(r.Context(), tenantID, ruleID, req.Name, req.Description, req.ConfigJSON, req.ApplicableRunType, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// POST /v1/assurance-rules/{id}/activate
func (h *HTTPHandler) ActivateRule(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	ruleID := r.PathValue("id")

	if err := h.ruleUsecase.ActivateRule(r.Context(), tenantID, ruleID, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ACTIVE"})
}

// POST /v1/assurance-rules/{id}/disable
func (h *HTTPHandler) DisableRule(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	ruleID := r.PathValue("id")

	if err := h.ruleUsecase.DisableRule(r.Context(), tenantID, ruleID, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "DISABLED"})
}

// POST /v1/assurance-rules/{id}/archive
func (h *HTTPHandler) ArchiveRule(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	ruleID := r.PathValue("id")

	if err := h.ruleUsecase.ArchiveRule(r.Context(), tenantID, ruleID, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ARCHIVED"})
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
	case "reconciliation run not found", "leakage case not found", "assurance rule not found":
		writeError(w, http.StatusNotFound, "NOT_FOUND", msg, false)
	case "reconciliation counts must not be negative":
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", msg, false)
	case "invalid reconciliation run state transition", "invalid leakage case state transition",
		"invalid assurance rule state transition",
		"rule can only be edited when in DRAFT or DISABLED state",
		"run is already in a terminal state":
		writeError(w, http.StatusConflict, "STATE_CONFLICT", msg, false)
	case "invalid reconciliation run type", "invalid leakage type",
		"invalid severity level", "invalid assurance rule type",
		"tenant ID is required", "run type is required",
		"reconciliation run ID is required", "description is required",
		"leakage amount cannot be negative",
		"period_start must be before period_end",
		"rule name is required", "rule configuration is required":
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", msg, false)
	case "concurrency conflict: entity version mismatch":
		writeError(w, http.StatusConflict, "CONCURRENCY_CONFLICT", msg, true)
	case "operation not permitted on a deleted run", "operation not permitted on a deleted case":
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

// reportedByService refuses a run result from anything but a service account.
// Revenue assurance holds none of the records a run compares, so the counts
// must come from the job that did the comparison, never from a person's login
// (backend #114).
func reportedByService(w http.ResponseWriter, r *http.Request) bool {
	if c := GetClaims(r.Context()); c != nil && c.IdentityType == "Machine" {
		return true
	}
	writeError(w, http.StatusForbidden, "FORBIDDEN", "reconciliation results can only be reported by a service account", false)
	return false
}
