package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/zoiko/zoikonex/services/rating-charging/internal/delivery/http/dto"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/delivery/http/mapper"
	ratingUC "github.com/zoiko/zoikonex/services/rating-charging/internal/usecase/rating"
)

type HTTPHandler struct {
	logger  *slog.Logger
	usecase ratingUC.RatingUsecase
}

func NewHTTPHandler(logger *slog.Logger, usecase ratingUC.RatingUsecase) *HTTPHandler {
	return &HTTPHandler{
		logger:  logger,
		usecase: usecase,
	}
}

// CreateBalanceAccount handles POST /v1/balance-accounts
func (h *HTTPHandler) CreateBalanceAccount(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantID(r.Context())

	var req struct {
		BrandID        string `json:"brand_id"`
		SubscriberID   string `json:"subscriber_id"`
		AccountID      string `json:"account_id"`
		CustomerID     string `json:"customer_id"`
		CurrencyCode   string `json:"currency_code"`
		InitialBalance int64  `json:"initial_balance"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Invalid body.")
		return
	}

	ba, err := h.usecase.CreateBalanceAccount(r.Context(), tenantID, req.BrandID, req.SubscriberID, req.AccountID, req.CustomerID, req.CurrencyCode, req.InitialBalance)
	if err != nil {
		if errors.Is(err, ratingUC.ErrInvalidInput) {
			h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
			return
		}
		h.respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to create balance account.")
		return
	}

	h.respondJSON(w, http.StatusCreated, mapper.ToBalanceAccountResponse(ba))
}

// ReservePrepaid handles POST /v1/prepaid/reserve
func (h *HTTPHandler) ReservePrepaid(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantID(r.Context())
	corrID := getCorrelationID(r.Context())

	var req struct {
		SubscriberID   string `json:"subscriber_id"`
		IdempotencyKey string `json:"idempotency_key"`
		CurrencyCode   string `json:"currency_code"`
		Amount         int64  `json:"amount"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Invalid body.")
		return
	}

	res, err := h.usecase.ReservePrepaid(r.Context(), tenantID, req.SubscriberID, req.IdempotencyKey, req.CurrencyCode, req.Amount, corrID, corrID, corrID)
	if err != nil {
		h.respondError(w, r, http.StatusBadRequest, "RESERVATION_FAILED", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, mapper.ToOCSReservationResponse(res, corrID))
}

// DebitPrepaid handles POST /v1/prepaid/debit
func (h *HTTPHandler) DebitPrepaid(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantID(r.Context())
	corrID := getCorrelationID(r.Context())

	var req struct {
		ReservationID string `json:"reservation_id"`
		Amount        int64  `json:"amount"`
		EvidenceID    string `json:"evidence_id"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Invalid body.")
		return
	}

	err := h.usecase.DebitPrepaid(r.Context(), tenantID, req.ReservationID, req.Amount, req.EvidenceID, corrID, corrID)
	if err != nil {
		h.respondError(w, r, http.StatusBadRequest, "DEBIT_FAILED", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]string{"status": "DEBITED"})
}

// RatePostpaid handles POST /v1/postpaid/rate
func (h *HTTPHandler) RatePostpaid(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantID(r.Context())
	corrID := getCorrelationID(r.Context())

	var req struct {
		BrandID           string    `json:"brand_id"`
		NormalisedUsageID string    `json:"normalised_usage_id"`
		RawRecordID       string    `json:"raw_record_id"`
		SubscriberID      string    `json:"subscriber_id"`
		AccountID         string    `json:"account_id"`
		CustomerID        string    `json:"customer_id"`
		ProductID         string    `json:"product_id"`
		CatalogVersionID  string    `json:"catalog_version_id"`
		BillCycleID       string    `json:"bill_cycle_id"`
		CurrencyCode      string    `json:"currency_code"`
		UsageType         string    `json:"usage_type"`
		Quantity          string    `json:"quantity"`
		QuantityUnit      string    `json:"quantity_unit"`
		UsageOccurredAt   time.Time `json:"usage_occurred_at"`
		EvidenceID        string    `json:"evidence_id"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Invalid body.")
		return
	}

	in := &ratingUC.RatePostpaidInput{
		TenantID:            tenantID,
		BrandID:             req.BrandID,
		NormalisedUsageID:   req.NormalisedUsageID,
		RawRecordID:         req.RawRecordID,
		SubscriberID:        req.SubscriberID,
		AccountID:           req.AccountID,
		CustomerID:          req.CustomerID,
		ProductID:           req.ProductID,
		CatalogVersionID:    req.CatalogVersionID,
		BillCycleID:         req.BillCycleID,
		CurrencyCode:        req.CurrencyCode,
		UsageType:           req.UsageType,
		Quantity:            req.Quantity,
		QuantityUnit:        req.QuantityUnit,
		UsageOccurredAt:     req.UsageOccurredAt,
		EvidenceID:          req.EvidenceID,
		CausationID:         corrID,
		CorrelationID:       corrID,
		TraceID:             corrID,
	}

	rc, err := h.usecase.RatePostpaidUsage(r.Context(), in)
	switch {
	case errors.Is(err, ratingUC.ErrNotFound):
		h.respondError(w, r, http.StatusNotFound, "NOT_FOUND", err.Error())
		return
	case errors.Is(err, ratingUC.ErrNoPriceRule), errors.Is(err, ratingUC.ErrUnitMismatch), errors.Is(err, ratingUC.ErrUnpriceable):
		h.respondError(w, r, http.StatusUnprocessableEntity, "UNPRICEABLE_USAGE", err.Error())
		return
	case errors.Is(err, ratingUC.ErrInvalidQuantity), errors.Is(err, ratingUC.ErrAmountOverflow), errors.Is(err, ratingUC.ErrMissingUsageTime):
		h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		return
	case errors.Is(err, ratingUC.ErrLookupForbidden):
		h.respondError(w, r, http.StatusForbidden, "LOOKUP_FORBIDDEN", err.Error())
		return
	case errors.Is(err, ratingUC.ErrLookupUnavailable):
		h.respondError(w, r, http.StatusServiceUnavailable, "LOOKUP_UNAVAILABLE", err.Error())
		return
	case err != nil:
		h.respondError(w, r, http.StatusInternalServerError, "RATING_FAILED", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, mapper.ToRatedChargeResponse(rc))
}

func (h *HTTPHandler) respondJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		h.logger.Error("Failed to encode JSON", slog.String("error", err.Error()))
	}
}

func (h *HTTPHandler) respondError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	h.respondJSON(w, status, dto.ErrorResponse{
		Code:     code,
		Message:  msg,
		TraceRef: getCorrelationID(r.Context()),
	})
}

// GetBalanceAccount handles GET /v1/balance-accounts/{subscriberID}.
//
// The prepaid balance is keyed by subscriber, not by an account id an operator
// would have to look up first — this is the identifier an OCS caller already
// holds.
func (h *HTTPHandler) GetBalanceAccount(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantID(r.Context())

	ba, err := h.usecase.GetBalanceAccount(r.Context(), tenantID, r.PathValue("subscriberID"))
	if err != nil {
		if errors.Is(err, ratingUC.ErrInvalidInput) {
			h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
			return
		}
		h.respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to fetch balance account.")
		return
	}
	if ba == nil {
		h.respondError(w, r, http.StatusNotFound, "NOT_FOUND", "No balance account for this subscriber.")
		return
	}

	h.respondJSON(w, http.StatusOK, mapper.ToBalanceAccountResponse(ba))
}

// GetReservation handles GET /v1/prepaid/reservations/{id}.
func (h *HTTPHandler) GetReservation(w http.ResponseWriter, r *http.Request) {
	tenantID := getTenantID(r.Context())

	res, err := h.usecase.GetReservation(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, ratingUC.ErrInvalidInput) {
			h.respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
			return
		}
		h.respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to fetch reservation.")
		return
	}
	if res == nil {
		h.respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Reservation not found.")
		return
	}

	h.respondJSON(w, http.StatusOK, mapper.ToOCSReservationResponse(res, getCorrelationID(r.Context())))
}
