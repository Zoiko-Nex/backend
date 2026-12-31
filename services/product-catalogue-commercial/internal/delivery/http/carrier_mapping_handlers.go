package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"zoikonex/product-catalogue-commercial/internal/delivery/http/mapper"
	"zoikonex/product-catalogue-commercial/internal/domain/product"
	productUC "zoikonex/product-catalogue-commercial/internal/usecase/product"
)

// Carrier mapping and sellability (issue #226).
//
// A product's carrier mapping and the four facts that make it sellable are
// recorded through these routes only. Sellability is computed; no request can
// set it.

// maxMappingBody bounds the small JSON bodies these routes take.
const maxMappingBody = 16 << 10

// WithCarrierMapping attaches the carrier mapping operations. Without them the
// carrier mapping write routes answer 503.
func (h *HTTPHandler) WithCarrierMapping(uc productUC.CarrierMappingUsecase) *HTTPHandler {
	h.mappingUC = uc
	return h
}

// sellabilityFields are the product properties only the carrier mapping routes
// may change. Product create and update requests carrying any of them are
// refused, so "sellable": true is never silently ignored either.
var sellabilityFields = []string{
	"sellable", "carrier_mapping_state", "internal_sku", "carrier_code", "billing_code",
	"carrier_proof", "mapping_verification", "end_to_end_test", "commercial_approval", "missing_conditions",
}

// readBody reads at most maxMappingBody bytes of a JSON object body.
func readBody(r *http.Request) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, maxMappingBody+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxMappingBody {
		return nil, errors.New("request body too large")
	}
	return b, nil
}

// sellabilityFieldIn returns the first sellability field present in a JSON
// object body, or "".
func sellabilityFieldIn(body []byte) string {
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil {
		return ""
	}
	for _, f := range sellabilityFields {
		if _, ok := obj[f]; ok {
			return f
		}
	}
	return ""
}

// decodeStrict decodes a JSON object body, refusing unknown fields (so a
// "sellable" field is refused rather than dropped).
func decodeStrict(body []byte, v any) error {
	if len(bytes.TrimSpace(body)) == 0 {
		body = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func actorFrom(r *http.Request) string {
	if c := GetClaims(r.Context()); c != nil {
		return c.Sub
	}
	return ""
}

func (h *HTTPHandler) mappingReady(w http.ResponseWriter, r *http.Request) bool {
	if h.mappingUC == nil {
		respondError(w, r, http.StatusServiceUnavailable, "CARRIER_MAPPING_UNAVAILABLE", "Carrier mapping is not available on this server.")
		return false
	}
	return true
}

func (h *HTTPHandler) respondMappingError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, productUC.ErrProductNotFound):
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Product not found.")
	case errors.Is(err, product.ErrMappingCodesRequired), errors.Is(err, product.ErrInvalidMappingValue),
		errors.Is(err, product.ErrReferenceRequired), errors.Is(err, product.ErrInvalidEndToEndResult):
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, product.ErrBlockedManualReference):
		respondError(w, r, http.StatusUnprocessableEntity, "BLOCKED_INTERNAL_SKU", err.Error())
	case errors.Is(err, product.ErrCodeIsInternalSKU):
		respondError(w, r, http.StatusUnprocessableEntity, "CODE_IS_INTERNAL_SKU", err.Error())
	case errors.Is(err, product.ErrNoMappingRecorded), errors.Is(err, product.ErrCarrierProofRequired):
		respondError(w, r, http.StatusConflict, "MAPPING_PREREQUISITE_MISSING", err.Error())
	case errors.Is(err, product.ErrDuplicateInternalSKU):
		respondError(w, r, http.StatusConflict, "DUPLICATE_INTERNAL_SKU", product.ErrDuplicateInternalSKU.Error())
	case errors.Is(err, product.ErrMappingRejected):
		respondError(w, r, http.StatusUnprocessableEntity, "MAPPING_REJECTED", product.ErrMappingRejected.Error())
	case errors.Is(err, product.ErrMissingActor):
		respondError(w, r, http.StatusForbidden, "UNAUTHORIZED", "Access denied – missing subject credentials.")
	default:
		h.logger.Error("carrier mapping change failed", slog.String("error", err.Error()))
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The carrier mapping change could not be recorded.")
	}
}

// GetCarrierMapping godoc
// GET /v1/products/{id}/carrier-mapping  (catalogue:read)
func (h *HTTPHandler) GetCarrierMapping(w http.ResponseWriter, r *http.Request) {
	p, err := h.productUC.GetProduct(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The product could not be read.")
		return
	}
	if p == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Product not found.")
		return
	}
	h.respondJSON(w, http.StatusOK, mapper.MapToCarrierMappingResponse(p))
}

// GetSellability godoc
// GET /v1/products/{id}/sellability  (catalogue:read or order:write)
//
// Order Management calls this, with the caller's own token, before an order
// item, provisioning record or retail activation is created for a product.
func (h *HTTPHandler) GetSellability(w http.ResponseWriter, r *http.Request) {
	p, err := h.productUC.GetProduct(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The product could not be read.")
		return
	}
	if p == nil {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Product not found.")
		return
	}
	h.respondJSON(w, http.StatusOK, mapper.MapToSellabilityResponse(p))
}

// CarrierCodesReadScope is the only grant that reads verified carrier and
// billing codes (issue #230). It is matched exactly: admin roles and
// wildcards do not carry it.
const CarrierCodesReadScope = "catalogue:carrier_codes:read"

// GetVerifiedCarrierCodes godoc
// GET /v1/products/{id}/verified-carrier-codes  (machine, exactly catalogue:carrier_codes:read)
//
// Order Management calls this with its own per-brand catalogue credential
// before it accepts a retail activation, and stores the answer as the
// activation's carrier snapshot. The product must belong to the token's tenant
// (the repository filters on it) and to the token's brand; any other product
// is "not found". Codes are returned only for a VERIFIED mapping the database
// also reports sellable; EXEMPT_LEGACY and UNMAPPED products have no verified
// codes.
func (h *HTTPHandler) GetVerifiedCarrierCodes(w http.ResponseWriter, r *http.Request) {
	brandID := GetBrandID(r.Context())
	if brandID == "" {
		respondError(w, r, http.StatusForbidden, "BRAND_REQUIRED", "The credential carries no brand.")
		return
	}
	p, err := h.productUC.GetProduct(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The product could not be read.")
		return
	}
	if p == nil || !strings.EqualFold(strings.TrimSpace(p.BrandID), brandID) {
		respondError(w, r, http.StatusNotFound, "NOT_FOUND", "Product not found.")
		return
	}
	m := p.Mapping
	if m.State != product.MappingVerified || m.StoredSellable == nil || !*m.StoredSellable || !m.Sellable() ||
		m.CarrierCode == "" || m.BillingCode == "" || m.VerifiedAt == nil {
		respondErrorDetails(w, r, http.StatusUnprocessableEntity, "CARRIER_CODES_NOT_VERIFIED",
			"The product has no verified, sellable carrier mapping.",
			map[string]any{"carrier_mapping_state": m.State})
		return
	}
	fp, err := p.MappingFingerprint()
	if err != nil {
		respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The mapping fingerprint could not be computed.")
		return
	}
	h.respondJSON(w, http.StatusOK, mapper.MapToVerifiedCarrierCodesResponse(p, fp))
}

// respondErrorDetails is respondError with a details object.
func respondErrorDetails(w http.ResponseWriter, r *http.Request, code int, errCode, msg string, details map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":           errCode,
		"message":        msg,
		"details":        details,
		"correlation_id": GetCorrelationID(r.Context()),
		"retryable":      false,
	})
}

type carrierMappingRequest struct {
	InternalSKU string `json:"internal_sku"`
	CarrierCode string `json:"carrier_code"`
	BillingCode string `json:"billing_code"`
}

// PutCarrierMapping godoc
// PUT /v1/products/{id}/carrier-mapping  (catalogue:write)
//
// Records the internal SKU and the carrier and billing codes exactly as given.
// Any proof, verification, test or approval recorded for a previous mapping is
// discarded and the mapping is UNMAPPED.
func (h *HTTPHandler) PutCarrierMapping(w http.ResponseWriter, r *http.Request) {
	if !h.mappingReady(w, r) {
		return
	}
	var req carrierMappingRequest
	if !decodeMappingBody(w, r, &req) {
		return
	}
	p, err := h.mappingUC.RecordCarrierMapping(r.Context(), GetTenantID(r.Context()), r.PathValue("id"),
		req.InternalSKU, req.CarrierCode, req.BillingCode)
	if err != nil {
		h.respondMappingError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, mapper.MapToCarrierMappingResponse(p))
}

type referenceRequest struct {
	Reference string `json:"reference"`
}

// RecordCarrierProof godoc
// POST /v1/products/{id}/carrier-mapping/carrier-proof  (catalogue:write)
func (h *HTTPHandler) RecordCarrierProof(w http.ResponseWriter, r *http.Request) {
	if !h.mappingReady(w, r) {
		return
	}
	var req referenceRequest
	if !decodeMappingBody(w, r, &req) {
		return
	}
	p, err := h.mappingUC.RecordCarrierProof(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), actorFrom(r), req.Reference)
	if err != nil {
		h.respondMappingError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, mapper.MapToCarrierMappingResponse(p))
}

// VerifyCarrierMapping godoc
// POST /v1/products/{id}/carrier-mapping/verification  (catalogue:write)
func (h *HTTPHandler) VerifyCarrierMapping(w http.ResponseWriter, r *http.Request) {
	if !h.mappingReady(w, r) {
		return
	}
	var req struct{}
	if !decodeMappingBody(w, r, &req) {
		return
	}
	p, err := h.mappingUC.VerifyCarrierMapping(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), actorFrom(r))
	if err != nil {
		h.respondMappingError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, mapper.MapToCarrierMappingResponse(p))
}

type endToEndTestRequest struct {
	Result    string `json:"result"`
	Reference string `json:"reference"`
}

// RecordEndToEndTest godoc
// POST /v1/products/{id}/carrier-mapping/end-to-end-test  (catalogue:write)
func (h *HTTPHandler) RecordEndToEndTest(w http.ResponseWriter, r *http.Request) {
	if !h.mappingReady(w, r) {
		return
	}
	var req endToEndTestRequest
	if !decodeMappingBody(w, r, &req) {
		return
	}
	p, err := h.mappingUC.RecordEndToEndTest(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), actorFrom(r), req.Result, req.Reference)
	if err != nil {
		h.respondMappingError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, mapper.MapToCarrierMappingResponse(p))
}

// RecordCommercialApproval godoc
// POST /v1/products/{id}/carrier-mapping/commercial-approval  (catalogue:write)
func (h *HTTPHandler) RecordCommercialApproval(w http.ResponseWriter, r *http.Request) {
	if !h.mappingReady(w, r) {
		return
	}
	var req referenceRequest
	if !decodeMappingBody(w, r, &req) {
		return
	}
	p, err := h.mappingUC.RecordCommercialApproval(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), actorFrom(r), req.Reference)
	if err != nil {
		h.respondMappingError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, mapper.MapToCarrierMappingResponse(p))
}

// decodeMappingBody decodes a carrier mapping request strictly. A body naming
// sellable (or any field the route does not take) is refused.
func decodeMappingBody(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := readBody(r)
	if err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to read request body.")
		return false
	}
	if f := sellabilityFieldIn(body); f == "sellable" || f == "carrier_mapping_state" {
		respondError(w, r, http.StatusBadRequest, "SELLABILITY_NOT_SETTABLE",
			"sellable and carrier_mapping_state are computed from the recorded carrier proof, verification, end-to-end test and commercial approval; they cannot be set.")
		return false
	}
	if err := decodeStrict(body, v); err != nil {
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Failed to parse request body: only the documented fields are accepted.")
		return false
	}
	return true
}

// refuseSellabilityFields answers 400 when a product create or update body
// carries a field only the carrier mapping routes may change. It reports
// whether it wrote a response.
func refuseSellabilityFields(w http.ResponseWriter, r *http.Request, body []byte) bool {
	f := sellabilityFieldIn(body)
	if f == "" {
		return false
	}
	respondError(w, r, http.StatusBadRequest, "SELLABILITY_NOT_SETTABLE",
		"'"+f+"' cannot be set here: carrier mapping and sellability are recorded through /v1/products/{id}/carrier-mapping, and sellable is computed.")
	return true
}
