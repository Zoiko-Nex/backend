package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"zoikonex/payments/internal/delivery/http/mapper"
	paymentDomain "zoikonex/payments/internal/domain/payment"
	"zoikonex/payments/internal/domain/provider"
	refundDomain "zoikonex/payments/internal/domain/refund"
	settlementDomain "zoikonex/payments/internal/domain/settlement"
	pgstore "zoikonex/payments/internal/repository/postgres"
	paymentUC "zoikonex/payments/internal/usecase/payment"
	refundUC "zoikonex/payments/internal/usecase/refund"
	settlementUC "zoikonex/payments/internal/usecase/settlement"
	webhookUC "zoikonex/payments/internal/usecase/webhook"
)

// HTTPHandler aggregates all payments REST endpoint handlers.
type HTTPHandler struct {
	logger        *slog.Logger
	paymentUC     paymentUC.PaymentUsecase
	refundUC      refundUC.RefundUsecase
	settlementUC  settlementUC.SettlementUsecase
	webhookUC     webhookUC.WebhookUsecase
	webhookSecret string
}

func NewHTTPHandler(
	logger *slog.Logger,
	payments paymentUC.PaymentUsecase,
	refunds refundUC.RefundUsecase,
	settlements settlementUC.SettlementUsecase,
	webhooks webhookUC.WebhookUsecase,
	webhookSecret string,
) *HTTPHandler {
	return &HTTPHandler{
		logger:        logger,
		paymentUC:     payments,
		refundUC:      refunds,
		settlementUC:  settlements,
		webhookUC:     webhooks,
		webhookSecret: webhookSecret,
	}
}

// ═══════════════════════════════════════════════════════════════════════════
// PAYMENT INTENT HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

// POST /v1/payment-intents — open a payment intent (idempotent).
func (h *HTTPHandler) CreateIntent(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	brandID := getBrandIDFromCtx(r.Context())

	var req struct {
		InvoiceID          string `json:"invoice_id"`
		AccountID          string `json:"account_id"`
		CustomerID         string `json:"customer_id"`
		PaymentRail        string `json:"payment_rail"`
		ProviderName       string `json:"provider_name"`
		AmountMinorUnits   int64  `json:"amount_minor_units"`
		CurrencyCode       string `json:"currency_code"`
		PaymentMethodToken string `json:"payment_method_token"`
		JurisdictionCode   string `json:"jurisdiction_code"`
		IdempotencyKey     string `json:"idempotency_key"`
		CausationID        string `json:"causation_id"`
		TraceID            string `json:"trace_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	in := paymentUC.CreateInput{
		InvoiceID:          req.InvoiceID,
		AccountID:          req.AccountID,
		CustomerID:         req.CustomerID,
		PaymentRail:        req.PaymentRail,
		ProviderName:       req.ProviderName,
		AmountMinorUnits:   req.AmountMinorUnits,
		CurrencyCode:       req.CurrencyCode,
		PaymentMethodToken: req.PaymentMethodToken,
		JurisdictionCode:   req.JurisdictionCode,
		IdempotencyKey:     idempotencyKey(r, req.IdempotencyKey),
		CorrelationID:      pgstore.GetCorrelationID(r.Context()),
		CausationID:        req.CausationID,
		TraceID:            req.TraceID,
	}

	pi, err := h.paymentUC.CreateIntent(r.Context(), tenantID, brandID, in)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	policy := h.getPrivacyPolicy(r)
	writeJSON(w, http.StatusCreated, mapper.MapToPaymentResponse(pi, policy))
}

// GET /v1/payment-intents — list (filter by account_id and/or status).
func (h *HTTPHandler) ListIntents(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	accountID := r.URL.Query().Get("account_id")
	status := r.URL.Query().Get("status")
	cursor := r.URL.Query().Get("cursor")
	limit := parseIntParam(r.URL.Query().Get("page_size"), 50)

	var (
		intents    []paymentDomain.PaymentIntent
		nextCursor string
		err        error
	)
	if accountID != "" {
		intents, nextCursor, err = h.paymentUC.ListByAccount(r.Context(), tenantID, accountID, status, limit, cursor)
	} else {
		intents, nextCursor, err = h.paymentUC.ListByTenant(r.Context(), tenantID, status, limit, cursor)
	}
	if err != nil {
		h.handleDomainError(w, err)
		return
	}

	policy := h.getPrivacyPolicy(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"data":        mapper.MapToPaymentListResponse(intents, policy),
		"next_cursor": nextCursor,
	})
}

// GET /v1/payment-intents/dashboard
func (h *HTTPHandler) GetDashboard(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	dash, err := h.paymentUC.GetDashboard(r.Context(), tenantID)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mapper.MapToDashboardResponse(dash))
}

// GET /v1/payment-intents/{id}
func (h *HTTPHandler) GetIntent(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	pi, err := h.paymentUC.GetIntent(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	
	policy := h.getPrivacyPolicy(r)
	writeJSON(w, http.StatusOK, mapper.MapToPaymentResponse(pi, policy))
}

// POST /v1/payment-intents/{id}/authorise
func (h *HTTPHandler) AuthoriseIntent(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	pi, err := h.paymentUC.Authorise(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	
	policy := h.getPrivacyPolicy(r)
	writeJSON(w, http.StatusOK, mapper.MapToPaymentResponse(pi, policy))
}

// POST /v1/payment-intents/{id}/capture
func (h *HTTPHandler) CaptureIntent(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	pi, err := h.paymentUC.Capture(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	
	policy := h.getPrivacyPolicy(r)
	writeJSON(w, http.StatusOK, mapper.MapToPaymentResponse(pi, policy))
}

// POST /v1/payment-intents/{id}/void
func (h *HTTPHandler) VoidIntent(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	var req struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	pi, err := h.paymentUC.Void(r.Context(), tenantID, r.PathValue("id"), req.Reason)
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	
	policy := h.getPrivacyPolicy(r)
	writeJSON(w, http.StatusOK, mapper.MapToPaymentResponse(pi, policy))
}

// GET /v1/payment-intents/{id}/events
func (h *HTTPHandler) ListEvents(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	events, err := h.paymentUC.ListEvents(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": events})
}

// ═══════════════════════════════════════════════════════════════════════════
// REFUND HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

// POST /v1/payment-intents/{id}/refunds — refund a captured payment (idempotent).
func (h *HTTPHandler) CreateRefund(w http.ResponseWriter, r *http.Request) {
	h.createRefund(w, r, false)
}

// POST /v1/payment-intents/{id}/bill-refunds — billing-invoice sends a refund it
// approved (platform service only). The body's idempotency_key makes it safe to
// send again: the recorded outcome is answered.
func (h *HTTPHandler) CreateBillRefund(w http.ResponseWriter, r *http.Request) {
	h.createRefund(w, r, true)
}

func (h *HTTPHandler) createRefund(w http.ResponseWriter, r *http.Request, forBill bool) {
	tenantID := getTenantIDFromCtx(r.Context())

	var req struct {
		RefundAmountMinor int64  `json:"refund_amount_minor_units"`
		CurrencyCode      string `json:"currency_code"`
		ReasonCode        string `json:"reason_code"`
		ReasonDescription string `json:"reason_description"`
		IdempotencyKey    string `json:"idempotency_key"`
		InvoiceID         string `json:"invoice_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}
	if !forBill {
		req.InvoiceID = ""
	} else if req.InvoiceID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "invoice_id is required", false)
		return
	}

	rf, err := h.refundUC.CreateRefund(r.Context(), tenantID, refundUC.CreateInput{
		PaymentIntentID:   r.PathValue("id"),
		RefundAmountMinor: req.RefundAmountMinor,
		CurrencyCode:      req.CurrencyCode,
		ReasonCode:        req.ReasonCode,
		ReasonDescription: req.ReasonDescription,
		IdempotencyKey:    idempotencyKey(r, req.IdempotencyKey),
		CorrelationID:     pgstore.GetCorrelationID(r.Context()),
		BillInvoiceID:     req.InvoiceID,
	})
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, rf)
}

// GET /v1/payment-intents/{id}/refunds
func (h *HTTPHandler) ListRefunds(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	refunds, err := h.refundUC.ListByIntent(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": refunds})
}

// GET /v1/refunds/{id}
func (h *HTTPHandler) GetRefund(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	rf, err := h.refundUC.GetRefund(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rf)
}

// ═══════════════════════════════════════════════════════════════════════════
// SETTLEMENT HANDLERS
// ═══════════════════════════════════════════════════════════════════════════

// POST /v1/payment-intents/{id}/settlements — record a settlement (CAPTURED → SETTLED).
func (h *HTTPHandler) RecordSettlement(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())

	var req struct {
		ProviderName      string  `json:"provider_name"`
		SettlementBatchID string  `json:"settlement_batch_id"`
		SettlementFileRef string  `json:"settlement_file_ref"`
		GrossAmountMinor  int64   `json:"gross_amount_minor_units"`
		FeeAmountMinor    int64   `json:"fee_amount_minor_units"`
		CurrencyCode      string  `json:"currency_code"`
		SettledAt         *string `json:"settled_at"`
		// FX snapshot — required when currency_code differs from the intent's
		// currency (cross-currency settlement, ZN-ADR-011 §6).
		FXRateID        string  `json:"fx_rate_id"`
		FXRateSource    string  `json:"fx_rate_source"`
		FXRateValue     string  `json:"fx_rate_value"`
		FXRateTimestamp *string `json:"fx_rate_timestamp"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body: "+err.Error(), false)
		return
	}

	var settledAt *time.Time
	if req.SettledAt != nil && *req.SettledAt != "" {
		t, err := time.Parse(time.RFC3339, *req.SettledAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "settled_at must be RFC3339: "+err.Error(), false)
			return
		}
		settledAt = &t
	}

	var fxTS *time.Time
	if req.FXRateTimestamp != nil && *req.FXRateTimestamp != "" {
		t, err := time.Parse(time.RFC3339, *req.FXRateTimestamp)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "fx_rate_timestamp must be RFC3339: "+err.Error(), false)
			return
		}
		fxTS = &t
	}

	s, err := h.settlementUC.RecordSettlement(r.Context(), tenantID, settlementUC.RecordInput{
		PaymentIntentID:   r.PathValue("id"),
		ProviderName:      req.ProviderName,
		SettlementBatchID: req.SettlementBatchID,
		SettlementFileRef: req.SettlementFileRef,
		GrossAmountMinor:  req.GrossAmountMinor,
		FeeAmountMinor:    req.FeeAmountMinor,
		CurrencyCode:      req.CurrencyCode,
		SettledAt:         settledAt,
		CorrelationID:     pgstore.GetCorrelationID(r.Context()),
		FXRateID:          req.FXRateID,
		FXRateSource:      req.FXRateSource,
		FXRateValue:       req.FXRateValue,
		FXRateTimestamp:   fxTS,
	})
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, s)
}

// GET /v1/payment-intents/{id}/settlements
func (h *HTTPHandler) ListSettlements(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	settlements, err := h.settlementUC.ListByIntent(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": settlements})
}

// GET /v1/settlements/{id}
func (h *HTTPHandler) GetSettlement(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantIDFromCtx(r.Context())
	s, err := h.settlementUC.GetSettlement(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		h.handleDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s)
}

// ═══════════════════════════════════════════════════════════════════════════
// SHARED RESPONSE HELPERS
// ═══════════════════════════════════════════════════════════════════════════

// getPrivacyPolicy resolves jurisdictional rules for conditional field visibility.
// In a real implementation, this would look up the tenant's 'jurisdiction_code' 
// configuration or check the requester's token scopes.
func (h *HTTPHandler) getPrivacyPolicy(r *http.Request) mapper.PrivacyPolicy {
	// For demo: exclude sensitive references in 'EU' jurisdiction
	jurisdiction := r.Header.Get("X-Jurisdiction-Code")
	if jurisdiction == "EU" {
		return mapper.PrivacyPolicy{
			AllowPaymentToken:      false,
			AllowProviderReference: false,
		}
	}
	return mapper.PrivacyPolicy{
		AllowPaymentToken:      true,
		AllowProviderReference: true,
	}
}

// idempotencyKey prefers the Idempotency-Key header (platform-interface-control
// §2.4) and falls back to a body field for convenience.
func idempotencyKey(r *http.Request, bodyKey string) string {
	if hdr := r.Header.Get("Idempotency-Key"); hdr != "" {
		return hdr
	}
	return bodyKey
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, code, message string, retryable bool) {
	writeErrorEnvelope(w, "", status, code, message, retryable)
}

// writeErrorEnvelope emits the mandated platform error envelope (CLAUDE.md §9):
// {code, message, details, correlation_id, retryable}.
func writeErrorEnvelope(w http.ResponseWriter, correlationID string, status int, code, message string, retryable bool) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":           code,
		"message":        message,
		"details":        map[string]any{},
		"correlation_id": correlationID,
		"retryable":      retryable,
	})
}

// writeErrorReq is the request-aware error writer used by middleware: it fills
// correlation_id from the request context. retryable is derived from status.
func writeErrorReq(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	writeErrorEnvelope(w, getCorrelationIDFromCtx(r.Context()), status, code, message, status >= 500)
}

// handleDomainError maps domain errors to HTTP status codes and the standard
// error envelope (ai-build-contract API & Error Rules).
func (h *HTTPHandler) handleDomainError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, paymentDomain.ErrNotFound),
		errors.Is(err, refundDomain.ErrNotFound),
		errors.Is(err, settlementDomain.ErrNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", err.Error(), false)

	case errors.Is(err, paymentDomain.ErrIllegalTransition),
		errors.Is(err, refundDomain.ErrIllegalTransition),
		errors.Is(err, paymentDomain.ErrImmutable):
		writeError(w, http.StatusConflict, "STATE_CONFLICT", err.Error(), false)

	case errors.Is(err, refundDomain.ErrBillPayment):
		writeError(w, http.StatusConflict, "REFUND_FROM_BILL", err.Error(), false)

	case errors.Is(err, refundDomain.ErrNotThisBill):
		writeError(w, http.StatusConflict, "STATE_CONFLICT", err.Error(), false)

	case errors.Is(err, refundDomain.ErrRefundInProgress):
		writeError(w, http.StatusConflict, "REFUND_IN_PROGRESS", err.Error(), true)

	case errors.Is(err, pgstore.ErrConcurrencyConflict):
		writeError(w, http.StatusConflict, "CONCURRENCY_CONFLICT", err.Error(), true)

	case errors.Is(err, paymentDomain.ErrCurrencyMismatch),
		errors.Is(err, paymentDomain.ErrAmountExceeds),
		errors.Is(err, settlementDomain.ErrNetMismatch),
		errors.Is(err, settlementDomain.ErrFXRateRequired):
		writeError(w, http.StatusUnprocessableEntity, "UNPROCESSABLE", err.Error(), false)

	case errors.Is(err, provider.ErrGatewayNotConfigured):
		writeError(w, http.StatusServiceUnavailable, "PAYMENT_GATEWAY_NOT_CONFIGURED", err.Error(), false)

	case errors.Is(err, provider.ErrProviderUnavailable):
		writeError(w, http.StatusBadGateway, "PROVIDER_TIMEOUT", err.Error(), true)

	case errors.Is(err, paymentDomain.ErrMissingTenantID),
		errors.Is(err, paymentDomain.ErrMissingAccount),
		errors.Is(err, paymentDomain.ErrMissingCustomer),
		errors.Is(err, paymentDomain.ErrMissingIdempotacy),
		errors.Is(err, paymentDomain.ErrInvalidRail),
		errors.Is(err, paymentDomain.ErrMissingProvider),
		errors.Is(err, paymentDomain.ErrMissingCurrency),
		errors.Is(err, paymentDomain.ErrNonPositiveAmount),
		errors.Is(err, refundDomain.ErrMissingIntent),
		errors.Is(err, refundDomain.ErrMissingReason),
		errors.Is(err, refundDomain.ErrMissingIdempotacy),
		errors.Is(err, refundDomain.ErrNonPositiveAmount),
		errors.Is(err, settlementDomain.ErrMissingIntent),
		errors.Is(err, settlementDomain.ErrMissingProvider),
		errors.Is(err, settlementDomain.ErrMissingCurrency),
		errors.Is(err, settlementDomain.ErrNegativeAmount):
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
