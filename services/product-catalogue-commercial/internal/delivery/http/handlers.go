package http

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	offerUC "zoikonex/product-catalogue-commercial/internal/usecase/offer"
	priceRuleUC "zoikonex/product-catalogue-commercial/internal/usecase/pricerule"
	productUC "zoikonex/product-catalogue-commercial/internal/usecase/product"
)

// ─── API DTO Models (Optimized) ───────────────────────────────────────────────

type baseResponse struct {
	ID            string     `json:"id,omitempty"`
	TenantID      string     `json:"tenant_id,omitempty"`
	BrandID       string     `json:"brand_id,omitempty"`
	Status        string     `json:"status,omitempty"`
	Version       string     `json:"version,omitempty"`
	CreatedAt     *time.Time `json:"created_at,omitempty"`
	UpdatedAt     *time.Time `json:"updated_at,omitempty"`
	CorrelationID string     `json:"correlation_id,omitempty"`
	CausationID   string     `json:"causation_id,omitempty"`
	TraceID       string     `json:"trace_id,omitempty"`
	EvidenceID    string     `json:"evidence_id,omitempty"`
}

type productResponse struct {
	baseResponse
	ProductName      string     `json:"product_name,omitempty"`
	ProductType      string     `json:"product_type,omitempty"`
	ChargingModel    string     `json:"charging_model,omitempty"`
	ChargeStructure  string     `json:"charge_structure,omitempty"`
	CurrencyCode     string     `json:"currency_code,omitempty"`
	TaxCategory      string     `json:"tax_category,omitempty"`
	CatalogVersionID string     `json:"catalog_version_id,omitempty"`
	EffectiveFrom    *time.Time `json:"effective_from,omitempty"`
}

type offerResponse struct {
	baseResponse
	ProductID        string     `json:"product_id,omitempty"`
	OfferName        string     `json:"offer_name,omitempty"`
	Description      string     `json:"description,omitempty"`
	EligibilityRules string     `json:"eligibility_rules,omitempty"`
	DiscountRules    string     `json:"discount_rules,omitempty"`
	ContractRules    string     `json:"contract_rules,omitempty"`
	ValidityDays     int        `json:"validity_days,omitempty"`
	EffectiveFrom    *time.Time `json:"effective_from,omitempty"`
}

type priceRuleResponse struct {
	baseResponse
	ProductID        string     `json:"product_id,omitempty"`
	OfferID          string     `json:"offer_id,omitempty"`
	AmountMinorUnits int64      `json:"amount_minor_units,omitempty"`
	CurrencyCode     string     `json:"currency_code,omitempty"`
	RoundingPolicyID string     `json:"rounding_policy_id,omitempty"`
	ChargeStructure  string     `json:"charge_structure,omitempty"`
	BillingPeriod    string     `json:"billing_period,omitempty"`
	EffectiveFrom    *time.Time `json:"effective_from,omitempty"`
}

type HTTPHandler struct {
	logger        *slog.Logger
	productUC     productUC.ProductUsecase
	offerUC       offerUC.OfferUsecase
	priceRuleUC   priceRuleUC.PriceRuleUsecase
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

	var req createProductRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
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

	h.respondJSON(w, http.StatusCreated, productResponse{
		baseResponse: baseResponse{
			ID:        p.ProductID,
			Status:    p.Status,
			CreatedAt: &p.CreatedAt,
		},
		ProductName:     p.ProductName,
		ProductType:     p.ProductType,
		ChargingModel:   p.ChargingModel,
		ChargeStructure: p.ChargeStructure,
		CurrencyCode:    p.CurrencyCode,
	})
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

	h.respondJSON(w, http.StatusOK, productResponse{
		baseResponse: baseResponse{
			ID:        p.ProductID,
			TenantID:  p.TenantID,
			BrandID:   p.BrandID,
			Status:    p.Status,
			CreatedAt: &p.CreatedAt,
			UpdatedAt: &p.UpdatedAt,
		},
		ProductName:      p.ProductName,
		ProductType:      p.ProductType,
		ChargingModel:    p.ChargingModel,
		ChargeStructure:  p.ChargeStructure,
		CurrencyCode:     p.CurrencyCode,
		TaxCategory:      p.TaxCategory,
		CatalogVersionID: p.CatalogVersionID,
		EffectiveFrom:    &p.EffectiveFrom,
	})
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

	items := make([]productResponse, 0, len(products))
	for _, p := range products {
		items = append(items, productResponse{
			baseResponse: baseResponse{
				ID:        p.ProductID,
				Status:    p.Status,
				CreatedAt: &p.CreatedAt,
			},
			ProductName:   p.ProductName,
			ProductType:   p.ProductType,
			ChargingModel: p.ChargingModel,
			CurrencyCode:  p.CurrencyCode,
		})
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"products": items, "count": len(items)})
}

type updateProductRequest struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
}

func (h *HTTPHandler) UpdateProduct(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	productID := r.PathValue("id")

	var req updateProductRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body.")
		return
	}

	var err error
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

	h.respondJSON(w, http.StatusCreated, map[string]any{
		"offer_id":     o.OfferID,
		"product_id":   o.ProductID,
		"offer_name":   o.OfferName,
		"validity_days": o.ValidityDays,
		"status":       o.Status,
		"created_at":   o.CreatedAt.Format(time.RFC3339),
	})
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

	h.respondJSON(w, http.StatusOK, offerResponse{
		baseResponse: baseResponse{
			ID:        o.OfferID,
			TenantID:  o.TenantID,
			BrandID:   o.BrandID,
			Status:    o.Status,
			CreatedAt: &o.CreatedAt,
			UpdatedAt: &o.UpdatedAt,
		},
		ProductID:        o.ProductID,
		OfferName:        o.OfferName,
		Description:      o.Description,
		EligibilityRules: o.EligibilityRules,
		DiscountRules:    o.DiscountRules,
		ContractRules:    o.ContractRules,
		ValidityDays:     o.ValidityDays,
		EffectiveFrom:    &o.EffectiveFrom,
	})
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

	items := make([]offerResponse, 0, len(offers))
	for _, o := range offers {
		items = append(items, offerResponse{
			baseResponse: baseResponse{
				ID:        o.OfferID,
				Status:    o.Status,
				CreatedAt: &o.CreatedAt,
			},
			OfferName:    o.OfferName,
			ValidityDays: o.ValidityDays,
		})
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"offers": items, "count": len(items)})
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
	)
	if err != nil {
		h.logger.Error("CreatePriceRule failed", slog.String("error", err.Error()))
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Price rule creation failed: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, map[string]any{
		"price_rule_id":     pr.PriceRuleID,
		"product_id":        pr.ProductID,
		"amount_minor_units": pr.AmountMinorUnits,
		"currency_code":     pr.CurrencyCode,
		"charge_structure":  pr.ChargeStructure,
		"billing_period":    pr.BillingPeriod,
		"created_at":        pr.CreatedAt.Format(time.RFC3339),
	})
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

	h.respondJSON(w, http.StatusOK, priceRuleResponse{
		baseResponse: baseResponse{
			ID:        pr.PriceRuleID,
			TenantID:  pr.TenantID,
			Status:    "ACTIVE", // DB model missing status, using default
			CreatedAt: &pr.CreatedAt,
			UpdatedAt: &pr.UpdatedAt,
		},
		ProductID:        pr.ProductID,
		OfferID:          pr.OfferID,
		AmountMinorUnits: pr.AmountMinorUnits,
		CurrencyCode:     pr.CurrencyCode,
		RoundingPolicyID: pr.RoundingPolicyID,
		ChargeStructure:  pr.ChargeStructure,
		BillingPeriod:    pr.BillingPeriod,
		EffectiveFrom:    &pr.EffectiveFrom,
	})
}

func (h *HTTPHandler) ListPriceRulesByProduct(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	productID := r.PathValue("id")

	rules, err := h.priceRuleUC.ListPriceRulesByProduct(r.Context(), tenantID, productID)
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	items := make([]map[string]any, 0, len(rules))
	for _, pr := range rules {
		items = append(items, map[string]any{
			"price_rule_id":      pr.PriceRuleID,
			"amount_minor_units": pr.AmountMinorUnits,
			"currency_code":      pr.CurrencyCode,
			"charge_structure":   pr.ChargeStructure,
			"billing_period":     pr.BillingPeriod,
			"effective_from":     pr.EffectiveFrom.Format(time.RFC3339),
		})
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"price_rules": items, "count": len(items)})
}

type updatePriceRuleRequest struct {
	AmountMinorUnits int64  `json:"amount_minor_units"`
	CurrencyCode     string `json:"currency_code"`
	RoundingPolicyID string `json:"rounding_policy_id"`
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
		req.AmountMinorUnits, req.CurrencyCode, req.RoundingPolicyID,
	); err != nil {
		respondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"price_rule_id": priceRuleID,
		"updated_at":    time.Now().UTC().Format(time.RFC3339),
	})
}
