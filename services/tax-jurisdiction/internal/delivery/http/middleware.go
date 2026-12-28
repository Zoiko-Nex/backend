package http

import (
	"context"
	"crypto/rand"
	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/authz"
	"log/slog"
	"net/http"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"zoikonex/tax-jurisdiction/internal/repository/postgres"
)

type contextKey string

const (
	tenantIDCtxKey      contextKey = "tenant_id"
	brandIDCtxKey       contextKey = "brand_id"
	correlationIDCtxKey contextKey = "correlation_id"
	claimsCtxKey        contextKey = "jwt_claims"
)

// ─── Recovery Middleware ────────────────────────────────────────────────────

func RecoveryMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					stack := debug.Stack()
					logger.ErrorContext(r.Context(), "HTTP handler panic",
						slog.String("method", r.Method),
						slog.String("path", r.URL.Path),
						slog.String("panic", fmt.Sprintf("%v", err)),
						slog.String("stack", string(stack)),
					)
					http.Error(w, `{"code":"INTERNAL_ERROR","message":"internal server error","retryable":false}`, http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// ─── Logging Middleware ─────────────────────────────────────────────────────

func LoggingMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rw := &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}
			next.ServeHTTP(rw, r)
			dur := time.Since(start)

			attrs := []any{
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", rw.statusCode),
				slog.Duration("duration", dur),
			}

			if rw.statusCode >= 400 {
				logger.WarnContext(r.Context(), "HTTP request completed", attrs...)
			} else {
				logger.InfoContext(r.Context(), "HTTP request completed", attrs...)
			}
		})
	}
}

type responseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}

// ─── Correlation ID Middleware ──────────────────────────────────────────────

func CorrelationIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		correlationID := r.Header.Get("X-Correlation-Id")
		if correlationID == "" {
			correlationID = generateUUID()
		}
		w.Header().Set("X-Correlation-Id", correlationID)
		ctx := context.WithValue(r.Context(), correlationIDCtxKey, correlationID)
		ctx = context.WithValue(ctx, postgres.CorrelationIDKey, correlationID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// ─── Require Tenant ID Middleware ───────────────────────────────────────────

func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if getTenantIDFromCtx(r.Context()) == "" {
			writeError(w, http.StatusBadRequest, "MISSING_TENANT_ID", "tenant context is required", false)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// normalizeID strips identity-tenancy display prefixes (ten_, brnd_, usr_) so
// the identifier can be cast to ::uuid by the repositories.
func normalizeID(id string) string {
	for _, prefix := range []string{"ten_", "brnd_", "brand_", "usr_", "user_"} {
		if strings.HasPrefix(id, prefix) {
			return strings.TrimPrefix(id, prefix)
		}
	}
	return id
}

// AuthMiddleware validates the Bearer JWT issued by identity-tenancy and binds
// tenant/brand from the verified claims (architecture rule: tenant comes from
// the token, never a header).
func AuthMiddleware(verifier *JWTVerifier) func(http.Handler) http.Handler {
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
			// created_by / updated_by come from the subject; a token without one
			// cannot be recorded as anyone.
			if strings.TrimSpace(claims.Sub) == "" {
				writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "token has no subject", false)
				return
			}
			tenantID := normalizeID(claims.TenantID)
			brandID := normalizeID(claims.BrandID)
			ctx := context.WithValue(r.Context(), tenantIDCtxKey, tenantID)
			ctx = context.WithValue(ctx, brandIDCtxKey, brandID)
			ctx = context.WithValue(ctx, claimsCtxKey, claims)
			ctx = context.WithValue(ctx, postgres.TenantIDKey, tenantID)
			ctx = context.WithValue(ctx, postgres.BrandIDKey, brandID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// GetClaims returns the verified JWT claims bound by AuthMiddleware, or nil.
func GetClaims(ctx context.Context) *JWTClaims {
	c, _ := ctx.Value(claimsCtxKey).(*JWTClaims)
	return c
}

// RequireScope lets a request through only when its verified roles grant
// action exactly or by wildcard ("prefix:*", "*"); tenant and platform admins
// pass. It uses the shared platform check (backend #117), so a role that only
// mentions a word, or a read grant on a write route, no longer passes.
func RequireScope(action string) func(http.Handler) http.Handler {
	return requirePermission(func(*http.Request) string { return action })
}

// RequireDomain needs "<domain>:read" for GET and HEAD and "<domain>:write"
// for every other method.
func RequireDomain(domain string) func(http.Handler) http.Handler {
	return requirePermission(func(r *http.Request) string { return authz.MethodAction(domain, r.Method) })
}

func requirePermission(action func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := GetClaims(r.Context())
			if claims == nil {
				writeError(w, http.StatusForbidden, "UNAUTHORIZED", "Access denied – missing subject credentials.", false)
				return
			}
			if need := action(r); !authz.Allows(claims.Roles, need) {
				writeError(w, http.StatusForbidden, "UNAUTHORIZED", fmt.Sprintf("Access denied – missing required permission: %s", need), false)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ScopeTaxDecide lets a platform service ask for a tenant's tax decision: the
// monthly bill run has no user, so no tenant token (backend #227).
const ScopeTaxDecide = "platform:tax:decide"

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// RequirePlatformService admits only a machine identity of the platform tenant
// holding exactly scope, and takes the tenant from X-Tenant-ID.
func RequirePlatformService(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := GetClaims(r.Context())
			if c == nil || !authz.IsPlatformService(c.PlatformTenant, c.IdentityType, c.Roles, scope) {
				writeError(w, http.StatusForbidden, "FORBIDDEN", "requires a platform service identity with scope "+scope, false)
				return
			}
			tenant := normalizeID(strings.TrimSpace(r.Header.Get("X-Tenant-ID")))
			if !uuidPattern.MatchString(tenant) {
				writeError(w, http.StatusBadRequest, "INVALID_INPUT", "X-Tenant-ID must name the tenant the request is for", false)
				return
			}
			ctx := context.WithValue(r.Context(), tenantIDCtxKey, tenant)
			ctx = context.WithValue(ctx, postgres.TenantIDKey, tenant)
			ctx = context.WithValue(ctx, brandIDCtxKey, "")
			ctx = context.WithValue(ctx, postgres.BrandIDKey, "")
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ─── CORS Middleware ────────────────────────────────────────────────────────

func CORSMiddleware(allowedOrigins []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			allowed := false
			for _, o := range allowedOrigins {
				if o == "*" || strings.EqualFold(o, origin) {
					allowed = true
					break
				}
			}

			if allowed {
				w.Header().Set("Access-Control-Allow-Origin", origin)
			}
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Tenant-Id, X-Brand-Id, X-Correlation-Id, Idempotency-Key")
			w.Header().Set("Access-Control-Max-Age", "86400")

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// ─── Helpers ────────────────────────────────────────────────────────────────

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func getTenantIDFromCtx(ctx context.Context) string {
	v, _ := ctx.Value(tenantIDCtxKey).(string)
	return v
}

func getBrandIDFromCtx(ctx context.Context) string {
	v, _ := ctx.Value(brandIDCtxKey).(string)
	return v
}

// actorOf returns the authenticated caller (the token's sub) recorded as
// created_by / updated_by. It is never taken from the request body, which let
// any caller name anyone. AuthMiddleware refuses a token without a subject.
func actorOf(r *http.Request) string {
	if c := GetClaims(r.Context()); c != nil {
		return c.Sub
	}
	return ""
}
