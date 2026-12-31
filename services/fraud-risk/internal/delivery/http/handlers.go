package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	fraudcaseUC "zoikonex/fraud-risk/internal/usecase/fraudcase"
	fraudruleUC "zoikonex/fraud-risk/internal/usecase/fraudrule"
	risksignalUC "zoikonex/fraud-risk/internal/usecase/risksignal"

	"zoikonex/fraud-risk/internal/delivery/http/dto"
	"zoikonex/fraud-risk/internal/delivery/http/mapper"
	"zoikonex/fraud-risk/internal/domain/fraudcase"
)

// HTTPHandler aggregates all fraud-risk REST endpoint handlers.
type HTTPHandler struct {
	logger        *slog.Logger
	caseUsecase   fraudcaseUC.FraudCaseUsecase
	signalUsecase risksignalUC.RiskSignalUsecase
	ruleUsecase   fraudruleUC.FraudRuleUsecase
	reports       *reportHandler
}

func NewHTTPHandler(
	logger *slog.Logger,
	caseUsecase fraudcaseUC.FraudCaseUsecase,
	signalUsecase risksignalUC.RiskSignalUsecase,
	ruleUsecase fraudruleUC.FraudRuleUsecase,
) *HTTPHandler {
	return &HTTPHandler{
		logger:        logger,
		caseUsecase:   caseUsecase,
		signalUsecase: signalUsecase,
		ruleUsecase:   ruleUsecase,
	}
}

// ═══════════════════════════════════════════════════════════════════════════
// FRAUD CASE HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

// POST /v1/fraud-cases
func (h *HTTPHandler) OpenCase(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	brandID := getBrandIDFromCtx(r.Context())

	var req struct {
		CaseType     string `json:"case_type"`
		Description  string `json:"description"`
		RiskScore    int    `json:"risk_score"`
		CustomerID   string `json:"customer_id"`
		SubscriberID string `json:"subscriber_id"`
		AccountID    string `json:"account_id"`
		// ReportChannel: how the case came in; required for SIM_SWAP_FRAUD.
		ReportChannel string `json:"report_channel"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	fc, err := h.caseUsecase.OpenCase(r.Context(), tenantID, brandID, req.CaseType, req.Description, req.RiskScore, req.CustomerID, req.SubscriberID, req.AccountID, req.ReportChannel)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, mapper.MapToFraudCaseResponse(fc))
}

// GET /v1/fraud-cases/{id}
func (h *HTTPHandler) GetCase(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	caseID := r.PathValue("id")

	if caseID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "case ID is required", false)
		return
	}

	fc, err := h.caseUsecase.GetCase(r.Context(), tenantID, caseID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, mapper.MapToFraudCaseResponse(fc))
}

// GET /v1/fraud-cases
func (h *HTTPHandler) ListCases(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())

	status := r.URL.Query().Get("status")
	caseType := r.URL.Query().Get("case_type")
	riskLevel := r.URL.Query().Get("risk_level")
	cursor := r.URL.Query().Get("cursor")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	cases, nextCursor, err := h.caseUsecase.ListCases(r.Context(), tenantID, status, caseType, riskLevel, limit, cursor)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"data":        mapper.MapToFraudCaseList(cases),
		"next_cursor": nextCursor,
	})
}

// GET /v1/customer-records/{id}/fraud-cases (platform service only): what kind of
// case, where it stands and when, not what is suspected.
func (h *HTTPHandler) ListCustomerCases(w http.ResponseWriter, r *http.Request) {
	cases, err := h.caseUsecase.ListByCustomer(r.Context(), getTenantIDFromCtx(r.Context()), r.PathValue("id"), 50)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	type row struct {
		ID         string    `json:"id"`
		CaseType   string    `json:"case_type"`
		Status     string    `json:"status"`
		DetectedAt time.Time `json:"detected_at"`
	}
	out := make([]row, 0, len(cases))
	for _, c := range cases {
		out = append(out, row{c.ID, c.CaseType, c.Status, c.DetectedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"cases": out})
}

// GET /v1/fraud-cases/dashboard
func (h *HTTPHandler) GetDashboard(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())

	counts, err := h.caseUsecase.GetDashboard(r.Context(), tenantID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, dto.FraudDashboardResponse{
		StatusCounts: counts,
	})
}

// GET /v1/fraud-cases/sim-swap-metrics?from=&to= (RFC 3339): the fraud figures
// of the FCC SIM-change record (47 CFR 64.2010(h)(8)) for SIM_SWAP_FRAUD cases
// detected in [from, to).
func (h *HTTPHandler) GetSIMSwapMetrics(w http.ResponseWriter, r *http.Request) {
	from, err1 := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
	to, err2 := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
	if err1 != nil || err2 != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "from and to are required, as RFC 3339 times.", false)
		return
	}
	m, err := h.caseUsecase.SIMSwapMetrics(r.Context(), getTenantIDFromCtx(r.Context()), from, to)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

// POST /v1/fraud-cases/{id}/investigate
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

	if err := h.caseUsecase.InvestigateCase(r.Context(), tenantID, caseID, req.AssignedTo, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "INVESTIGATING"})
}

// POST /v1/fraud-cases/{id}/escalate
func (h *HTTPHandler) EscalateCase(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	caseID := r.PathValue("id")

	var req struct {
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.caseUsecase.EscalateCase(r.Context(), tenantID, caseID, req.Reason, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ESCALATED"})
}

// POST /v1/fraud-cases/{id}/resolve
func (h *HTTPHandler) ResolveCase(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	caseID := r.PathValue("id")

	var req struct {
		ResolutionNotes   string `json:"resolution_notes"`
		RecommendedAction string `json:"recommended_action"` // AI recommendation only
		// FraudConfirmed: the finding; required for SIM_SWAP_FRAUD.
		FraudConfirmed *bool `json:"fraud_confirmed"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.caseUsecase.ResolveCase(r.Context(), tenantID, caseID, req.ResolutionNotes, req.RecommendedAction, actorOf(r), req.FraudConfirmed); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "RESOLVED"})
}

// POST /v1/fraud-cases/{id}/false-positive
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

	if err := h.caseUsecase.MarkFalsePositive(r.Context(), tenantID, caseID, req.Reason, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "FALSE_POSITIVE"})
}

// POST /v1/fraud-cases/{id}/close
func (h *HTTPHandler) CloseCase(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	caseID := r.PathValue("id")

	var req struct {
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.caseUsecase.CloseCase(r.Context(), tenantID, caseID, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "CLOSED"})
}

// PATCH /v1/fraud-cases/{id}/risk-score
func (h *HTTPHandler) UpdateRiskScore(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	caseID := r.PathValue("id")

	var req struct {
		RiskScore int `json:"risk_score"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.caseUsecase.UpdateRiskScore(r.Context(), tenantID, caseID, req.RiskScore, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// ═══════════════════════════════════════════════════════════════════════════
// RISK SIGNAL HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

// POST /v1/risk-signals
func (h *HTTPHandler) IngestSignal(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())

	var req struct {
		FraudCaseID      string  `json:"fraud_case_id"`
		SignalSource     string  `json:"signal_source"`
		SignalType       string  `json:"signal_type"`
		SignalScore      int     `json:"signal_score"`
		RawSignal        string  `json:"raw_signal"` // JSONB payload
		ModelID          string  `json:"model_id"`
		ModelVersion     string  `json:"model_version"`
		ModelConfidence  float64 `json:"model_confidence"`
		ModelExplanation string  `json:"model_explanation"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	signal, err := h.signalUsecase.IngestSignal(
		r.Context(), tenantID, req.FraudCaseID,
		req.SignalSource, req.SignalType, req.SignalScore, req.RawSignal,
		req.ModelID, req.ModelVersion, req.ModelConfidence, req.ModelExplanation,
	)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, mapper.MapToRiskSignalResponse(signal))
}

// GET /v1/risk-signals
func (h *HTTPHandler) ListSignals(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	cursor := r.URL.Query().Get("cursor")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	signals, nextCursor, err := h.signalUsecase.ListByTenant(r.Context(), tenantID, limit, cursor)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"data":        mapper.MapToRiskSignalList(signals),
		"next_cursor": nextCursor,
	})
}

// GET /v1/fraud-cases/{id}/signals
func (h *HTTPHandler) ListSignalsByCase(w http.ResponseWriter, r *http.Request) {
	caseID := r.PathValue("id")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	signals, err := h.signalUsecase.ListByCaseID(r.Context(), caseID, limit)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"data": mapper.MapToRiskSignalList(signals),
	})
}

// ═══════════════════════════════════════════════════════════════════════════
// FRAUD RULE HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

// POST /v1/fraud-rules
func (h *HTTPHandler) CreateRule(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	brandID := getBrandIDFromCtx(r.Context())

	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		RuleType    string `json:"rule_type"`
		ConfigJSON  string `json:"config_json"`
		OutputType  string `json:"output_type"`
		OutputScore int    `json:"output_score"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	rule, err := h.ruleUsecase.CreateRule(
		r.Context(), tenantID, brandID,
		req.Name, req.Description, req.RuleType, req.ConfigJSON,
		req.OutputType, req.OutputScore, actorOf(r),
	)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, mapper.MapToFraudRuleResponse(rule))
}

// GET /v1/fraud-rules/{id}
func (h *HTTPHandler) GetRule(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	ruleID := r.PathValue("id")

	rule, err := h.ruleUsecase.GetRule(r.Context(), tenantID, ruleID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, mapper.MapToFraudRuleResponse(rule))
}

// GET /v1/fraud-rules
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
		"data":        mapper.MapToFraudRuleList(rules),
		"next_cursor": nextCursor,
	})
}

// GET /v1/fraud-rules/active
func (h *HTTPHandler) ListActiveRules(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())

	rules, err := h.ruleUsecase.ListActiveRules(r.Context(), tenantID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"data": mapper.MapToFraudRuleList(rules),
	})
}

// PUT /v1/fraud-rules/{id}
func (h *HTTPHandler) UpdateRuleConfig(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	ruleID := r.PathValue("id")

	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		ConfigJSON  string `json:"config_json"`
		OutputType  string `json:"output_type"`
		OutputScore int    `json:"output_score"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	if err := h.ruleUsecase.UpdateRuleConfig(r.Context(), tenantID, ruleID, req.Name, req.Description, req.ConfigJSON, req.OutputType, req.OutputScore, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// POST /v1/fraud-rules/{id}/activate
func (h *HTTPHandler) ActivateRule(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	ruleID := r.PathValue("id")

	var req struct {
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if err := h.ruleUsecase.ActivateRule(r.Context(), tenantID, ruleID, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ACTIVE"})
}

// POST /v1/fraud-rules/{id}/disable
func (h *HTTPHandler) DisableRule(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	ruleID := r.PathValue("id")

	var req struct {
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if err := h.ruleUsecase.DisableRule(r.Context(), tenantID, ruleID, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "DISABLED"})
}

// POST /v1/fraud-rules/{id}/archive
func (h *HTTPHandler) ArchiveRule(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	ruleID := r.PathValue("id")

	var req struct {
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if err := h.ruleUsecase.ArchiveRule(r.Context(), tenantID, ruleID, actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ARCHIVED"})
}

// ═══════════════════════════════════════════════════════════════════════════
// SHARED RESPONSE HELPERS
// ═══════════════════════════════════════════════════════════════════════════

// writeJSON writes a JSON response with the given status code.
// CheckOpenCase answers POST /v1/open-case-checks: does the account or customer
// have an open fraud case? It says only yes or no.
func (h *HTTPHandler) CheckOpenCase(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountID  string `json:"account_id"`
		CustomerID string `json:"customer_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil ||
		uuid.Validate(req.AccountID) != nil || uuid.Validate(req.CustomerID) != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "body must be JSON with account_id and customer_id, both UUIDs", false)
		return
	}
	held, err := h.caseUsecase.HasOpenCase(r.Context(), getTenantIDFromCtx(r.Context()), req.AccountID, req.CustomerID)
	if err != nil {
		h.logger.Error("open case check failed", slog.String("error", err.Error()))
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "the check could not be made", true)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"held": held})
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// writeError writes a standardized error response per v2.3 spec §3.1.
func writeError(w http.ResponseWriter, status int, code, message string, retryable bool) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":      code,
		"message":   message,
		"retryable": retryable,
	})
}

// handleDomainError maps domain errors to appropriate HTTP status codes.
func (h *HTTPHandler) handleDomainError(w http.ResponseWriter, err error) {
	msg := err.Error()

	switch {
	case errors.Is(err, fraudcase.ErrInvalidReportChannel), errors.Is(err, fraudcase.ErrReportChannelNeeded),
		errors.Is(err, fraudcase.ErrConfirmationNeeded), errors.Is(err, fraudcaseUC.ErrInvalidPeriod):
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", msg, false)
		return
	}

	switch msg {
	case "fraud case not found", "fraud rule not found":
		writeError(w, http.StatusNotFound, "NOT_FOUND", msg, false)
	case "invalid fraud case state transition", "invalid fraud rule state transition",
		"rule can only be edited when in DRAFT or DISABLED state":
		writeError(w, http.StatusConflict, "STATE_CONFLICT", msg, false)
	case "invalid fraud case type", "invalid fraud rule type",
		"risk score must be between 0 and 100",
		"tenant ID is required", "case type is required",
		"signal source is required", "signal type is required",
		"raw signal data is required", "rule name is required",
		"rule configuration is required",
		"AI model signals must include model_id, model_version, and model_confidence":
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", msg, false)
	case "concurrency conflict: entity version mismatch":
		writeError(w, http.StatusConflict, "CONCURRENCY_CONFLICT", msg, true)
	case "operation not permitted on a deleted case":
		writeError(w, http.StatusGone, "RESOURCE_DELETED", msg, false)
	default:
		h.logger.Error("unhandled domain error", slog.String("error", msg))
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An internal error occurred", true)
	}
}

// parseIntParam parses an integer query parameter with a default fallback.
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
