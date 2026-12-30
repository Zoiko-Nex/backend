package http

import (
	"errors"
	"net/http"

	"zoikonex/product-catalogue-commercial/internal/domain/product"
	productUC "zoikonex/product-catalogue-commercial/internal/usecase/product"
)

// WithAllowances turns on the routes for what a plan includes.
func (h *HTTPHandler) WithAllowances(a *productUC.Allowances) *HTTPHandler {
	h.allowances = a
	return h
}

// GetAllowances godoc
// GET /v1/products/{id}/allowances  (catalogue:read)
func (h *HTTPHandler) GetAllowances(w http.ResponseWriter, r *http.Request) {
	out, err := h.allowances.Get(r.Context(), GetTenantID(r.Context()), r.PathValue("id"))
	h.respondAllowances(w, r, out, err)
}

// PutAllowances godoc
// PUT /v1/products/{id}/allowances  (catalogue:write)
func (h *HTTPHandler) PutAllowances(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Allowances []product.Allowance `json:"allowances"`
	}
	if !decodeMappingBody(w, r, &req) {
		return
	}
	out, err := h.allowances.Set(r.Context(), GetTenantID(r.Context()), r.PathValue("id"), actorFrom(r), req.Allowances)
	h.respondAllowances(w, r, out, err)
}

func (h *HTTPHandler) respondAllowances(w http.ResponseWriter, r *http.Request, out product.AllowanceRecord, err error) {
	switch {
	case err == nil:
		h.respondJSON(w, http.StatusOK, out)
	case errors.Is(err, product.ErrInvalidAllowance):
		respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, product.ErrAllowancesFixed):
		respondError(w, r, http.StatusConflict, "ALLOWANCES_FIXED", err.Error())
	default:
		h.respondMappingError(w, r, err)
	}
}
