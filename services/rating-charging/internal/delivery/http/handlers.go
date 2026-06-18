package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/usecase/rating"
)

type HTTPHandler struct {
	logger  *slog.Logger
	usecase rating.RatingUsecase
}

func NewHTTPHandler(logger *slog.Logger, usecase rating.RatingUsecase) *HTTPHandler {
	return &HTTPHandler{
		logger:  logger,
		usecase: usecase,
	}
}

// POST /v1/balance-accounts
func (h *HTTPHandler) CreateBalanceAccount(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req struct {
		BrandID        string `json:"brand_id"`
		SubscriberID   string `json:"subscriber_id"`
		AccountID      string `json:"account_id"`
		CustomerID     string `json:"customer_id"`
		CurrencyCode   string `json:"currency_code"`
		InitialBalance int64  `json:"initial_balance"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Invalid body: "+err.Error())
		return
	}

	ba, err := h.usecase.CreateBalanceAccount(r.Context(), tenantID, req.BrandID, req.SubscriberID, req.AccountID, req.CustomerID, req.CurrencyCode, req.InitialBalance)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, ba)
}

// POST /v1/prepaid/reserve
func (h *HTTPHandler) ReservePrepaid(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	corrID := GetCorrelationID(r.Context())

	var req struct {
		SubscriberID   string `json:"subscriber_id"`
		IdempotencyKey string `json:"idempotency_key"`
		CurrencyCode   string `json:"currency_code"`
		Amount         int64  `json:"amount"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Invalid body: "+err.Error())
		return
	}

	// Extract traceID from W3C traceparent or B3 header; fall back to corrID.
	traceID := r.Header.Get("traceparent")
	if traceID == "" {
		traceID = r.Header.Get("X-B3-TraceId")
	}
	if traceID == "" {
		traceID = corrID
	}

	res, err := h.usecase.ReservePrepaid(r.Context(), tenantID, req.SubscriberID, req.IdempotencyKey, req.CurrencyCode, req.Amount, corrID, corrID, traceID)
	if err != nil {
		writeError(w, r, http.StatusUnprocessableEntity, "RESERVATION_FAILED", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, res)
}

// POST /v1/prepaid/debit
func (h *HTTPHandler) DebitPrepaid(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	corrID := GetCorrelationID(r.Context())

	var req struct {
		ReservationID string `json:"reservation_id"`
		Amount        int64  `json:"amount"`
		EvidenceID    string `json:"evidence_id"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Invalid body: "+err.Error())
		return
	}

	evidenceID := req.EvidenceID
	if evidenceID == "" {
		evidenceID = uuid.NewString()
	}

	err := h.usecase.DebitPrepaid(r.Context(), tenantID, req.ReservationID, req.Amount, evidenceID, corrID, corrID)
	if err != nil {
		writeError(w, r, http.StatusUnprocessableEntity, "DEBIT_FAILED", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "DEBITED"})
}

// POST /v1/postpaid/rate
func (h *HTTPHandler) RatePostpaid(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	corrID := GetCorrelationID(r.Context())

	var req struct {
		BrandID           string    `json:"brand_id"`
		NormalisedUsageID string    `json:"normalised_usage_id"`
		RawRecordID       string    `json:"raw_record_id"`
		SubscriberID      string    `json:"subscriber_id"`
		AccountID         string    `json:"account_id"`
		CustomerID        string    `json:"customer_id"`
		ProductID         string    `json:"product_id"`
		CatalogVersionID  string    `json:"catalog_version_id"`
		CurrencyCode      string    `json:"currency_code"`
		UsageType         string    `json:"usage_type"`
		Quantity          string    `json:"quantity"`
		QuantityUnit      string    `json:"quantity_unit"`
		AmountMinorUnits  int64     `json:"amount_minor_units"`
		UsageOccurredAt   time.Time `json:"usage_occurred_at"`
		BillCycleID       string    `json:"bill_cycle_id"`
		EvidenceID        string    `json:"evidence_id"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Invalid body: "+err.Error())
		return
	}

	evidenceID := req.EvidenceID
	if evidenceID == "" {
		evidenceID = uuid.NewString()
	}

	in := &rating.RatePostpaidInput{
		TenantID:            tenantID,
		BrandID:             req.BrandID,
		NormalisedUsageID:   req.NormalisedUsageID,
		RawRecordID:         req.RawRecordID,
		SubscriberID:        req.SubscriberID,
		AccountID:           req.AccountID,
		CustomerID:          req.CustomerID,
		ProductID:           req.ProductID,
		CatalogVersionID:    req.CatalogVersionID,
		CurrencyCode:        req.CurrencyCode,
		UsageType:           req.UsageType,
		Quantity:            req.Quantity,
		QuantityUnit:        req.QuantityUnit,
		AmountMinorUnits:    req.AmountMinorUnits,
		UsageOccurredAt:     req.UsageOccurredAt,
		BillCycleID:         req.BillCycleID,
		EvidenceID:          evidenceID,
		CausationID:         corrID,
		CorrelationID:       corrID,
		TraceID:             corrID,
	}

	if in.UsageOccurredAt.IsZero() {
		in.UsageOccurredAt = time.Now().UTC()
	}

	rc, err := h.usecase.RatePostpaidUsage(r.Context(), in)
	if err != nil {
		writeError(w, r, http.StatusUnprocessableEntity, "RATING_FAILED", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, rc)
}

// POST /dev/token (Dev mode only)
func (h *HTTPHandler) GenerateDevToken(verifier *JWTVerifier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if verifier.jwksURL != "" {
			writeError(w, r, http.StatusForbidden, "FORBIDDEN", "Dev token only available in local dev mode.")
			return
		}

		var req struct {
			TenantID string   `json:"tenant_id"`
			BrandID  string   `json:"brand_id"`
			Scopes   []string `json:"scopes"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			req.TenantID = "00000000-0000-0000-0000-000000000001"
			req.BrandID = "00000000-0000-0000-0000-000000000001"
			req.Scopes = []string{"scope_rating_admin", "scope_platform_admin"}
		}

		claims := JWTClaims{
			Iss:      "zoiko-dev-issuer",
			Sub:      "dev-user",
			Exp:      time.Now().Add(1 * time.Hour).Unix(),
			TenantID: req.TenantID,
			BrandID:  req.BrandID,
			Groups:   req.Scopes,
		}

		token, err := verifier.SignToken(claims)
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, "SIGN_FAILED", err.Error())
			return
		}

		writeJSON(w, http.StatusOK, map[string]string{"token": token})
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// writeError writes a standard ZoikoNex error envelope that matches the
// respondMiddlewareError shape: {code, message, details, correlation_id, retryable}.
func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":           code,
		"message":        message,
		"details":        map[string]any{},
		"correlation_id": GetCorrelationID(r.Context()),
		"retryable":      code == "INTERNAL_ERROR",
	})
}
