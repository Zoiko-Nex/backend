package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"zoikonex/tax-jurisdiction/internal/delivery/http/mapper"
	exemptionDomain "zoikonex/tax-jurisdiction/internal/domain/exemption"
	jurisdictionDomain "zoikonex/tax-jurisdiction/internal/domain/jurisdiction"
	taxdecisionDomain "zoikonex/tax-jurisdiction/internal/domain/taxdecision"
	pgstore "zoikonex/tax-jurisdiction/internal/repository/postgres"
	exemptionUC "zoikonex/tax-jurisdiction/internal/usecase/exemption"
	jurisdictionUC "zoikonex/tax-jurisdiction/internal/usecase/jurisdiction"
	taxdecisionUC "zoikonex/tax-jurisdiction/internal/usecase/taxdecision"
)

// HTTPHandler aggregates all tax-jurisdiction REST endpoint handlers.
type HTTPHandler struct {
	logger         *slog.Logger
	jurisdictionUC jurisdictionUC.JurisdictionUsecase
	decisionUC     taxdecisionUC.TaxDecisionUsecase
	exemptionUC    exemptionUC.ExemptionUsecase
}

func NewHTTPHandler(
	logger *slog.Logger,
	jurisdictionUC jurisdictionUC.JurisdictionUsecase,
	decisionUC taxdecisionUC.TaxDecisionUsecase,
	exemptionUC exemptionUC.ExemptionUsecase,
) *HTTPHandler {
	return &HTTPHandler{
		logger:         logger,
		jurisdictionUC: jurisdictionUC,
		decisionUC:     decisionUC,
		exemptionUC:    exemptionUC,
	}
}

// ═══════════════════════════════════════════════════════════════════════════
// JURISDICTION POLICY HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

// POST /v1/jurisdiction-policies
func (h *HTTPHandler) CreatePolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	brandID := getBrandIDFromCtx(r.Context())

	var req struct {
		JurisdictionCode string                         `json:"jurisdiction_code"`
		CountryCode      string                         `json:"country_code"`
		ProviderName     string                         `json:"provider_name"`
		PolicyVersion    string                         `json:"policy_version"`
		CurrencyCode     string                         `json:"currency_code"`
		TaxCategoryMap   jurisdictionDomain.CategoryMap `json:"tax_category_map"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	policy, err := h.jurisdictionUC.CreatePolicy(r.Context(), tenantID, brandID, req.JurisdictionCode, req.CountryCode, req.ProviderName, req.PolicyVersion, req.CurrencyCode, req.TaxCategoryMap)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, mapper.MapToPolicyResponse(policy))
}

// GET /v1/jurisdiction-policies
func (h *HTTPHandler) ListPolicies(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	jurisdictionCode := r.URL.Query().Get("jurisdiction_code")
	status := r.URL.Query().Get("status")
	cursor := r.URL.Query().Get("cursor")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	policies, nextCursor, err := h.jurisdictionUC.ListPolicies(r.Context(), tenantID, jurisdictionCode, status, limit, cursor)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": mapper.MapToPolicyList(policies), "next_cursor": nextCursor})
}

// GET /v1/jurisdiction-policies/active?jurisdiction_code=US-CA
func (h *HTTPHandler) GetActivePolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	jurisdictionCode := r.URL.Query().Get("jurisdiction_code")
	if jurisdictionCode == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "jurisdiction_code query parameter is required", false)
		return
	}

	policy, err := h.jurisdictionUC.GetActivePolicy(r.Context(), tenantID, jurisdictionCode)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapToPolicyResponse(policy))
}

// GET /v1/jurisdiction-policies/{id}
func (h *HTTPHandler) GetPolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	policy, err := h.jurisdictionUC.GetPolicy(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapToPolicyResponse(policy))
}

// PUT /v1/jurisdiction-policies/{id}
func (h *HTTPHandler) UpdatePolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())

	var req struct {
		ProviderName   string                         `json:"provider_name"`
		PolicyVersion  string                         `json:"policy_version"`
		CurrencyCode   string                         `json:"currency_code"`
		TaxCategoryMap jurisdictionDomain.CategoryMap `json:"tax_category_map"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	policy, err := h.jurisdictionUC.UpdatePolicy(r.Context(), tenantID, r.PathValue("id"), req.ProviderName, req.PolicyVersion, req.CurrencyCode, req.TaxCategoryMap)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapToPolicyResponse(policy))
}

// POST /v1/jurisdiction-policies/{id}/activate
func (h *HTTPHandler) ActivatePolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	policy, err := h.jurisdictionUC.ActivatePolicy(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapToPolicyResponse(policy))
}

// POST /v1/jurisdiction-policies/{id}/supersede
func (h *HTTPHandler) SupersedePolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	if err := h.jurisdictionUC.SupersedePolicy(r.Context(), tenantID, r.PathValue("id")); err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "SUPERSEDED"})
}

// ═══════════════════════════════════════════════════════════════════════════
// TAX DECISION HANDLERS (the engine)
// ═══════════════════════════════════════════════════════════════════════════

// POST /v1/tax-decisions — determine tax (Billing asks the engine; P1-7).
func (h *HTTPHandler) DetermineTax(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	brandID := getBrandIDFromCtx(r.Context())

	var req struct {
		CustomerID              string `json:"customer_id"`
		AggregateType           string `json:"aggregate_type"`
		AggregateID             string `json:"aggregate_id"`
		JurisdictionCode        string `json:"jurisdiction_code"`
		TaxCategory             string `json:"tax_category"`
		UsageType               string `json:"usage_type"`
		TaxableAmountMinorUnits int64  `json:"taxable_amount_minor_units"`
		CurrencyCode            string `json:"currency_code"`
		CausationID             string `json:"causation_id"`
		TraceID                 string `json:"trace_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	in := taxdecisionUC.DetermineInput{
		CustomerID:              req.CustomerID,
		AggregateType:           req.AggregateType,
		AggregateID:             req.AggregateID,
		JurisdictionCode:        req.JurisdictionCode,
		TaxCategory:             req.TaxCategory,
		UsageType:               req.UsageType,
		TaxableAmountMinorUnits: req.TaxableAmountMinorUnits,
		CurrencyCode:            req.CurrencyCode,
		CorrelationID:           pgstore.GetCorrelationID(r.Context()),
		CausationID:             req.CausationID,
		TraceID:                 req.TraceID,
	}

	decision, err := h.decisionUC.DetermineTax(r.Context(), tenantID, brandID, in)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, mapper.MapToTaxDecisionResponse(decision))
}

// GET /v1/tax-decisions — list (filter by jurisdiction_code, or aggregate).
func (h *HTTPHandler) ListDecisions(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())

	aggregateType := r.URL.Query().Get("aggregate_type")
	aggregateID := r.URL.Query().Get("aggregate_id")
	if aggregateType != "" && aggregateID != "" {
		decisions, err := h.decisionUC.ListByAggregate(r.Context(), tenantID, aggregateType, aggregateID)
		if err != nil {
			h.handleDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": mapper.MapToTaxDecisionList(decisions)})
		return
	}

	jurisdictionCode := r.URL.Query().Get("jurisdiction_code")
	cursor := r.URL.Query().Get("cursor")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	decisions, nextCursor, err := h.decisionUC.ListDecisions(r.Context(), tenantID, jurisdictionCode, limit, cursor)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": mapper.MapToTaxDecisionList(decisions), "next_cursor": nextCursor})
}

// GET /v1/tax-decisions/dashboard
func (h *HTTPHandler) GetDashboard(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	dash, err := h.decisionUC.GetDashboard(r.Context(), tenantID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dash)
}

// GET /v1/tax-decisions/{id}
func (h *HTTPHandler) GetDecision(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	decision, err := h.decisionUC.GetDecision(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapToTaxDecisionResponse(decision))
}

// ═══════════════════════════════════════════════════════════════════════════
// EXEMPTION HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

// POST /v1/tax-exemptions
func (h *HTTPHandler) CreateExemption(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	brandID := getBrandIDFromCtx(r.Context())

	var req struct {
		CustomerID       string  `json:"customer_id"`
		JurisdictionCode string  `json:"jurisdiction_code"`
		TaxCategory      string  `json:"tax_category"`
		CertificateRef   string  `json:"certificate_ref"`
		ExemptionReason  string  `json:"exemption_reason"`
		ValidTo          *string `json:"valid_to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	var validTo *time.Time
	if req.ValidTo != nil && *req.ValidTo != "" {
		t, err := time.Parse(time.RFC3339, *req.ValidTo)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "valid_to must be RFC3339: "+err.Error(), false)
			return
		}
		validTo = &t
	}

	exemption, err := h.exemptionUC.CreateExemption(r.Context(), tenantID, brandID, req.CustomerID, req.JurisdictionCode, req.TaxCategory, req.CertificateRef, req.ExemptionReason, actorOf(r), validTo)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, mapper.MapToExemptionResponse(exemption))
}

// GET /v1/tax-exemptions
func (h *HTTPHandler) ListExemptions(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	customerID := r.URL.Query().Get("customer_id")
	status := r.URL.Query().Get("status")
	cursor := r.URL.Query().Get("cursor")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	exemptions, err := h.exemptionUC.ListExemptions(r.Context(), tenantID, customerID, status, limit, cursor)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": mapper.MapToExemptionList(exemptions)})
}

// GET /v1/tax-exemptions/{id}
func (h *HTTPHandler) GetExemption(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	exemption, err := h.exemptionUC.GetExemption(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapToExemptionResponse(exemption))
}

// POST /v1/tax-exemptions/{id}/revoke
func (h *HTTPHandler) RevokeExemption(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())

	var req struct {
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if err := h.exemptionUC.RevokeExemption(r.Context(), tenantID, r.PathValue("id"), actorOf(r)); err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "REVOKED"})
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

// handleDomainError maps domain errors to HTTP status codes.
func (h *HTTPHandler) handleDomainError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, jurisdictionDomain.ErrPolicyNotFound),
		errors.Is(err, taxdecisionDomain.ErrDecisionNotFound),
		errors.Is(err, exemptionDomain.ErrNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error(), false)

	case errors.Is(err, jurisdictionDomain.ErrInvalidPolicyState),
		errors.Is(err, jurisdictionDomain.ErrPolicyNotEditable),
		errors.Is(err, exemptionDomain.ErrInvalidState):
		writeError(w, http.StatusConflict, "STATE_CONFLICT", err.Error(), false)

	case errors.Is(err, pgstore.ErrConcurrencyConflict):
		writeError(w, http.StatusConflict, "CONCURRENCY_CONFLICT", err.Error(), true)

	case errors.Is(err, taxdecisionDomain.ErrProviderNotIntegrated):
		writeError(w, http.StatusNotImplemented, "PROVIDER_NOT_INTEGRATED", err.Error(), false)

	case errors.Is(err, taxdecisionDomain.ErrCurrencyMismatch),
		errors.Is(err, taxdecisionDomain.ErrCategoryNotMapped):
		writeError(w, http.StatusUnprocessableEntity, "UNPROCESSABLE", err.Error(), false)

	case errors.Is(err, jurisdictionDomain.ErrMissingTenantID),
		errors.Is(err, jurisdictionDomain.ErrMissingJurisdiction),
		errors.Is(err, jurisdictionDomain.ErrMissingCountry),
		errors.Is(err, jurisdictionDomain.ErrMissingCurrency),
		errors.Is(err, jurisdictionDomain.ErrMissingProvider),
		errors.Is(err, jurisdictionDomain.ErrInvalidProvider),
		errors.Is(err, jurisdictionDomain.ErrInvalidCategoryMap),
		errors.Is(err, taxdecisionDomain.ErrMissingAggregate),
		errors.Is(err, taxdecisionDomain.ErrMissingCategory),
		errors.Is(err, taxdecisionDomain.ErrMissingCurrency),
		errors.Is(err, taxdecisionDomain.ErrNegativeAmount),
		errors.Is(err, exemptionDomain.ErrMissingCustomer),
		errors.Is(err, exemptionDomain.ErrMissingJurisdiction),
		errors.Is(err, exemptionDomain.ErrMissingCertificate):
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error(), false)

	default:
		h.logger.Error("unhandled domain error", slog.String("error", err.Error()))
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
