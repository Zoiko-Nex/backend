package http

import (
	"context"
	"net/http"

	"github.com/zoiko/zoikonex/packages/platform/authz"
	"zoikonex/payments/internal/repository/postgres"
)

// ScopeBillRefund lets billing-invoice send back money for a refund it approved.
const ScopeBillRefund = "platform:payments:bill-refund"

// ScopeCustomerRecord lets customer-account read one account's payments for its
// customer page, which checks the customer's identity first.
const ScopeCustomerRecord = "platform:payments:customer-record"

// forServices serves the routes where the tenant comes from X-Tenant-ID, each
// for a platform service account with its scope only. Everything else goes to next.
func forServices(verifier *JWTVerifier, refund, payments, next http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", next)
	mux.Handle("POST /v1/payment-intents/{id}/bill-refunds", AuthMiddleware(verifier)(forService(ScopeBillRefund, refund)))
	mux.Handle("GET /v1/customer-records/payments", AuthMiddleware(verifier)(forService(ScopeCustomerRecord, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("account_id") == "" {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "account_id is required", false)
			return
		}
		payments.ServeHTTP(w, r)
	}))))
	return mux
}

func forService(scope string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := GetClaims(r.Context())
		tenant, allowed := authz.ServiceTenant(c.PlatformTenant, c.IdentityType, c.Roles, scope, r.Header.Get("X-Tenant-ID"))
		if !allowed {
			writeError(w, http.StatusForbidden, "FORBIDDEN", "requires a platform service identity with scope "+scope, false)
			return
		}
		if tenant == "" {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "X-Tenant-ID must name the tenant the request is for", false)
			return
		}
		ctx := context.WithValue(r.Context(), tenantIDCtxKey, tenant)
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, postgres.TenantIDKey, tenant)))
	})
}
