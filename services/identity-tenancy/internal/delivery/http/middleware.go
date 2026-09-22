package http

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"zoikonex/identity-tenancy/internal/repository/postgres"
)

type contextKey string

const (
	ClaimsKey = contextKey("claims")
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

func GetClaims(ctx context.Context) *JWTClaims {
	v, _ := ctx.Value(ClaimsKey).(*JWTClaims)
	return v
}

// isUUID reports whether s is a canonical 8-4-4-4-12 hex UUID. Path/body
// parameters that reach a UUID column must be checked here: an unparseable
// value otherwise surfaces as a Postgres cast error, i.e. a 500 on what is
// really a client mistake.
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40 // Version 4
	b[8] = (b[8] & 0x3f) | 0x80 // Variant is 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// customResponseWriter wraps response writer to capture status and context.
type customResponseWriter struct {
	http.ResponseWriter
	ctx    context.Context
	status int
}

func (crw *customResponseWriter) Context() context.Context {
	return crw.ctx
}

func (crw *customResponseWriter) WriteHeader(code int) {
	crw.status = code
	crw.ResponseWriter.WriteHeader(code)
}

func respondMiddlewareError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	corrID := GetCorrelationID(r.Context())
	retryable := false
	if code == "INTERNAL_ERROR" || code == "PROVIDER_TIMEOUT" {
		retryable = true
	}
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

// CorrelationIDMiddleware handles mandatory correlation ID creation/extraction.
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

		crw := &customResponseWriter{
			ResponseWriter: w,
			ctx:            ctx,
			status:         http.StatusOK,
		}

		next.ServeHTTP(crw, r.WithContext(ctx))
	})
}

// RecoveryMiddleware catches panics, logs them with call stack, and returns 500.
func RecoveryMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					stack := debug.Stack()
					logger.ErrorContext(r.Context(), "HTTP handler panic recovered",
						slog.String("panic", fmt.Sprintf("%v", err)),
						slog.String("stack", string(stack)),
						slog.String("path", r.URL.Path),
						slog.String("method", r.Method),
					)
					
					respondMiddlewareError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred on the server.")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// LoggingMiddleware logs details of each processed HTTP request.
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
				slog.String("path", r.URL.Path),
				slog.Int("status", status),
				slog.Duration("duration", dur),
				slog.String("ip", r.RemoteAddr),
				slog.String("tenant_id", GetTenantID(r.Context())),
				slog.String("correlation_id", GetCorrelationID(r.Context())),
			)
		})
	}
}

// TenantContextMiddleware extracts X-Tenant-ID and X-Brand-ID from headers or Bearer JWT token fallback.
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

		// Fallback: if header is empty, attempt to read tenant_id / brand_id from Bearer token
		if tenantID == "" || brandID == "" {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" {
				authHeader = r.Header.Get("authorization")
			}
			if strings.HasPrefix(authHeader, "Bearer ") {
				parts := strings.Split(strings.TrimPrefix(authHeader, "Bearer "), ".")
				if len(parts) >= 2 {
					if payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
						var claims struct {
							TenantID string `json:"tenant_id"`
							BrandID  string `json:"brand_id"`
						}
						if err := json.Unmarshal(payloadBytes, &claims); err == nil {
							if tenantID == "" && claims.TenantID != "" {
								tenantID = claims.TenantID
							}
							if brandID == "" && claims.BrandID != "" {
								brandID = claims.BrandID
							}
						}
					}
				}
			}
		}
		
		ctx := context.WithValue(r.Context(), postgres.TenantIDKey, tenantID)
		ctx = context.WithValue(ctx, postgres.BrandIDKey, brandID)
		
		if crw, ok := w.(*customResponseWriter); ok {
			crw.ctx = ctx
		}
		
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireTenantID validates that the X-Tenant-ID context parameter is present.
func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID := GetTenantID(r.Context())
		if tenantID == "" {
			respondMiddlewareError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Missing mandatory X-Tenant-ID header.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isPlatformLevelRole reports whether role represents PLATFORM-wide authority,
// as opposed to role_tenant_admin (full admin, but only within the caller's
// OWN tenant). Deliberately narrower than hasAdminRole: a tenant's own admin
// must never be treated as allowed to act on a DIFFERENT tenant.
func isPlatformLevelRole(roles []string) bool {
	for _, role := range roles {
		if role == "role_platform_admin" || role == "Platform Owner" {
			return true
		}
	}
	return false
}

// RequireTenantMatchOrPlatformAdmin closes a cross-tenant isolation gap:
// TenantContextMiddleware sets the request's tenant purely from the
// X-Tenant-ID header, with no relation to the caller's own identity. Without
// this check, any authenticated user whose role happens to satisfy a route's
// RequireScope could read or write another tenant's data simply by sending a
// different tenant's UUID in that header — the query-level `WHERE tenant_id =
// $1` filtering (CLAUDE.md rule 3) was always present, but the tenant_id
// value itself was attacker-controlled instead of derived from authenticated
// identity.
//
// Must run after both TenantContextMiddleware (sets the header-derived
// tenant in context) and AuthMiddleware (sets verified claims in context).
// The one legitimate exception is a platform admin deliberately operating on
// a specific tenant's data (e.g. the platform console listing a tenant's
// users) — role_tenant_admin does NOT qualify, since by definition it is
// scoped to the admin's own tenant.
func RequireTenantMatchOrPlatformAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims := GetClaims(r.Context())
		if claims == nil {
			respondMiddlewareError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Missing subject credentials.")
			return
		}
		headerTenant := GetTenantID(r.Context())
		if headerTenant != "" && headerTenant != claims.TenantID && !isPlatformLevelRole(claims.Roles) {
			respondMiddlewareError(w, r, http.StatusForbidden, "UNAUTHORIZED", "X-Tenant-ID does not match the authenticated subject's own tenant.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// AuthMiddleware extracts, validates and attaches JWT claims to request context.
func AuthMiddleware(jwtManager *JWTManager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
				respondMiddlewareError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Missing or invalid Bearer authentication token.")
				return
			}
			
			tokenStr := strings.TrimPrefix(authHeader, "Bearer ")
			claims, err := jwtManager.VerifyToken(tokenStr)
			if err != nil {
				respondMiddlewareError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", fmt.Sprintf("Token validation failed: %s", err.Error()))
				return
			}
			
			ctx := context.WithValue(r.Context(), ClaimsKey, claims)
			if crw, ok := w.(*customResponseWriter); ok {
				crw.ctx = ctx
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// scopeMatches reports whether a granted action pattern (an exact action, a
// "prefix:*" wildcard, or the full "*") satisfies requiredScope, anchored on
// ":" segment boundaries. A plain strings.Contains here would let an
// unrelated pattern that merely contains requiredScope as a substring (e.g.
// "nontenant:auth:read" containing "tenant:auth:read") wrongly satisfy the
// check — this requires either an exact match or a real prefix match up to a
// wildcard segment boundary.
func scopeMatches(granted, requiredScope string) bool {
	granted = strings.ToLower(granted)
	requiredScope = strings.ToLower(requiredScope)
	if granted == "*" || granted == requiredScope {
		return true
	}
	if prefix, ok := strings.CutSuffix(granted, ":*"); ok {
		return requiredScope == prefix || strings.HasPrefix(requiredScope, prefix+":")
	}
	return false
}

// RequireScope asserts that the authenticated user possesses the required
// OAuth scope or role. "platform:"-prefixed scopes (tenant provisioning,
// cross-tenant listing, etc.) are inherently platform-wide operations — only
// role_platform_admin/"Platform Owner" may satisfy them. role_tenant_admin
// ("Tenant Admin") is deliberately excluded from that bypass: it is full
// admin access, but only within the caller's OWN tenant (see
// isPlatformLevelRole's doc comment) — letting it satisfy platform:* scopes
// let any tenant's own admin create admin users in, or suspend/archive, any
// OTHER tenant via the /v1/tenants* routes.
func RequireScope(requiredScope string) func(http.Handler) http.Handler {
	isPlatformScope := strings.HasPrefix(requiredScope, "platform:")
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := GetClaims(r.Context())
			if claims == nil {
				respondMiddlewareError(w, r, http.StatusForbidden, "UNAUTHORIZED", "Access denied – missing subject credentials.")
				return
			}

			hasAccess := false
			for _, role := range claims.Roles {
				if role == "role_platform_admin" || role == "Platform Owner" {
					hasAccess = true
					break
				}
				if !isPlatformScope && (role == "role_tenant_admin" || role == "Tenant Admin") {
					hasAccess = true
					break
				}
			}

			if !hasAccess {
				for _, role := range claims.Roles {
					if scopeMatches(role, requiredScope) {
						hasAccess = true
						break
					}
				}
			}

			if !hasAccess {
				respondMiddlewareError(w, r, http.StatusForbidden, "UNAUTHORIZED", fmt.Sprintf("Access denied – missing required scope: %s", requiredScope))
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// CORSMiddleware handles Cross-Origin Resource Sharing (CORS) dynamically.
func CORSMiddleware(allowedOrigins []string) func(http.Handler) http.Handler {
	originMap := make(map[string]bool)
	for _, o := range allowedOrigins {
		originMap[strings.TrimSpace(o)] = true
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin == "" {
				next.ServeHTTP(w, r)
				return
			}

			if originMap["*"] || originMap[origin] {
				w.Header().Set("Access-Control-Allow-Origin", origin)
			} else {
				http.Error(w, "CORS origin not allowed", http.StatusForbidden)
				return
			}

			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", strings.Join([]string{
				"Accept",
				"Content-Type",
				"Content-Length",
				"Accept-Encoding",
				"Authorization",
				"X-Tenant-ID",
				"X-Brand-ID",
				"X-Correlation-ID",
			}, ", "))
			w.Header().Set("Access-Control-Max-Age", "86400")

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
