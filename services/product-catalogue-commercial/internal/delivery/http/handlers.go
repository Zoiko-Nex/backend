// CI/CD pipeline end-to-end test — 2026-07-01 — safe to remove
package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"
	"zoikonex/product-catalogue-commercial/internal/domain/pricerule"

	"zoikonex/product-catalogue-commercial/internal/delivery/http/dto"
	"zoikonex/product-catalogue-commercial/internal/delivery/http/mapper"
	offerUC "zoikonex/product-catalogue-commercial/internal/usecase/offer"
	priceRuleUC "zoikonex/product-catalogue-commercial/internal/usecase/pricerule"
	productUC "zoikonex/product-catalogue-commercial/internal/usecase/product"
)

type HTTPHandler struct {
	logger      *slog.Logger
	productUC   productUC.ProductUsecase
	offerUC     offerUC.OfferUsecase
	priceRuleUC priceRuleUC.PriceRuleUsecase
	// mappingUC records carrier mappings and sellability facts (issue #226);
	// attached with WithCarrierMapping.
	mappingUC productUC.CarrierMappingUsecase
	// allowances is what plans include; attached with WithAllowances.
	allowances *productUC.Allowances
}

func NewHTTPHandler(
	logger *slog.Logger,
	productUC productUC.ProductUsecase,
	offerUC offerUC.OfferUsecase,
	priceRuleUC priceRuleUC.PriceRuleUsecase,
) *HTTPHandler {
	return &HTTPHandler{
		logger:      logger,
		productUC:   productUC,
		offerUC:     offerUC,
		priceRuleUC: priceRuleUC,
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

func respondError(w http.ResponseWriter, r *http.Request, code int, errCode, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":           errCode,
		"message":        msg,
		"details":        map[string]any{},
		"correlation_id": GetCorrelationID(r.Context()),
		"retryable":      errCode == "INTERNAL_ERROR",
	})
}

func queryInt(r *http.Request, key string, def int) int {
	if v := r.URL.Query().Get(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// ─── Product Handlers ─────────────────────────────────────────────────────────

type createProductRequest struct {
	ProductName      string `json:"product_name"`
	ProductType      string `json:"product_type"`
	ChargingModel    string `json:"charging_model"`
	ChargeStructure  string `json:"charge_structure"`
	CurrencyCode     string `json:"currency_code"`
	TaxCategory      string `json:"tax_category"`
	CountryCode      string `json:"country_code"`
	JurisdictionCode string `json:"jurisdiction_code"`
	CatalogVersionID string `json:"catalog_version_id"`
	PolicyVersionID  string `json:"policy_version_id"`
}

func (h *HTTPHandler) CreateProduct(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	brandID := GetBrandID(r.Context())
	correlationID := GetCorrelationID(r.Context())

	body, err := readBody(r)
	if err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	if refuseSellabilityFields(w, r, body) {
		return
	}
	var req createProductRequest
	if err := json.Unmarshal(body, &req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	if req.ProductName == "" || req.ProductType == "" || req.CurrencyCode == "" {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "product_name, product_type and currency_code are required.")
		return
	}

	p, err := h.productUC.CreateProduct(r.Context(),
		"", tenantID, brandID, req.CountryCode, req.JurisdictionCode,
		req.ProductName, req.ProductType, req.ChargingModel, req.ChargeStructure,
		req.CurrencyCode, req.TaxCategory, req.CatalogVersionID, req.PolicyVersionID,
		"", correlationID,
		time.Now().UTC(),
	)
	if err != nil {
		h.logger.Error("CreateProduct failed", slog.String("error", err.Error()))
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Product creation failed: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, mapper.MapToProductResponse(p))
}

// GetProductCommercialVersion returns the catalog and policy version in force for
// a product, so a caller that records a commercial decision can pin which catalog
// priced it.
//
// The order service needs this: ordering.orders and ordering.order_items both
// declare catalog_version_id NOT NULL, and the order domain documents it as
// mandatory, but until now no API returned a truthful value — the admin console was
// filling it with a hardcoded string, which is worse than leaving it empty because
// it claims provenance that never existed.
//
// Deliberately its own resource rather than a field added to GetProduct: on a
// product representation these versions are incidental plumbing that ZN-ADR-018
// keeps off the wire, whereas here they are what the caller asked for.
func (h *HTTPHandler) GetProductCommercialVersion(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	productID := r.PathValue("id")

	p, err := h.productUC.GetProduct(r.Context(), tenantID, productID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if p == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Product not found.")
		return
	}
	// A product with no catalog version cannot be ordered in a traceable way. Saying
	// so plainly beats returning an empty string that a caller may store as if it
	// were provenance.
	if p.CatalogVersionID == "" {
		respondError(w, r, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION",
			"This product has no catalog_version_id, so an order referencing it could not record which catalog priced it. Set a catalog version on the product first.")
		return
	}

	resp := dto.CommercialVersionResponse{
		ProductID:        p.ProductID,
		CatalogVersionID: p.CatalogVersionID,
		PolicyVersionID:  p.PolicyVersionID,
		Status:           p.Status,
	}
	if !p.EffectiveFrom.IsZero() {
		resp.EffectiveFrom = &p.EffectiveFrom
	}
	resp.EffectiveTo = p.EffectiveTo

	h.respondJSON(w, http.StatusOK, resp)
}

func (h *HTTPHandler) GetProduct(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	productID := r.PathValue("id")

	p, err := h.productUC.GetProduct(r.Context(), tenantID, productID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if p == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Product not found.")
		return
	}

	h.respondJSON(w, http.StatusOK, mapper.MapToProductResponse(p))
}

func (h *HTTPHandler) ListProducts(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	brandID := r.URL.Query().Get("brand_id")
	status := r.URL.Query().Get("status")
	limit := queryInt(r, "limit", 20)
	offset := queryInt(r, "offset", 0)

	products, err := h.productUC.ListProducts(r.Context(), tenantID, brandID, status, limit, offset)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"products": mapper.MapToProductList(products), "count": len(products)})
}

type updateProductRequest struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
}

func (h *HTTPHandler) UpdateProduct(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	productID := r.PathValue("id")

	body, err := readBody(r)
	if err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	if refuseSellabilityFields(w, r, body) {
		return
	}
	var req updateProductRequest
	if err := json.Unmarshal(body, &req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}

	switch req.Action {
	case "SUBMIT_FOR_REVIEW":
		err = h.productUC.SubmitForReview(r.Context(), tenantID, productID)
	case "ACTIVATE":
		err = h.productUC.ActivateProduct(r.Context(), tenantID, productID)
	case "SUSPEND":
		err = h.productUC.SuspendProduct(r.Context(), tenantID, productID, req.Reason)
	case "RETIRE":
		err = h.productUC.RetireProduct(r.Context(), tenantID, productID, req.Reason)
	default:
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Unknown action.")
		return
	}

	if err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"product_id": productID,
		"action":     req.Action,
		"updated_at": time.Now().UTC().Format(time.RFC3339),
	})
}

// ─── Offer Handlers ───────────────────────────────────────────────────────────

type createOfferRequest struct {
	ProductID        string `json:"product_id"`
	OfferName        string `json:"offer_name"`
	Description      string `json:"description"`
	EligibilityRules string `json:"eligibility_rules"`
	DiscountRules    string `json:"discount_rules"`
	ContractRules    string `json:"contract_rules"`
	ValidityDays     int    `json:"validity_days"`
	CountryCode      string `json:"country_code"`
	JurisdictionCode string `json:"jurisdiction_code"`
	CatalogVersionID string `json:"catalog_version_id"`
	PolicyVersionID  string `json:"policy_version_id"`
}

func (h *HTTPHandler) CreateOffer(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	brandID := GetBrandID(r.Context())
	correlationID := GetCorrelationID(r.Context())

	var req createOfferRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	if req.ProductID == "" || req.OfferName == "" {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "product_id and offer_name are required.")
		return
	}

	o, err := h.offerUC.CreateOffer(r.Context(),
		"", req.ProductID, tenantID, brandID, req.CountryCode, req.JurisdictionCode,
		req.OfferName, req.Description, req.EligibilityRules, req.DiscountRules, req.ContractRules,
		req.CatalogVersionID, req.PolicyVersionID, "", correlationID,
		req.ValidityDays, time.Now().UTC(),
	)
	if err != nil {
		h.logger.Error("CreateOffer failed", slog.String("error", err.Error()))
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Offer creation failed: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, mapper.MapToOfferResponse(o))
}

func (h *HTTPHandler) GetOffer(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	offerID := r.PathValue("id")

	o, err := h.offerUC.GetOffer(r.Context(), tenantID, offerID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if o == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Offer not found.")
		return
	}

	h.respondJSON(w, http.StatusOK, mapper.MapToOfferResponse(o))
}

func (h *HTTPHandler) ListOffersByProduct(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	productID := r.PathValue("id")
	limit := queryInt(r, "limit", 20)
	offset := queryInt(r, "offset", 0)

	offers, err := h.offerUC.ListOffersByProduct(r.Context(), tenantID, productID, limit, offset)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"offers": mapper.MapToOfferList(offers), "count": len(offers)})
}

type updateOfferRequest struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
}

func (h *HTTPHandler) UpdateOffer(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	offerID := r.PathValue("id")

	var req updateOfferRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}

	var err error
	switch req.Action {
	case "ACTIVATE":
		err = h.offerUC.ActivateOffer(r.Context(), tenantID, offerID)
	case "EXPIRE":
		err = h.offerUC.ExpireOffer(r.Context(), tenantID, offerID)
	case "RETIRE":
		err = h.offerUC.RetireOffer(r.Context(), tenantID, offerID, req.Reason)
	default:
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Unknown action.")
		return
	}

	if err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"offer_id":   offerID,
		"action":     req.Action,
		"updated_at": time.Now().UTC().Format(time.RFC3339),
	})
}

// ─── Price Rule Handlers ──────────────────────────────────────────────────────

type createPriceRuleRequest struct {
	ProductID        string `json:"product_id"`
	OfferID          string `json:"offer_id"`
	CountryCode      string `json:"country_code"`
	JurisdictionCode string `json:"jurisdiction_code"`
	// AmountMinorUnits is the price in the smallest currency unit (e.g. cents for USD)
	AmountMinorUnits int64  `json:"amount_minor_units"`
	CurrencyCode     string `json:"currency_code"`
	RoundingPolicyID string `json:"rounding_policy_id"`
	ChargeStructure  string `json:"charge_structure"`
	BillingPeriod    string `json:"billing_period"`
	CatalogVersionID string `json:"catalog_version_id"`
	PolicyVersionID  string `json:"policy_version_id"`
	// UsageUnit and UsageUnitSize: required for USAGE_BASED. The price covers
	// usage_unit_size of usage_unit (default size 1).
	UsageUnit     string `json:"usage_unit"`
	UsageUnitSize int64  `json:"usage_unit_size"`
}

func (h *HTTPHandler) CreatePriceRule(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	brandID := GetBrandID(r.Context())
	correlationID := GetCorrelationID(r.Context())

	var req createPriceRuleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}
	if req.ProductID == "" || req.CurrencyCode == "" {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "product_id and currency_code are required.")
		return
	}

	pr, err := h.priceRuleUC.CreatePriceRule(r.Context(),
		"", req.ProductID, req.OfferID, tenantID, brandID,
		req.CountryCode, req.JurisdictionCode,
		req.CurrencyCode, req.RoundingPolicyID, req.ChargeStructure, req.BillingPeriod,
		req.CatalogVersionID, req.PolicyVersionID, "", correlationID,
		req.AmountMinorUnits, time.Now().UTC(),
		req.UsageUnit, req.UsageUnitSize,
	)
	if errors.Is(err, pricerule.ErrMissingUsageUnit) || errors.Is(err, pricerule.ErrInvalidUsageUnit) || errors.Is(err, pricerule.ErrInvalidAmount) {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
		return
	}
	if err != nil {
		h.logger.Error("CreatePriceRule failed", slog.String("error", err.Error()))
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Price rule creation failed: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, mapper.MapToPriceRuleResponse(pr))
}

func (h *HTTPHandler) GetPriceRule(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	priceRuleID := r.PathValue("id")

	pr, err := h.priceRuleUC.GetPriceRule(r.Context(), tenantID, priceRuleID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	if pr == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Price rule not found.")
		return
	}

	h.respondJSON(w, http.StatusOK, mapper.MapToPriceRuleResponse(pr))
}

func (h *HTTPHandler) ListPriceRulesByProduct(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	productID := r.PathValue("id")

	rules, err := h.priceRuleUC.ListPriceRulesByProduct(r.Context(), tenantID, productID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"price_rules": mapper.MapToPriceRuleList(rules), "count": len(rules)})
}

type updatePriceRuleRequest struct {
	AmountMinorUnits int64  `json:"amount_minor_units"`
	CurrencyCode     string `json:"currency_code"`
	RoundingPolicyID string `json:"rounding_policy_id"`
	// UsageUnit / UsageUnitSize: optional; omitted keeps the current unit.
	// Required once for a USAGE_BASED rule created before units existed.
	UsageUnit     string `json:"usage_unit"`
	UsageUnitSize int64  `json:"usage_unit_size"`
}

func (h *HTTPHandler) UpdatePriceRule(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	priceRuleID := r.PathValue("id")

	var req updatePriceRuleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}

	if err := h.priceRuleUC.UpdatePriceRule(r.Context(), tenantID, priceRuleID,
		req.AmountMinorUnits, req.CurrencyCode, req.RoundingPolicyID, req.UsageUnit, req.UsageUnitSize,
	); err != nil {
		if errors.Is(err, pricerule.ErrUsageUnitLocked) {
			respondError(w, r, http.StatusConflict, "USAGE_UNIT_LOCKED", err.Error())
			return
		}
		respondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"price_rule_id": priceRuleID,
		"updated_at":    time.Now().UTC().Format(time.RFC3339),
	})
}
