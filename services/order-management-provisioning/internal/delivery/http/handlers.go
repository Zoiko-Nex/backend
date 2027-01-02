package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	uccustody "zoikonex/order-management-provisioning/internal/usecase/custody"
	ucsimimport "zoikonex/order-management-provisioning/internal/usecase/simimport"
	ucstockcount "zoikonex/order-management-provisioning/internal/usecase/stockcount"

	"time"

	"zoikonex/order-management-provisioning/internal/delivery/http/mapper"
	ucactivation "zoikonex/order-management-provisioning/internal/usecase/activation"
	uclineaction "zoikonex/order-management-provisioning/internal/usecase/lineaction"
	uclineadoption "zoikonex/order-management-provisioning/internal/usecase/lineadoption"
	uclineallocation "zoikonex/order-management-provisioning/internal/usecase/lineallocation"
	ucmanual "zoikonex/order-management-provisioning/internal/usecase/manualtask"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
	ucshipment "zoikonex/order-management-provisioning/internal/usecase/shipment"
)

type HTTPHandler struct {
	orderUC ucorder.OrderUsecase
	provUC  ucprov.ProvisioningUsecase
	// manualUC is the manual fulfilment queue (issue #68), attached with
	// WithManualTasks.
	manualUC ucmanual.Usecase
	// activationUC is the retail order activation saga, attached with
	// WithActivations.
	activationUC *ucactivation.Usecase
	// lineActions changes lines in service, attached with WithLineActions.
	lineActions *uclineaction.Usecase
	// shipments sends SIM cards to customers, attached with WithShipments.
	shipments *ucshipment.Usecase
	// lineAdoption records lines live before ZoikoNex, attached with
	// WithLineAdoption.
	lineAdoption    *uclineadoption.Usecase
	lineAllocations *uclineallocation.Usecase
	// simImportUC stages and publishes SIM import batches (#192), attached
	// with WithSIMImports.
	simImportUC *ucsimimport.Usecase
	// custodyUC records SIM custody, attached with WithCustody.
	custodyUC *uccustody.Usecase
	// stockCountUC records and reconciles physical SIM stock counts (#192),
	// attached with WithStockCounts.
	stockCountUC *ucstockcount.Usecase
}

func NewHTTPHandler(orderUC ucorder.OrderUsecase, provUC ucprov.ProvisioningUsecase) *HTTPHandler {
	return &HTTPHandler{orderUC: orderUC, provUC: provUC}
}

// ─── API DTO Models (Optimized) ───────────────────────────────────────────────

type baseResponse struct {
	ID            string     `json:"id,omitempty"`
	TenantID      string     `json:"-"`
	BrandID       string     `json:"-"`
	Status        string     `json:"status,omitempty"`
	Version       string     `json:"version,omitempty"`
	CreatedAt     *time.Time `json:"created_at,omitempty"`
	UpdatedAt     *time.Time `json:"updated_at,omitempty"`
	CorrelationID string     `json:"-"`
	CausationID   string     `json:"-"`
	TraceID       string     `json:"-"`
	EvidenceID    string     `json:"-"`
}

type orderResponse struct {
	baseResponse
	CustomerID       string `json:"customer_id,omitempty"`
	AccountID        string `json:"account_id,omitempty"`
	SubscriberID     string `json:"subscriber_id,omitempty"`
	OrderType        string `json:"order_type,omitempty"`
	CatalogVersionID string `json:"catalog_version_id,omitempty"`
	PolicyVersionID  string `json:"policy_version_id,omitempty"`
	JurisdictionCode string `json:"jurisdiction_code,omitempty"`
	CountryCode      string `json:"country_code,omitempty"`
	CurrencyCode     string `json:"currency_code,omitempty"`
}

type orderItemResponse struct {
	baseResponse
	OrderID          string `json:"order_id,omitempty"`
	ProductID        string `json:"product_id,omitempty"`
	OfferID          string `json:"offer_id,omitempty"`
	CatalogVersionID string `json:"catalog_version_id,omitempty"`
	Quantity         int    `json:"quantity,omitempty"`
	AmountMinorUnits int64  `json:"amount_minor_units,omitempty"`
	CurrencyCode     string `json:"currency_code,omitempty"`
}

type provisioningResponse struct {
	baseResponse
	OrderID          string `json:"order_id,omitempty"`
	CustomerID       string `json:"customer_id,omitempty"`
	AccountID        string `json:"account_id,omitempty"`
	SubscriberID     string `json:"subscriber_id,omitempty"`
	ProductID        string `json:"product_id,omitempty"`
	NetworkIdentity  string `json:"network_identity,omitempty"`
	ServiceType      string `json:"service_type,omitempty"`
	JurisdictionCode string `json:"jurisdiction_code,omitempty"`
	ProviderRef      string `json:"provider_ref,omitempty"`
	// FulfilmentRoute is API or MANUAL (issue #68); SupplierCode names the
	// supplier, e.g. BT_OPS.
	FulfilmentRoute string `json:"fulfilment_route,omitempty"`
	SupplierCode    string `json:"supplier_code,omitempty"`
}

type simResponse struct {
	baseResponse
	ICCID            string `json:"iccid,omitempty"`
	EID              string `json:"eid,omitempty"`
	IMSI             string `json:"imsi,omitempty"`
	MSISDN           string `json:"msisdn,omitempty"`
	SIMType          string `json:"sim_type,omitempty"`
	JurisdictionCode string `json:"jurisdiction_code,omitempty"`
	CustomerID       string `json:"customer_id,omitempty"`
	AccountID        string `json:"account_id,omitempty"`
	SubscriberID     string `json:"subscriber_id,omitempty"`
	OrderID          string `json:"order_id,omitempty"`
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
		if respondRoutingError(w, r, err) {
			return
		}
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION", err.Error())
		return
	}

	respondJSON(w, http.StatusCreated, orderResponse{
		baseResponse: baseResponse{
			ID:            o.OrderID,
			TenantID:      o.TenantID,
			BrandID:       o.BrandID,
			Status:        o.Status,
			CreatedAt:     &o.CreatedAt,
			CorrelationID: o.CorrelationID,
			TraceID:       o.TraceID,
		},
		CustomerID:       o.CustomerID,
		AccountID:        o.AccountID,
		SubscriberID:     o.SubscriberID,
		OrderType:        o.OrderType,
		CatalogVersionID: o.CatalogVersionID,
		PolicyVersionID:  o.PolicyVersionID,
		JurisdictionCode: o.JurisdictionCode,
		CountryCode:      o.CountryCode,
		CurrencyCode:     o.CurrencyCode,
	})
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

	respondJSON(w, http.StatusOK, orderResponse{
		baseResponse: baseResponse{
			ID:            o.OrderID,
			TenantID:      o.TenantID,
			BrandID:       o.BrandID,
			Status:        o.Status,
			CreatedAt:     &o.CreatedAt,
			UpdatedAt:     &o.UpdatedAt,
			CorrelationID: o.CorrelationID,
			TraceID:       o.TraceID,
		},
		CustomerID:       o.CustomerID,
		AccountID:        o.AccountID,
		SubscriberID:     o.SubscriberID,
		OrderType:        o.OrderType,
		CatalogVersionID: o.CatalogVersionID,
		PolicyVersionID:  o.PolicyVersionID,
		JurisdictionCode: o.JurisdictionCode,
		CountryCode:      o.CountryCode,
		CurrencyCode:     o.CurrencyCode,
	})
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
	respondJSON(w, http.StatusOK, map[string]any{"items": mapper.MapToOrderList(orders)})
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
	respondJSON(w, http.StatusOK, map[string]any{"items": mapper.MapToOrderList(orders)})
}

// ListOrders returns every order for the current tenant, most recent first.
// For a normal caller that's always their own tenant (from their JWT); for a
// platform-admin caller it's whatever tenant X-Tenant-ID names (see
// AuthMiddleware's platform-admin override) - this is what powers the
// platform console's cross-tenant Order Activity view.
func (h *HTTPHandler) ListOrders(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	brandID := r.URL.Query().Get("brand_id")
	limit, offset := parsePagination(r)
	orders, err := h.orderUC.ListOrdersByTenant(r.Context(), tenantID, brandID, limit, offset)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"items": mapper.MapToOrderList(orders)})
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
		if respondRoutingError(w, r, err) || respondTransitionError(w, r, err) {
			return
		}
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION", err.Error())
		return
	}
	o, err := h.orderUC.GetOrder(r.Context(), tenantID, orderID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	respondJSON(w, http.StatusOK, orderResponse{
		baseResponse: baseResponse{
			ID:        o.OrderID,
			Status:    o.Status,
			UpdatedAt: &o.UpdatedAt,
		},
	})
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
	// The tenant comes from the verified token via AuthMiddleware, never the body.
	item, err := h.orderUC.AddOrderItem(r.Context(),
		GetTenantID(r.Context()), "", orderID, req.ProductID, req.OfferID, req.CatalogVersionID,
		req.CurrencyCode, correlationID, req.TraceID,
		req.Quantity, req.AmountMinorUnits,
	)
	if err != nil {
		if respondOrderItemAccessError(w, r, err) || respondRoutingError(w, r, err) {
			return
		}
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION", err.Error())
		return
	}

	respondJSON(w, http.StatusCreated, orderItemResponse{
		baseResponse: baseResponse{
			ID:        item.OrderItemID,
			CreatedAt: &item.CreatedAt,
			TraceID:   item.TraceID,
		},
		OrderID:          item.OrderID,
		ProductID:        item.ProductID,
		OfferID:          item.OfferID,
		CatalogVersionID: item.CatalogVersionID,
		Quantity:         item.Quantity,
		AmountMinorUnits: item.AmountMinorUnits,
		CurrencyCode:     item.CurrencyCode,
	})
}

func (h *HTTPHandler) ListOrderItems(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("id")
	items, err := h.orderUC.ListOrderItems(r.Context(), GetTenantID(r.Context()), orderID)
	if err != nil {
		if respondOrderItemAccessError(w, r, err) {
			return
		}
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"items": mapper.MapToOrderItemList(items)})
}

// respondOrderItemAccessError maps the order-item tenant-ownership errors. Another
// tenant's order is a 404, the same as a missing one, so its existence is not
// disclosed. It reports whether it wrote a response.
func respondOrderItemAccessError(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, ucorder.ErrOrderNotFound):
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Order not found.")
	case errors.Is(err, ucorder.ErrMissingTenant):
		// RequireTenantID normally stops this first; kept so the handler is safe
		// on its own.
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Missing tenant identity.")
	default:
		return false
	}
	return true
}

// ─── Provisioning ─────────────────────────────────────────────────────────────

// respondOrderOwnershipError maps the order-ownership outcomes shared by
// CreateProvisioning and SIM ASSIGN. It reports whether it wrote a response.
// Customer/account and subscriber mismatches are left to the caller's 422.
func respondOrderOwnershipError(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, ucprov.ErrOrderNotFound):
		// Another tenant's order is a 404, the same as a missing one.
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Order not found.")
	case errors.Is(err, ucprov.ErrSIMAssignmentRequiresOrder):
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "order_id is required to assign a SIM.")
	case errors.Is(err, ucprov.ErrNoSubscriberOwnershipLookup):
		// No authoritative subscriber-ownership source could answer: none is
		// configured (no subscriber owner or lookup contract exists yet), or the
		// configured one failed. That is a dependency outage, not a verdict on the
		// subscriber, so it is a 503 rather than the 422 used for a subscriber that
		// does not match the order or is not owned. The message is fixed; the
		// joined cause is never echoed to the caller.
		respondError(w, r, http.StatusServiceUnavailable, "SUBSCRIBER_OWNERSHIP_UNAVAILABLE",
			"Subscriber ownership validation is currently unavailable, so requests that include a subscriber_id cannot be accepted.")
	default:
		return false
	}
	return true
}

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
		// Optional. Omitted means API, the behaviour before issue #68. MANUAL
		// requires supplier_code and sends the record to the manual queue.
		// For a brand enrolled in product routing (issue #70) the route comes
		// from the product's registered policy; these may be omitted, and a
		// value that differs from the policy is refused.
		FulfilmentRoute string `json:"fulfilment_route"`
		SupplierCode    string `json:"supplier_code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	p, err := h.provUC.CreateProvisioningRecordWithRoute(r.Context(),
		req.FulfilmentRoute, req.SupplierCode,
		"", req.OrderID, tenantID, brandID, req.CustomerID, req.AccountID, req.SubscriberID,
		req.ProductID, req.NetworkIdentity, req.ServiceType, req.JurisdictionCode,
		correlationID, req.TraceID,
	)
	if err != nil {
		if respondOrderOwnershipError(w, r, err) || respondRoutingError(w, r, err) || respondTransitionError(w, r, err) {
			return
		}
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION", err.Error())
		return
	}

	respondJSON(w, http.StatusCreated, provisioningResponse{
		baseResponse: baseResponse{
			ID:            p.ProvisioningID,
			TenantID:      p.TenantID,
			BrandID:       p.BrandID,
			Status:        p.Status,
			CreatedAt:     &p.CreatedAt,
			CorrelationID: p.CorrelationID,
			TraceID:       p.TraceID,
		},
		OrderID:          p.OrderID,
		CustomerID:       p.CustomerID,
		AccountID:        p.AccountID,
		SubscriberID:     p.SubscriberID,
		ProductID:        p.ProductID,
		NetworkIdentity:  p.NetworkIdentity,
		ServiceType:      p.ServiceType,
		JurisdictionCode: p.JurisdictionCode,
		FulfilmentRoute:  p.FulfilmentRoute,
		SupplierCode:     p.SupplierCode,
	})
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

	respondJSON(w, http.StatusOK, provisioningResponse{
		baseResponse: baseResponse{
			ID:            p.ProvisioningID,
			TenantID:      p.TenantID,
			BrandID:       p.BrandID,
			Status:        p.Status,
			CreatedAt:     &p.CreatedAt,
			UpdatedAt:     &p.UpdatedAt,
			CorrelationID: p.CorrelationID,
			TraceID:       p.TraceID,
		},
		OrderID:          p.OrderID,
		CustomerID:       p.CustomerID,
		AccountID:        p.AccountID,
		SubscriberID:     p.SubscriberID,
		ProductID:        p.ProductID,
		NetworkIdentity:  p.NetworkIdentity,
		ServiceType:      p.ServiceType,
		JurisdictionCode: p.JurisdictionCode,
		FulfilmentRoute:  p.FulfilmentRoute,
		SupplierCode:     p.SupplierCode,
		ProviderRef:      p.ProviderRef,
	})
}

// GetProvisioningByOrder resolves the network-side provisioning record for a
// commercial order.
//
// Provisioning is one-to-one with an order but carries its own id, and that id is
// returned only once — by POST /v1/provisioning. A caller that lost it (a page
// reload, a second operator picking the order up) previously had no route back to
// a record that plainly exists. A 404 here means no provisioning has been started
// for the order, which is a legitimate state and not an error.
func (h *HTTPHandler) GetProvisioningByOrder(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	orderID := r.PathValue("id")
	p, err := h.provUC.GetProvisioningByOrder(r.Context(), tenantID, orderID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if p == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND",
			"No provisioning record has been created for this order yet.")
		return
	}

	respondJSON(w, http.StatusOK, provisioningResponse{
		baseResponse: baseResponse{
			ID:            p.ProvisioningID,
			TenantID:      p.TenantID,
			BrandID:       p.BrandID,
			Status:        p.Status,
			CreatedAt:     &p.CreatedAt,
			UpdatedAt:     &p.UpdatedAt,
			CorrelationID: p.CorrelationID,
			TraceID:       p.TraceID,
		},
		OrderID:          p.OrderID,
		CustomerID:       p.CustomerID,
		AccountID:        p.AccountID,
		SubscriberID:     p.SubscriberID,
		ProductID:        p.ProductID,
		NetworkIdentity:  p.NetworkIdentity,
		ServiceType:      p.ServiceType,
		JurisdictionCode: p.JurisdictionCode,
		FulfilmentRoute:  p.FulfilmentRoute,
		SupplierCode:     p.SupplierCode,
		ProviderRef:      p.ProviderRef,
	})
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
		if respondRoutingError(w, r, err) || respondTransitionError(w, r, err) {
			return
		}
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION", err.Error())
		return
	}
	p, err := h.provUC.GetProvisioningRecord(r.Context(), tenantID, id)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	respondJSON(w, http.StatusOK, provisioningResponse{
		baseResponse: baseResponse{
			ID:        p.ProvisioningID,
			Status:    p.Status,
			UpdatedAt: &p.UpdatedAt,
		},
		NetworkIdentity: p.NetworkIdentity,
		ProviderRef:     p.ProviderRef,
	})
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

	respondJSON(w, http.StatusCreated, simResponse{
		baseResponse: baseResponse{
			ID:            s.SIMID,
			TenantID:      s.TenantID,
			BrandID:       s.BrandID,
			Status:        s.Status,
			CreatedAt:     &s.CreatedAt,
			CorrelationID: s.CorrelationID,
			TraceID:       s.TraceID,
		},
		ICCID:            s.ICCID,
		EID:              s.EID,
		IMSI:             s.IMSI,
		MSISDN:           s.MSISDN,
		SIMType:          s.SIMType,
		JurisdictionCode: s.JurisdictionCode,
	})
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

	respondJSON(w, http.StatusOK, simResponse{
		baseResponse: baseResponse{
			ID:            s.SIMID,
			TenantID:      s.TenantID,
			BrandID:       s.BrandID,
			Status:        s.Status,
			CreatedAt:     &s.CreatedAt,
			UpdatedAt:     &s.UpdatedAt,
			CorrelationID: s.CorrelationID,
			TraceID:       s.TraceID,
		},
		ICCID:            s.ICCID,
		EID:              s.EID,
		IMSI:             s.IMSI,
		MSISDN:           s.MSISDN,
		SIMType:          s.SIMType,
		JurisdictionCode: s.JurisdictionCode,
		CustomerID:       s.AssignedCustomerID,
		AccountID:        s.AssignedAccountID,
		SubscriberID:     s.AssignedSubscriberID,
		OrderID:          s.OrderID,
	})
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
		if respondOrderOwnershipError(w, r, err) {
			return
		}
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION", err.Error())
		return
	}
	s, err := h.provUC.GetSIM(r.Context(), tenantID, id)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	respondJSON(w, http.StatusOK, simResponse{
		baseResponse: baseResponse{
			ID:        s.SIMID,
			Status:    s.Status,
			UpdatedAt: &s.UpdatedAt,
		},
		MSISDN: s.MSISDN,
	})
}

func (h *HTTPHandler) ListSIMsByCustomer(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	customerID := r.PathValue("id")
	limit, offset := parsePagination(r)
	sims, err := h.provUC.ListSIMsByCustomer(r.Context(), tenantID, customerID, limit, offset)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list SIMs.")
		return
	}
	// Note: SIM mapper not yet implemented in mapper.go, adding it now.
	respondJSON(w, http.StatusOK, map[string]any{"items": mapper.MapToSIMList(sims)})
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

func respondJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func respondError(w http.ResponseWriter, _ *http.Request, code int, errorCode, message string) {
	respondJSON(w, code, map[string]any{
		"error":   errorCode,
		"message": message,
	})
}

// writeErrorReq emits the full platform error envelope (CLAUDE.md §9) with the
// request's correlation id. It matches the signature expected by the P1-4
// idempotency middleware.
func writeErrorReq(w http.ResponseWriter, r *http.Request, code int, errorCode, message string) {
	respondJSON(w, code, map[string]any{
		"code":           errorCode,
		"message":        message,
		"details":        map[string]any{},
		"correlation_id": GetCorrelationID(r.Context()),
		"retryable":      code >= 500,
	})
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
