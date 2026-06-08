package http

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	accountUC "zoikonex/customer-account/internal/usecase/account"
	customerUC "zoikonex/customer-account/internal/usecase/customer"
	partyUC "zoikonex/customer-account/internal/usecase/party"
)

type HTTPHandler struct {
	logger      *slog.Logger
	partyUC     partyUC.PartyUsecase
	customerUC  customerUC.CustomerUsecase
	accountUC   accountUC.AccountUsecase
}

func NewHTTPHandler(
	logger *slog.Logger,
	partyUC partyUC.PartyUsecase,
	customerUC customerUC.CustomerUsecase,
	accountUC accountUC.AccountUsecase,
) *HTTPHandler {
	return &HTTPHandler{
		logger:     logger,
		partyUC:    partyUC,
		customerUC: customerUC,
		accountUC:  accountUC,
	}
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

func (h *HTTPHandler) respondJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if data != nil {
		_ = json.NewEncoder(w).Encode(data)
	}
}

func (h *HTTPHandler) respondError(w http.ResponseWriter, status int, code, msg string) {
	var correlationID string
	if crw, ok := w.(interface{ Context() context.Context }); ok {
		correlationID = GetCorrelationID(crw.Context())
	}
	retryable := code == "INTERNAL_ERROR" || code == "PROVIDER_TIMEOUT"
	h.respondJSON(w, status, map[string]any{
		"code": code, "message": msg, "details": map[string]any{},
		"correlation_id": correlationID, "retryable": retryable,
	})
}

// ─── Party Handlers ───────────────────────────────────────────────────────────

type createPartyRequest struct {
	PartyType  string `json:"party_type"`
	FirstName  string `json:"first_name"`
	MiddleName string `json:"middle_name"`
	LastName   string `json:"last_name"`
	LegalName  string `json:"legal_name"`
}

func (h *HTTPHandler) CreateParty(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	brandID := GetBrandID(r.Context())
	correlationID := GetCorrelationID(r.Context())

	var req createPartyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	if req.PartyType == "" {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "party_type is required.")
		return
	}
	if req.LegalName == "" && (req.FirstName == "" || req.LastName == "") {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Provide legal_name or both first_name and last_name.")
		return
	}

	partyID := newUUID()
	p, err := h.partyUC.CreateParty(r.Context(), partyID, tenantID, brandID,
		req.PartyType, req.FirstName, req.MiddleName, req.LastName, req.LegalName,
		nil, "", correlationID)
	if err != nil {
		h.logger.Error("CreateParty failed", slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Party creation failed: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, map[string]any{
		"party_id":   p.PartyID,
		"party_type": p.PartyType,
		"status":     p.Status,
		"created_at": p.CreatedAt.Format(time.RFC3339),
	})
}

func (h *HTTPHandler) GetParty(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	partyID := r.PathValue("id")
	if partyID == "" {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "party ID path parameter is required.")
		return
	}

	p, err := h.partyUC.GetParty(r.Context(), tenantID, partyID)
	if err != nil {
		h.respondError(w, http.StatusNotFound, "INVALID_INPUT", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"party_id":    p.PartyID,
		"tenant_id":   p.TenantID,
		"brand_id":    p.BrandID,
		"party_type":  p.PartyType,
		"first_name":  p.FirstName,
		"middle_name": p.MiddleName,
		"last_name":   p.LastName,
		"legal_name":  p.LegalName,
		"status":      p.Status,
		"created_at":  p.CreatedAt.Format(time.RFC3339),
		"updated_at":  p.UpdatedAt.Format(time.RFC3339),
	})
}

type updatePartyRequest struct {
	FirstName  string `json:"first_name"`
	MiddleName string `json:"middle_name"`
	LastName   string `json:"last_name"`
	LegalName  string `json:"legal_name"`
}

func (h *HTTPHandler) UpdateParty(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	partyID := r.PathValue("id")

	var req updatePartyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}

	p, err := h.partyUC.UpdateParty(r.Context(), tenantID, partyID, req.FirstName, req.MiddleName, req.LastName, req.LegalName)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"party_id":   p.PartyID,
		"updated_at": p.UpdatedAt.Format(time.RFC3339),
	})
}

// ─── Customer Handlers ────────────────────────────────────────────────────────

type createCustomerRequest struct {
	PartyID      string `json:"party_id"`
	CustomerType string `json:"customer_type"`
	Segment      string `json:"segment"`
}

func (h *HTTPHandler) CreateCustomer(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	brandID := GetBrandID(r.Context())
	correlationID := GetCorrelationID(r.Context())

	var req createCustomerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	if req.PartyID == "" || req.CustomerType == "" {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "party_id and customer_type are required.")
		return
	}

	customerID := newUUID()
	c, err := h.customerUC.CreateCustomer(r.Context(), customerID, req.PartyID, tenantID, brandID, req.CustomerType, req.Segment, "", correlationID)
	if err != nil {
		h.logger.Error("CreateCustomer failed", slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Customer creation failed: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, map[string]any{
		"customer_id":      c.CustomerID,
		"party_id":         c.PartyID,
		"customer_type":    c.CustomerType,
		"lifecycle_status": c.LifecycleStatus,
		"kyc_status":       c.KYCStatus,
		"created_at":       c.CreatedAt.Format(time.RFC3339),
	})
}

func (h *HTTPHandler) GetCustomer(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	customerID := r.PathValue("id")
	if customerID == "" {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "customer ID path parameter is required.")
		return
	}

	c, err := h.customerUC.GetCustomer(r.Context(), tenantID, customerID)
	if err != nil {
		h.respondError(w, http.StatusNotFound, "INVALID_INPUT", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"customer_id":      c.CustomerID,
		"party_id":         c.PartyID,
		"tenant_id":        c.TenantID,
		"brand_id":         c.BrandID,
		"customer_type":    c.CustomerType,
		"segment":          c.Segment,
		"risk_level":       c.RiskLevel,
		"lifecycle_status": c.LifecycleStatus,
		"kyc_status":       c.KYCStatus,
		"created_at":       c.CreatedAt.Format(time.RFC3339),
		"updated_at":       c.UpdatedAt.Format(time.RFC3339),
	})
}

type updateCustomerRequest struct {
	Action string `json:"action"` // SUBMIT_KYC | ACTIVATE | SUSPEND | TERMINATE
	Reason string `json:"reason"`
}

func (h *HTTPHandler) UpdateCustomer(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	customerID := r.PathValue("id")

	var req updateCustomerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}

	var err error
	switch req.Action {
	case "SUBMIT_KYC":
		err = h.customerUC.SubmitForKYC(r.Context(), tenantID, customerID)
	case "ACTIVATE":
		err = h.customerUC.ActivateCustomer(r.Context(), tenantID, customerID)
	case "SUSPEND":
		err = h.customerUC.SuspendCustomer(r.Context(), tenantID, customerID, req.Reason)
	case "TERMINATE":
		err = h.customerUC.TerminateCustomer(r.Context(), tenantID, customerID, req.Reason)
	default:
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", fmt.Sprintf("Unknown action: %s. Valid: SUBMIT_KYC, ACTIVATE, SUSPEND, TERMINATE.", req.Action))
		return
	}

	if err != nil {
		h.respondError(w, http.StatusUnprocessableEntity, "INVALID_INPUT", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"customer_id": customerID,
		"action":      req.Action,
		"updated_at":  time.Now().UTC().Format(time.RFC3339),
	})
}

// ─── Account Handlers ─────────────────────────────────────────────────────────

type createAccountRequest struct {
	CustomerID      string   `json:"customer_id"`
	AccountNumber   string   `json:"account_number"`
	AccountType     string   `json:"account_type"`
	CurrencyCode    string   `json:"currency_code"`
	CreditLimit     *float64 `json:"credit_limit"`
	ParentAccountID string   `json:"parent_account_id"`
}

func (h *HTTPHandler) CreateAccount(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	brandID := GetBrandID(r.Context())
	correlationID := GetCorrelationID(r.Context())

	var req createAccountRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	if req.CustomerID == "" || req.AccountNumber == "" || req.AccountType == "" {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "customer_id, account_number, and account_type are required.")
		return
	}
	if req.CurrencyCode == "" {
		req.CurrencyCode = "USD"
	}

	accountID := newUUID()
	a, err := h.accountUC.CreateAccount(r.Context(), accountID, req.CustomerID, tenantID, brandID,
		req.AccountNumber, req.AccountType, req.CurrencyCode, req.ParentAccountID, req.CreditLimit, "", correlationID)
	if err != nil {
		h.logger.Error("CreateAccount failed", slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Account creation failed: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, map[string]any{
		"account_id":     a.AccountID,
		"customer_id":    a.CustomerID,
		"account_number": a.AccountNumber,
		"account_type":   a.AccountType,
		"currency_code":  a.CurrencyCode,
		"account_status": a.AccountStatus,
		"created_at":     a.CreatedAt.Format(time.RFC3339),
	})
}

func (h *HTTPHandler) GetAccount(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	accountID := r.PathValue("id")
	if accountID == "" {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "account ID path parameter is required.")
		return
	}

	a, err := h.accountUC.GetAccount(r.Context(), tenantID, accountID)
	if err != nil {
		h.respondError(w, http.StatusNotFound, "INVALID_INPUT", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"account_id":       a.AccountID,
		"customer_id":      a.CustomerID,
		"tenant_id":        a.TenantID,
		"brand_id":         a.BrandID,
		"account_number":   a.AccountNumber,
		"account_type":     a.AccountType,
		"currency_code":    a.CurrencyCode,
		"account_status":   a.AccountStatus,
		"credit_limit":     a.CreditLimit,
		"parent_account_id": a.ParentAccountID,
		"created_at":       a.CreatedAt.Format(time.RFC3339),
		"updated_at":       a.UpdatedAt.Format(time.RFC3339),
	})
}

type updateAccountRequest struct {
	Action string `json:"action"` // ACTIVATE | SUSPEND | CLOSE
	Reason string `json:"reason"`
}

func (h *HTTPHandler) UpdateAccount(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	accountID := r.PathValue("id")

	var req updateAccountRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}

	var err error
	switch req.Action {
	case "ACTIVATE":
		err = h.accountUC.ActivateAccount(r.Context(), tenantID, accountID)
	case "SUSPEND":
		err = h.accountUC.SuspendAccount(r.Context(), tenantID, accountID, req.Reason)
	case "CLOSE":
		err = h.accountUC.CloseAccount(r.Context(), tenantID, accountID, req.Reason)
	default:
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", fmt.Sprintf("Unknown action: %s. Valid: ACTIVATE, SUSPEND, CLOSE.", req.Action))
		return
	}

	if err != nil {
		h.respondError(w, http.StatusUnprocessableEntity, "INVALID_INPUT", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"account_id": accountID,
		"action":     req.Action,
		"updated_at": time.Now().UTC().Format(time.RFC3339),
	})
}

func (h *HTTPHandler) ListCustomerAccounts(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	customerID := r.PathValue("id")
	if customerID == "" {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "customer ID path parameter is required.")
		return
	}

	accounts, err := h.accountUC.ListByCustomer(r.Context(), tenantID, customerID)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	result := make([]map[string]any, 0, len(accounts))
	for _, a := range accounts {
		result = append(result, map[string]any{
			"account_id":     a.AccountID,
			"account_number": a.AccountNumber,
			"account_type":   a.AccountType,
			"currency_code":  a.CurrencyCode,
			"account_status": a.AccountStatus,
		})
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"accounts": result})
}
