package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"

	dom "zoikonex/identity-tenancy/internal/domain/piivault"
	"zoikonex/identity-tenancy/internal/repository/postgres"
	piiUC "zoikonex/identity-tenancy/internal/usecase/piivault"
)

// Scopes of the personal data vault (ZN-ADR-013). They are in the platform:
// namespace, which no tenant can grant, and only a platform service account
// passes RequirePlatformService. A read needs ScopePIIRead + its purpose.
const (
	ScopePIIStore  = "platform:pii:store"
	ScopePIIErase  = "platform:pii:erase"
	ScopePIISearch = "platform:pii:search"
	ScopePIIRead   = "platform:pii:read:"
)

// SetPIIVault enables the vault. Without it the routes answer 503.
func (h *HTTPHandler) SetPIIVault(u *piiUC.Usecase) { h.piiUC = u }

// platformService returns the caller's claims when it is a service account of
// the platform tenant holding exactly this scope. Administrators do not pass:
// people read details through the service that owns the customer.
func platformService(r *http.Request, scope string) *JWTClaims {
	c := GetClaims(r.Context())
	if c == nil || !c.PlatformTenant || c.IdentityType != "Machine" || !slices.Contains(c.Roles, scope) {
		return nil
	}
	return c
}

// platformCaller returns the platform service with the scope and the tenant it
// names in X-Tenant-ID, or answers the refusal and returns nil.
func platformCaller(w http.ResponseWriter, r *http.Request, need string) (*JWTClaims, string) {
	c := platformService(r, need)
	if c == nil {
		respondMiddlewareError(w, r, http.StatusForbidden, "FORBIDDEN", "Requires a platform service identity with scope "+need+".")
		return nil, ""
	}
	tenant := r.Header.Get("X-Tenant-ID")
	if !isUUID(tenant) {
		respondMiddlewareError(w, r, http.StatusBadRequest, "INVALID_INPUT", "X-Tenant-ID must name the tenant the request is for.")
		return nil, ""
	}
	return c, tenant
}

// piiService admits a platform service with the scope, for the tenant named in
// X-Tenant-ID.
func (h *HTTPHandler) piiService(scope func(*http.Request) string, next func(http.ResponseWriter, *http.Request, string, piiUC.Caller)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		c, tenant := platformCaller(w, r, scope(r))
		if c == nil {
			return
		}
		if h.piiUC == nil {
			respondMiddlewareError(w, r, http.StatusServiceUnavailable, "PII_VAULT_NOT_CONFIGURED", "The personal data vault is not set up.")
			return
		}
		ctx := context.WithValue(r.Context(), postgres.TenantIDKey, tenant)
		next(w, r.WithContext(ctx), tenant, piiUC.Caller{ID: c.Sub, IP: r.RemoteAddr, UserAgent: r.UserAgent()})
	})
}

func fixedScope(s string) func(*http.Request) string { return func(*http.Request) string { return s } }

func purposeScope(r *http.Request) string { return ScopePIIRead + r.URL.Query().Get("purpose") }

func (h *HTTPHandler) storePII(w http.ResponseWriter, r *http.Request, tenant string, by piiUC.Caller) {
	var req struct {
		BrandID   string     `json:"brand_id"`
		SubjectID string     `json:"subject_id"`
		Fields    dom.Fields `json:"fields"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(&req); err != nil {
		// The decoder's message can quote the body.
		respondMiddlewareError(w, r, http.StatusBadRequest, "INVALID_INPUT", "The body must be JSON with brand_id, subject_id and fields.")
		return
	}
	token, err := h.piiUC.Store(r.Context(), piiUC.StoreInput{TenantID: tenant, BrandID: req.BrandID, SubjectID: req.SubjectID, Fields: req.Fields, Caller: by})
	if err != nil {
		h.respondPIIError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusCreated, map[string]any{"pii_token": token, "status": dom.StatusActive})
}

// searchPII takes what is searched for in the body, so it is not written to
// access logs, and answers tokens only.
func (h *HTTPHandler) searchPII(w http.ResponseWriter, r *http.Request, tenant string, by piiUC.Caller) {
	var req struct {
		Field       string `json:"field"`
		Value       string `json:"value"`
		RequestedBy string `json:"requested_by"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.RequestedBy == "" {
		respondMiddlewareError(w, r, http.StatusBadRequest, "INVALID_INPUT", "The body must be JSON with field, value and requested_by.")
		return
	}
	tokens, err := h.piiUC.Search(r.Context(), tenant, req.Field, req.Value, req.RequestedBy, by)
	if err != nil {
		h.respondPIIError(w, r, err)
		return
	}
	if tokens == nil {
		tokens = []string{}
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"pii_tokens": tokens})
}

func (h *HTTPHandler) readPII(w http.ResponseWriter, r *http.Request, tenant string, by piiUC.Caller) {
	fields, err := h.piiUC.Read(r.Context(), tenant, r.PathValue("token"), r.URL.Query().Get("purpose"), by)
	if err != nil {
		h.respondPIIError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"pii_token": r.PathValue("token"), "fields": fields})
}

func (h *HTTPHandler) piiStatus(w http.ResponseWriter, r *http.Request, tenant string, _ piiUC.Caller) {
	status, err := h.piiUC.Status(r.Context(), tenant, r.PathValue("token"))
	if err != nil {
		h.respondPIIError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"pii_token": r.PathValue("token"), "status": status})
}

func (h *HTTPHandler) erasePII(w http.ResponseWriter, r *http.Request, tenant string, by piiUC.Caller) {
	q := r.URL.Query()
	if err := h.piiUC.Shred(r.Context(), tenant, r.PathValue("token"), q.Get("reason"), q.Get("evidence_id"), by); err != nil {
		h.respondPIIError(w, r, err)
		return
	}
	h.respondJSON(w, http.StatusOK, map[string]any{"pii_token": r.PathValue("token"), "status": dom.StatusShredded})
}

func (h *HTTPHandler) respondPIIError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, dom.ErrInvalid), errors.Is(err, dom.ErrPurpose):
		respondMiddlewareError(w, r, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, dom.ErrNotFound):
		respondMiddlewareError(w, r, http.StatusNotFound, "NOT_FOUND", "No such pii_token for this tenant.")
	case errors.Is(err, dom.ErrShredded):
		respondMiddlewareError(w, r, http.StatusGone, "SHREDDED", "The subject's details were erased.")
	case errors.Is(err, dom.ErrKeyUnavailable):
		h.logger.ErrorContext(r.Context(), "pii vault: key service", slog.String("error", err.Error()))
		respondMiddlewareError(w, r, http.StatusServiceUnavailable, "KEY_SERVICE_UNAVAILABLE", "The key service cannot be used. Nothing was read or changed.")
	default:
		h.logger.ErrorContext(r.Context(), "pii vault", slog.String("error", err.Error()))
		respondMiddlewareError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "The request could not be completed.")
	}
}
