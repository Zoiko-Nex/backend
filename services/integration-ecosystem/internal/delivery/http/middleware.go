package http

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

type contextKey string

const (
	tenantIDCtxKey      contextKey = "tenant_id"
	brandIDCtxKey       contextKey = "brand_id"
	correlationIDCtxKey contextKey = "correlation_id"
)

func GetTenantID(ctx context.Context) string {
	return postgres.GetTenantID(ctx)
}

func GetBrandID(ctx context.Context) string {
	return postgres.GetBrandID(ctx)
}

func GetCorrelationID(ctx context.Context) string {
	return postgres.GetCorrelationID(ctx)
}

func getTenantIDFromCtx(ctx context.Context) string {
	return postgres.GetTenantID(ctx)
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// normalizeID strips identity-tenancy display prefixes (ten_, tn_, brnd_, brand_, bx-, usr_, user_, sa-, sa_) so
// the identifier can be cast to ::uuid by the repositories.
func normalizeID(id string) string {
	id = strings.TrimSpace(id)
	for _, prefix := range []string{"ten_", "tn_", "brnd_", "brand_", "bx-", "bx_", "usr_", "user_", "sa-", "sa_"} {
		if strings.HasPrefix(id, prefix) {
			return strings.TrimPrefix(id, prefix)
		}
	}
	return id
}

// isValidUUID reports whether s is a properly formatted UUID (8-4-4-4-12 hex).
// Used to guard DB calls that rely on a ::uuid cast — PostgreSQL returns an
// error for any non-UUID string, which surfaces as an opaque 500 if unchecked.
func isValidUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, errCode, msg string, retryable bool) {
	writeJSON(w, code, map[string]any{
		"code":      errCode,
		"message":   msg,
		"retryable": retryable,
	})
}

// customResponseWriter wraps ResponseWriter to capture the status code for logging.
type customResponseWriter struct {
	http.ResponseWriter
	ctx    context.Context
	status int
}

func (crw *customResponseWriter) Context() context.Context { return crw.ctx }

func (crw *customResponseWriter) WriteHeader(code int) {
	crw.status = code
	crw.ResponseWriter.WriteHeader(code)
}

func respondError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	corrID := GetCorrelationID(r.Context())
	retryable := code == "INTERNAL_ERROR" || code == "CREDENTIAL_STORE_UNAVAILABLE"
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":           code,
		"message":        msg,
		"details":        map[string]any{},
		"correlation_id": corrID,
		"retryable":      retryable,
	})
}

// CorrelationIDMiddleware injects or propagates the X-Correlation-ID header.
func CorrelationIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		corrID := r.Header.Get("X-Correlation-ID")
		if corrID == "" {
			corrID = r.Header.Get("x-correlation-id")
		}
		if corrID == "" {
			corrID = newUUID()
		}

		ctx := context.WithValue(r.Context(), postgres.CorrelationIDKey, corrID)
		w.Header().Set("X-Correlation-ID", corrID)

		crw := &customResponseWriter{ResponseWriter: w, ctx: ctx, status: http.StatusOK}
		next.ServeHTTP(crw, r.WithContext(ctx))
	})
}

// RecoveryMiddleware catches panics, logs them and returns HTTP 500.
func RecoveryMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					stack := debug.Stack()
					logger.ErrorContext(r.Context(), "HTTP handler panic recovered",
						slog.String("panic", fmt.Sprintf("%v", err)),
						slog.String("stack", string(stack)),
						slog.String("path", loggablePath(r.URL.Path)),
						slog.String("method", r.Method),
					)
					respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// LoggingMiddleware logs method, path, status and duration for every request.
func LoggingMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			next.ServeHTTP(w, r)
			dur := time.Since(start)
			status := http.StatusOK
			if crw, ok := w.(*customResponseWriter); ok {
				status = crw.status
			}
			logger.InfoContext(r.Context(), "HTTP request completed",
				slog.String("method", r.Method),
				slog.String("path", loggablePath(r.URL.Path)),
				slog.Int("status", status),
				slog.Duration("duration", dur),
				slog.String("ip", r.RemoteAddr),
				slog.String("tenant_id", GetTenantID(r.Context())),
				slog.String("correlation_id", GetCorrelationID(r.Context())),
			)
		})
	}
}

// TenantContextMiddleware extracts X-Tenant-ID and X-Brand-ID from headers into context.
// Used in tests and dev flows that don't carry a full JWT. Protected production
// routes use AuthMiddleware instead (architecture rule: tenant comes from the token).
func TenantContextMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.Header.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = r.Header.Get("x-tenant-id")
		}
		brandID := r.Header.Get("X-Brand-ID")
		if brandID == "" {
			brandID = r.Header.Get("x-brand-id")
		}

		ctx := context.WithValue(r.Context(), postgres.TenantIDKey, tenantID)
		ctx = context.WithValue(ctx, postgres.BrandIDKey, brandID)

		if crw, ok := w.(*customResponseWriter); ok {
			crw.ctx = ctx
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireTenantID rejects requests missing a tenant context.
func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if getTenantIDFromCtx(r.Context()) == "" {
			writeError(w, http.StatusBadRequest, "MISSING_TENANT_ID", "tenant context is required", false)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// AuthMiddleware validates the Bearer JWT issued by identity-tenancy and binds
// tenant/brand from the verified claims (architecture rule: tenant comes from the
// token, never a header). It populates both the local context keys and the
// repository context keys.
//
// The one exception is the platform-admin override: a trusted platform admin
// (see isTrustedPlatformAdmin) may act for another tenant or brand by sending
// X-Tenant-ID / X-Brand-ID. For everyone else those headers are ignored. An
// override value must be a UUID (after the identity-tenancy display prefix is
// stripped) or the request is refused with 400 INVALID_TENANT_OVERRIDE /
// INVALID_BRAND_OVERRIDE rather than reaching a repository, and every override
// that changes the tenant or brand is written to the audit log, attributed to
// the token's subject (issue #71). audit is that log; nil means slog.Default().
func AuthMiddleware(verifier *JWTVerifier, audit ...*slog.Logger) func(http.Handler) http.Handler {
	auditLog := slog.Default()
	if len(audit) > 0 && audit[0] != nil {
		auditLog = audit[0]
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
				writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "missing or invalid Bearer token", false)
				return
			}
			claims, err := verifier.VerifyToken(strings.TrimPrefix(authHeader, "Bearer "))
			if err != nil {
				writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", fmt.Sprintf("token validation failed: %s", err.Error()), false)
				return
			}
			tenantID := normalizeID(claims.TenantID)
			brandID := normalizeID(claims.BrandID)

			// If caller holds platform admin role, allow X-Tenant-ID / X-Brand-ID header override
			headerTenant := normalizeID(r.Header.Get("X-Tenant-ID"))
			if headerTenant == "" {
				headerTenant = normalizeID(r.Header.Get("x-tenant-id"))
			}
			headerBrand := normalizeID(r.Header.Get("X-Brand-ID"))
			if headerBrand == "" {
				headerBrand = normalizeID(r.Header.Get("x-brand-id"))
			}
			// The same two roles RequireScope and identity-tenancy treat as
			// platform admin. super_admin is not one (#71): identity-tenancy never
			// issues it for platform access, and as a plain role name any tenant
			// could create it. A role name alone is not enough either: the token
			// must also carry identity-tenancy's platform_tenant assertion.
			isPlatformAdmin := isTrustedPlatformAdmin(claims)
			if isPlatformAdmin && headerTenant != "" && !isValidUUID(headerTenant) {
				writeError(w, http.StatusBadRequest, "INVALID_TENANT_OVERRIDE", "X-Tenant-ID must be a tenant UUID", false)
				return
			}
			if isPlatformAdmin && headerBrand != "" && !isValidUUID(headerBrand) {
				writeError(w, http.StatusBadRequest, "INVALID_BRAND_OVERRIDE", "X-Brand-ID must be a brand UUID", false)
				return
			}
			tokenTenant, tokenBrand := tenantID, brandID
			if isPlatformAdmin && headerTenant != "" {
				tenantID = headerTenant
			}
			if isPlatformAdmin && headerBrand != "" {
				brandID = headerBrand
			}
			if !strings.EqualFold(tenantID, tokenTenant) || !strings.EqualFold(brandID, tokenBrand) {
				// Only a platform admin reaches here: for anyone else the
				// headers were not applied. Ids only, never token contents.
				auditLog.WarnContext(r.Context(), "platform admin tenant override",
					slog.String("audit_event", "integration.auth.tenant_override"),
					slog.String("subject", claims.Sub),
					slog.String("token_tenant_id", tokenTenant),
					slog.String("token_brand_id", tokenBrand),
					slog.String("effective_tenant_id", tenantID),
					slog.String("effective_brand_id", brandID),
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
					slog.String("correlation_id", postgres.GetCorrelationID(r.Context())),
				)
			}

			ctx := context.WithValue(r.Context(), postgres.TenantIDKey, tenantID)
			ctx = context.WithValue(ctx, postgres.BrandIDKey, brandID)
			// Claims are needed downstream by RequireScope (scope.go) and to
			// attribute certification decisions to a real identity (rule 13:
			// every material action attributable to a human or service identity).
			ctx = context.WithValue(ctx, claimsCtxKey, claims)
			if crw, ok := w.(*customResponseWriter); ok {
				crw.ctx = ctx
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// CORSMiddleware handles CORS for allowed origins.
func CORSMiddleware(allowedOrigins []string) func(http.Handler) http.Handler {
	originMap := make(map[string]bool)
	for _, o := range allowedOrigins {
		originMap[strings.TrimSpace(o)] = true
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if originMap["*"] || originMap[origin] {
				w.Header().Set("Access-Control-Allow-Origin", origin)
			}
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type, Authorization, X-Tenant-ID, X-Brand-ID, X-Correlation-ID, Idempotency-Key")
			w.Header().Set("Access-Control-Max-Age", "86400")

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
