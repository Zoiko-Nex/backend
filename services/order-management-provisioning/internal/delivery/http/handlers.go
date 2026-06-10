package http

import (
	"encoding/json"
	"net/http"
	"strconv"

	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

type HTTPHandler struct {
	orderUC ucorder.OrderUsecase
	provUC  ucprov.ProvisioningUsecase
}

func NewHTTPHandler(orderUC ucorder.OrderUsecase, provUC ucprov.ProvisioningUsecase) *HTTPHandler {
	return &HTTPHandler{orderUC: orderUC, provUC: provUC}
}

// ─── Orders ───────────────────────────────────────────────────────────────────

func (h *HTTPHandler) CreateOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SubscriberID     string `json:"subscriber_id"`
		OrderType        string `json:"order_type"`
		CatalogVersionID string `json:"catalog_version_id"`
		PolicyVersionID  string `json:"policy_version_id"`
		JurisdictionCode string `json:"jurisdiction_code"`
		CountryCode      string `json:"country_code"`
		CurrencyCode     string `json:"currency_code"`
		TraceID          string `json:"trace_id"`
		AccountID        string `json:"account_id"`
		CustomerID       string `json:"customer_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	tenantID := GetTenantID(r.Context())
	brandID := GetBrandID(r.Context())
	correlationID := GetCorrelationID(r.Context())

	o, err := h.orderUC.CreateOrder(r.Context(),
		"", tenantID, brandID, req.CustomerID, req.AccountID, req.SubscriberID,
		req.OrderType, req.CatalogVersionID, req.PolicyVersionID, req.JurisdictionCode,
		req.CountryCode, req.CurrencyCode, correlationID, req.TraceID,
	)
	if err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION", err.Error())
		return
	}
	respondJSON(w, http.StatusCreated, o)
}

func (h *HTTPHandler) GetOrder(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("id")
	tenantID := GetTenantID(r.Context())
	o, err := h.orderUC.GetOrder(r.Context(), tenantID, orderID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if o == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Order not found.")
		return
	}
	respondJSON(w, http.StatusOK, o)
}

func (h *HTTPHandler) ListOrdersByAccount(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	accountID := r.PathValue("id")
	limit, offset := parsePagination(r)
	orders, err := h.orderUC.ListOrdersByAccount(r.Context(), tenantID, accountID, limit, offset)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"items": orders})
}

func (h *HTTPHandler) ListOrdersByCustomer(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	customerID := r.PathValue("id")
	limit, offset := parsePagination(r)
	orders, err := h.orderUC.ListOrdersByCustomer(r.Context(), tenantID, customerID, limit, offset)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"items": orders})
}

func (h *HTTPHandler) UpdateOrder(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("id")
	tenantID := GetTenantID(r.Context())
	var req struct {
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	var err error
	switch req.Action {
	case "VALIDATE":
		err = h.orderUC.ValidateOrder(r.Context(), tenantID, orderID)
	case "CONFIRM":
		err = h.orderUC.ConfirmOrder(r.Context(), tenantID, orderID)
	case "START_PROVISIONING":
		err = h.orderUC.StartProvisioning(r.Context(), tenantID, orderID)
	case "COMPLETE":
		err = h.orderUC.CompleteOrder(r.Context(), tenantID, orderID)
	case "ACTIVATE":
		err = h.orderUC.ActivateOrder(r.Context(), tenantID, orderID)
	case "FAIL":
		err = h.orderUC.FailOrder(r.Context(), tenantID, orderID, req.Reason)
	case "CANCEL":
		err = h.orderUC.CancelOrder(r.Context(), tenantID, orderID, req.Reason)
	default:
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Unknown action.")
		return
	}
	if err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION", err.Error())
		return
	}
	o, err := h.orderUC.GetOrder(r.Context(), tenantID, orderID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, o)
}

func (h *HTTPHandler) AddOrderItem(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("id")
	correlationID := GetCorrelationID(r.Context())
	var req struct {
		ProductID        string `json:"product_id"`
		OfferID          string `json:"offer_id"`
		CatalogVersionID string `json:"catalog_version_id"`
		Quantity         int    `json:"quantity"`
		AmountMinorUnits int64  `json:"amount_minor_units"`
		CurrencyCode     string `json:"currency_code"`
		TraceID          string `json:"trace_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	item, err := h.orderUC.AddOrderItem(r.Context(),
		"", orderID, req.ProductID, req.OfferID, req.CatalogVersionID,
		req.CurrencyCode, correlationID, req.TraceID,
		req.Quantity, req.AmountMinorUnits,
	)
	if err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION", err.Error())
		return
	}
	respondJSON(w, http.StatusCreated, item)
}

func (h *HTTPHandler) ListOrderItems(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("id")
	items, err := h.orderUC.ListOrderItems(r.Context(), orderID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"items": items})
}

// ─── Provisioning ─────────────────────────────────────────────────────────────

func (h *HTTPHandler) CreateProvisioning(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	brandID := GetBrandID(r.Context())
	correlationID := GetCorrelationID(r.Context())
	var req struct {
		OrderID          string `json:"order_id"`
		CustomerID       string `json:"customer_id"`
		AccountID        string `json:"account_id"`
		SubscriberID     string `json:"subscriber_id"`
		ProductID        string `json:"product_id"`
		NetworkIdentity  string `json:"network_identity"`
		ServiceType      string `json:"service_type"`
		JurisdictionCode string `json:"jurisdiction_code"`
		TraceID          string `json:"trace_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	p, err := h.provUC.CreateProvisioningRecord(r.Context(),
		"", req.OrderID, tenantID, brandID, req.CustomerID, req.AccountID, req.SubscriberID,
		req.ProductID, req.NetworkIdentity, req.ServiceType, req.JurisdictionCode,
		correlationID, req.TraceID,
	)
	if err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION", err.Error())
		return
	}
	respondJSON(w, http.StatusCreated, p)
}

func (h *HTTPHandler) GetProvisioning(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	id := r.PathValue("id")
	p, err := h.provUC.GetProvisioningRecord(r.Context(), tenantID, id)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if p == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Provisioning record not found.")
		return
	}
	respondJSON(w, http.StatusOK, p)
}

func (h *HTTPHandler) UpdateProvisioning(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	id := r.PathValue("id")
	var req struct {
		Action          string `json:"action"`
		ProviderRef     string `json:"provider_ref"`
		NetworkIdentity string `json:"network_identity"`
		Reason          string `json:"reason"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	var err error
	switch req.Action {
	case "START":
		err = h.provUC.StartProvisioning(r.Context(), tenantID, id)
	case "ACTIVATE":
		err = h.provUC.ActivateProvisioning(r.Context(), tenantID, id, req.ProviderRef, req.NetworkIdentity)
	case "SUSPEND":
		err = h.provUC.SuspendProvisioning(r.Context(), tenantID, id, req.Reason)
	case "REACTIVATE":
		err = h.provUC.ReactivateProvisioning(r.Context(), tenantID, id)
	case "DEACTIVATE":
		err = h.provUC.DeactivateProvisioning(r.Context(), tenantID, id, req.Reason)
	case "FAIL":
		err = h.provUC.FailProvisioning(r.Context(), tenantID, id, req.Reason)
	default:
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Unknown action.")
		return
	}
	if err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION", err.Error())
		return
	}
	p, err := h.provUC.GetProvisioningRecord(r.Context(), tenantID, id)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, p)
}

// ─── SIMs ─────────────────────────────────────────────────────────────────────

func (h *HTTPHandler) AddSIM(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	brandID := GetBrandID(r.Context())
	correlationID := GetCorrelationID(r.Context())
	var req struct {
		ICCID            string `json:"iccid"`
		EID              string `json:"eid"`
		IMSI             string `json:"imsi"`
		MSISDN           string `json:"msisdn"`
		SIMType          string `json:"sim_type"`
		JurisdictionCode string `json:"jurisdiction_code"`
		TraceID          string `json:"trace_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	s, err := h.provUC.AddSIMToInventory(r.Context(),
		"", tenantID, brandID, req.ICCID, req.EID, req.IMSI, req.MSISDN, req.SIMType,
		req.JurisdictionCode, correlationID, req.TraceID,
	)
	if err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION", err.Error())
		return
	}
	respondJSON(w, http.StatusCreated, s)
}

func (h *HTTPHandler) GetSIM(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	id := r.PathValue("id")
	s, err := h.provUC.GetSIM(r.Context(), tenantID, id)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if s == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "SIM not found.")
		return
	}
	respondJSON(w, http.StatusOK, s)
}

func (h *HTTPHandler) UpdateSIM(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	id := r.PathValue("id")
	var req struct {
		Action       string `json:"action"`
		CustomerID   string `json:"customer_id"`
		AccountID    string `json:"account_id"`
		SubscriberID string `json:"subscriber_id"`
		OrderID      string `json:"order_id"`
		MSISDN       string `json:"msisdn"`
		Reason       string `json:"reason"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	var err error
	switch req.Action {
	case "ASSIGN":
		err = h.provUC.AssignSIM(r.Context(), tenantID, id, req.CustomerID, req.AccountID, req.SubscriberID, req.OrderID)
	case "ACTIVATE":
		err = h.provUC.ActivateSIM(r.Context(), tenantID, id, req.MSISDN)
	case "SUSPEND":
		err = h.provUC.SuspendSIM(r.Context(), tenantID, id, req.Reason)
	case "REACTIVATE":
		err = h.provUC.ReactivateSIM(r.Context(), tenantID, id)
	case "TERMINATE":
		err = h.provUC.TerminateSIM(r.Context(), tenantID, id, req.Reason)
	case "REPLACE":
		err = h.provUC.ReplaceSIM(r.Context(), tenantID, id, req.Reason)
	default:
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Unknown action.")
		return
	}
	if err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION", err.Error())
		return
	}
	s, err := h.provUC.GetSIM(r.Context(), tenantID, id)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, s)
}

func (h *HTTPHandler) ListSIMsByCustomer(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	customerID := r.PathValue("id")
	limit, offset := parsePagination(r)
	sims, err := h.provUC.ListSIMsByCustomer(r.Context(), tenantID, customerID, limit, offset)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"items": sims})
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

func respondJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func respondError(w http.ResponseWriter, _ *http.Request, code int, errorCode, message string) {
	respondJSON(w, code, map[string]string{"error": errorCode, "message": message})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_JSON", "Request body is not valid JSON.")
		return false
	}
	return true
}

func parsePagination(r *http.Request) (limit, offset int) {
	limit = 20
	offset = 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	return
}
