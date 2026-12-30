package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/authz"

	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	"zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

// ScopeHolderLookup lets customer-account's customer search ask whose SIM, line
// or order it is.
const ScopeHolderLookup = "platform:order:holder"

// ScopeCustomerRecord lets customer-account read one customer's orders and SIMs
// for its customer page, which checks the customer's identity first.
const ScopeCustomerRecord = "platform:order:customer-record"

// requirePlatformService lets through only a platform machine account with the
// exact scope, for the tenant named in X-Tenant-ID.
func requirePlatformService(scope string, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var tenant string
		allowed := false
		if c := GetClaims(r.Context()); c != nil {
			tenant, allowed = authz.ServiceTenant(c.PlatformTenant, c.IdentityType, c.Roles, scope, r.Header.Get("X-Tenant-ID"))
		}
		if !allowed {
			writeErrorReq(w, r, http.StatusForbidden, "FORBIDDEN", "Requires a platform service identity with scope "+scope+".")
			return
		}
		if tenant == "" {
			writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", "X-Tenant-ID must name the tenant the request is for.")
			return
		}
		ctx := context.WithValue(r.Context(), pgstore.TenantIDKey, tenant)
		next(w, r.WithContext(context.WithValue(ctx, pgstore.BrandIDKey, "")))
	})
}

// LookupHolder answers POST /v1/holder-lookups with customer ids only. The
// number is in the body, not the URL, so it is not written to access logs.
func (h *HTTPHandler) LookupHolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		By    string `json:"by"`
		Value string `json:"value"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ids, err := h.provUC.Holders(r.Context(), GetTenantID(r.Context()), req.By, req.Value)
	switch {
	case errors.Is(err, provisioning.ErrHolderLookup):
		writeErrorReq(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case err != nil:
		writeErrorReq(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The lookup failed.")
	default:
		if ids == nil {
			ids = []string{}
		}
		respondJSON(w, http.StatusOK, map[string]any{"customer_ids": ids})
	}
}
