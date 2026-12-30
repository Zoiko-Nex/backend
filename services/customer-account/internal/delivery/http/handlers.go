package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"
	lpUC "zoikonex/customer-account/internal/usecase/lineprotection"
	scUC "zoikonex/customer-account/internal/usecase/safeconnections"
	searchUC "zoikonex/customer-account/internal/usecase/search"

	"zoikonex/customer-account/internal/delivery/http/mapper"
	"zoikonex/customer-account/internal/domain/party"
	accountUC "zoikonex/customer-account/internal/usecase/account"
	consentUC "zoikonex/customer-account/internal/usecase/consent"
	contactUC "zoikonex/customer-account/internal/usecase/contact"
	customerUC "zoikonex/customer-account/internal/usecase/customer"
	messageUC "zoikonex/customer-account/internal/usecase/message"
	partyUC "zoikonex/customer-account/internal/usecase/party"
	ticketUC "zoikonex/customer-account/internal/usecase/ticket"
)

// HTTPHandler identifies the REST gateway...

// defaultResidencyRegion mirrors the migration default. ZN-ADR-007: production
// must resolve residency from the tenant's configuration, not default it here.
const defaultResidencyRegion = "us-east-1"

// httpActor identifies the REST gateway when no end-user subject is propagated.
const httpActor = "customer-account-http"

type HTTPHandler struct {
	logger           *slog.Logger
	partyUC          partyUC.PartyUsecase
	customerUC       customerUC.CustomerUsecase
	accountUC        accountUC.AccountUsecase
	lineProtectionUC lpUC.Usecase
	safeConnections  *scUC.Usecase      // nil: the case routes answer 503
	contacts         *contactUC.Usecase // nil: the contact routes answer 503
	consents         *consentUC.Usecase
	messages         *messageUC.Usecase
	tickets          *ticketUC.Usecase
	identity         *contactUC.Identity // nil: the customer page answers 503
	search           *searchUC.Usecase   // nil: the search answers 503
}

// SetSafeConnections turns on the Safe Connections case routes.
func (h *HTTPHandler) SetSafeConnections(uc *scUC.Usecase) { h.safeConnections = uc }

func NewHTTPHandler(
	logger *slog.Logger,
	partyUC partyUC.PartyUsecase,
	customerUC customerUC.CustomerUsecase,
	accountUC accountUC.AccountUsecase,
	lineProtectionUC lpUC.Usecase,
) *HTTPHandler {
	return &HTTPHandler{
		logger:           logger,
		partyUC:          partyUC,
		customerUC:       customerUC,
		accountUC:        accountUC,
		lineProtectionUC: lineProtectionUC,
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
	retryable := code == "INTERNAL_ERROR" || code == "PROVIDER_TIMEOUT"
	h.respondJSON(w, status, map[string]any{
		"code": code, "message": msg, "details": map[string]any{},
		"retryable": retryable,
	})
}

// ─── Party Handlers ───────────────────────────────────────────────────────────

// createPartyRequest takes the name in plain text once and puts it in the vault
// (ZN-ADR-013). A vault token is not taken: a made-up one cannot be told from a
// real one, and the customer would have no name.
type createPartyRequest struct {
	PartyType string `json:"party_type"`
	party.Name
	DataResidencyRegion string `json:"data_residency_region"`
	JurisdictionCode    string `json:"jurisdiction_code"`
}

func (h *HTTPHandler) CreateParty(w http.ResponseWriter, r *http.Request) {
	var req createPartyRequest
	if !decodeBody(w, r, &req) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "The body is not valid JSON.")
		return
	}
	if req.DataResidencyRegion == "" {
		req.DataResidencyRegion = defaultResidencyRegion
	}
	p, err := h.partyUC.CreateParty(r.Context(), partyUC.CreatePartyInput{
		ID:                  newUUID(),
		TenantID:            GetTenantID(r.Context()),
		BrandID:             GetBrandID(r.Context()),
		PartyType:           req.PartyType,
		Name:                &req.Name,
		DataResidencyRegion: req.DataResidencyRegion,
		JurisdictionCode:    req.JurisdictionCode,
		CorrelationID:       GetCorrelationID(r.Context()),
		SourceSystem:        httpActor,
		CreatedBy:           actorOf(r.Context()),
	})
	if err != nil {
		h.partyError(w, err)
		return
	}
	h.respondJSON(w, http.StatusCreated, mapper.MapToPartyResponse(p))
}

func (h *HTTPHandler) partyError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, party.ErrInvalidName), errors.Is(err, party.ErrInvalidPartyType):
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, party.ErrNotFound):
		h.respondError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, party.ErrVersionConflict):
		h.respondError(w, http.StatusConflict, "CONFLICT", "It was changed meanwhile. Try again.")
	default:
		h.contactError(w, err) // the vault's answers
	}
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

	// ZN-ADR-013: respond with the vault reference only — never raw PII. Clients
	// resolve names/DOB by calling the PII vault with pii_token.
	h.respondJSON(w, http.StatusOK, mapper.MapToPartyResponse(p))
}

// UpdateParty changes the name.
func (h *HTTPHandler) UpdateParty(w http.ResponseWriter, r *http.Request) {
	var name party.Name
	if !decodeBody(w, r, &name) {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "The body is not valid JSON.")
		return
	}
	p, err := h.partyUC.Rename(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), name,
		GetCorrelationID(r.Context()), actorOf(r.Context()))
	if err != nil {
		h.partyError(w, err)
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

	c, err := h.customerUC.CreateCustomer(r.Context(), customerUC.CreateCustomerInput{
		ID:                  newUUID(),
		PartyID:             req.PartyID,
		TenantID:            tenantID,
		BrandID:             brandID,
		CustomerType:        req.CustomerType,
		Segment:             req.Segment,
		DataResidencyRegion: defaultResidencyRegion,
		CorrelationID:       correlationID,
		SourceSystem:        httpActor,
		CreatedBy:           httpActor,
	})
	if err != nil {
		h.logger.Error("CreateCustomer failed", slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Customer creation failed: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, mapper.MapToCustomerResponse(c))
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

	h.respondJSON(w, http.StatusOK, mapper.MapToCustomerResponse(c))
}

func (h *HTTPHandler) ListCustomers(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	customers, err := h.customerUC.ListCustomers(r.Context(), tenantID)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"customers": mapper.MapToCustomerList(customers),
		"total":     len(customers),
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

	causationID := GetCorrelationID(r.Context())
	var err error
	switch req.Action {
	case "SUBMIT_KYC":
		err = h.customerUC.SubmitForKYC(r.Context(), tenantID, customerID, causationID, httpActor)
	case "ACTIVATE":
		err = h.customerUC.ActivateCustomer(r.Context(), tenantID, customerID, "", causationID, httpActor)
	case "SUSPEND":
		err = h.customerUC.SuspendCustomer(r.Context(), tenantID, customerID, req.Reason, causationID, httpActor)
	case "TERMINATE":
		err = h.customerUC.TerminateCustomer(r.Context(), tenantID, customerID, req.Reason, "", causationID, httpActor)
	default:
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", fmt.Sprintf("Unknown action: %s. Valid: SUBMIT_KYC, ACTIVATE, SUSPEND, TERMINATE.", req.Action))
		return
	}

	switch {
	case errors.Is(err, customerUC.ErrKYCNotApproved):
		h.respondError(w, http.StatusConflict, "KYC_NOT_APPROVED", "The customer has no current approved KYC case; approve KYC before activating.")
		return
	case errors.Is(err, customerUC.ErrKYCCheckUnavailable):
		h.logger.ErrorContext(r.Context(), "activation KYC check failed", "error", err.Error())
		h.respondError(w, http.StatusServiceUnavailable, "KYC_CHECK_UNAVAILABLE", "KYC status could not be checked, so the customer was not activated. Try again later.")
		return
	case err != nil:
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

// createAccountRequest — ZN-ADR-011: credit limit is integer minor units +
// currency code, never a float.
type createAccountRequest struct {
	CustomerID              string `json:"customer_id"`
	AccountNumber           string `json:"account_number"`
	AccountType             string `json:"account_type"`
	CurrencyCode            string `json:"currency_code"`
	CreditLimitMinorUnits   int64  `json:"credit_limit_minor_units"`
	CreditLimitCurrencyCode string `json:"credit_limit_currency_code"`
	ParentAccountID         string `json:"parent_account_id"`
	// Optional. When omitted the account inherits the jurisdiction and region
	// recorded on the customer's party.
	JurisdictionCode    string `json:"jurisdiction_code"`
	DataResidencyRegion string `json:"data_residency_region"`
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
	creditCurrency := req.CreditLimitCurrencyCode
	if creditCurrency == "" {
		creditCurrency = req.CurrencyCode
	}

	a, err := h.accountUC.CreateAccount(r.Context(), accountUC.CreateAccountInput{
		ID:                      newUUID(),
		CustomerID:              req.CustomerID,
		TenantID:                tenantID,
		BrandID:                 brandID,
		AccountNumber:           req.AccountNumber,
		AccountType:             req.AccountType,
		CurrencyCode:            req.CurrencyCode,
		ParentAccountID:         req.ParentAccountID,
		CreditLimitMinorUnits:   req.CreditLimitMinorUnits,
		CreditLimitCurrencyCode: creditCurrency,
		DataResidencyRegion:     req.DataResidencyRegion,
		JurisdictionCode:        req.JurisdictionCode,
		CorrelationID:           correlationID,
		SourceSystem:            httpActor,
		CreatedBy:               httpActor,
	})
	switch {
	case errors.Is(err, accountUC.ErrJurisdictionRequired):
		h.respondError(w, http.StatusUnprocessableEntity, "JURISDICTION_REQUIRED", err.Error())
		return
	case errors.Is(err, accountUC.ErrCustomerNotFound):
		h.respondError(w, http.StatusNotFound, "CUSTOMER_NOT_FOUND", "customer not found")
		return
	}
	if err != nil {
		h.logger.Error("CreateAccount failed", slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Account creation failed: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, mapper.MapToAccountResponse(a))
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

	h.respondJSON(w, http.StatusOK, mapper.MapToAccountResponse(a))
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

	causationID := GetCorrelationID(r.Context())
	var err error
	switch req.Action {
	case "ACTIVATE":
		err = h.accountUC.ActivateAccount(r.Context(), tenantID, accountID, causationID, httpActor)
	case "SUSPEND":
		err = h.accountUC.SuspendAccount(r.Context(), tenantID, accountID, req.Reason, causationID, httpActor)
	case "CLOSE":
		err = h.accountUC.CloseAccount(r.Context(), tenantID, accountID, req.Reason, "", causationID, httpActor)
	default:
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", fmt.Sprintf("Unknown action: %s. Valid: ACTIVATE, SUSPEND, CLOSE.", req.Action))
		return
	}

	if errors.Is(err, accountUC.ErrAccountLocked) {
		h.respondError(w, http.StatusConflict, "ACCOUNT_LOCKED", err.Error())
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

	h.respondJSON(w, http.StatusOK, map[string]any{"accounts": mapper.MapToAccountList(accounts)})
}

func (h *HTTPHandler) EraseCustomer(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	customerID := r.PathValue("id")
	if customerID == "" {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "customer ID path parameter is required.")
		return
	}

	var req struct {
		ErasureKeyID string `json:"erasure_key_id"`
		EvidenceID   string `json:"evidence_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	causationID := GetCorrelationID(r.Context())
	err := h.customerUC.EraseCustomer(r.Context(), tenantID, customerID, req.ErasureKeyID, req.EvidenceID, causationID, actorOf(r.Context()))
	if err != nil {
		h.contactError(w, err)
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"customer_id": customerID,
		"status":      "ERASED",
		"updated_at":  time.Now().UTC().Format(time.RFC3339),
	})
}
