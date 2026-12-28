package http

import (
	"context"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/authz"
	"zoikonex/payments/internal/repository/postgres"
)

// ScopeBillRefund lets billing-invoice send back money for a refund it approved.
const ScopeBillRefund = "platform:payments:bill-refund"

// forBilling serves the one route where the tenant comes from X-Tenant-ID, for
// billing's own platform service account only. Everything else goes to next.
func forBilling(verifier *JWTVerifier, refund, next http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", next)
	mux.Handle("POST /v1/payment-intents/{id}/bill-refunds", AuthMiddleware(verifier)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := GetClaims(r.Context())
		tenant, allowed := authz.ServiceTenant(c.PlatformTenant, c.IdentityType, c.Roles, ScopeBillRefund, r.Header.Get("X-Tenant-ID"))
		if !allowed {
			writeError(w, http.StatusForbidden, "FORBIDDEN", "requires a platform service identity with scope "+ScopeBillRefund, false)
			return
		}
		if tenant == "" {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "X-Tenant-ID must name the tenant the request is for", false)
			return
		}
		ctx := context.WithValue(r.Context(), tenantIDCtxKey, tenant)
		refund.ServeHTTP(w, r.WithContext(context.WithValue(ctx, postgres.TenantIDKey, tenant)))
	})))
	return mux
}
