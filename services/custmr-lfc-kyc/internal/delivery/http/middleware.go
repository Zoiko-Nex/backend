package http

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

type tenantKey struct{}
type brandKey struct{}
type correlationKey struct{}
type claimsKey struct{}

// GetClaims returns the verified JWT claims attached by AuthMiddleware, or nil.
func GetClaims(ctx context.Context) *JWTClaims {
	v, _ := ctx.Value(claimsKey{}).(*JWTClaims)
	return v
}

// normalizeID strips the identity-tenancy display prefixes (ten_, brnd_, usr_,
// brand_) from an identifier so it can be cast to ::uuid by the repositories.
// A bare UUID (or any value without a known prefix) is returned unchanged.
func normalizeID(id string) string {
	for _, prefix := range []string{"ten_", "brnd_", "brand_", "usr_", "user_"} {
		if strings.HasPrefix(id, prefix) {
			return strings.TrimPrefix(id, prefix)
		}
	}
	return id
}

// AuthMiddleware validates the Bearer JWT issued by identity-tenancy and derives
// tenant/brand context from its claims — architecture rule: tenant context is
// taken from the JWT, never from a request header or body. identity-tenancy mints
// prefixed identifiers (ten_<uuid>, brnd_<uuid>); we normalize them to the bare
// UUIDs the kyc.* tables store and cast.
func AuthMiddleware(verifier *JWTVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
				respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "missing or invalid Bearer token")
				return
			}
			claims, err := verifier.VerifyToken(strings.TrimPrefix(authHeader, "Bearer "))
			if err != nil {
				respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "token validation failed: "+err.Error())
				return
			}
			ctx := context.WithValue(r.Context(), claimsKey{}, claims)
			ctx = context.WithValue(ctx, tenantKey{}, normalizeID(claims.TenantID))
			if claims.BrandID != "" {
				ctx = context.WithValue(ctx, brandKey{}, normalizeID(claims.BrandID))
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireScope asserts the authenticated subject holds the required scope/role.
// Tenant and platform admins pass every check; otherwise a role substring match
// against the required scope is required. Mirrors identity-tenancy's gate.
func RequireScope(requiredScope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := GetClaims(r.Context())
			if claims == nil {
				respondError(w, http.StatusForbidden, "UNAUTHORIZED", "access denied – missing subject credentials")
				return
			}

			hasAccess := false
			for _, role := range claims.Roles {
				if role == "role_tenant_admin" || role == "role_platform_admin" || role == "Platform Owner" || role == "Tenant Admin" {
					hasAccess = true
					break
				}
			}
			if !hasAccess {
				for _, role := range claims.Roles {
					if strings.Contains(strings.ToLower(role), strings.ToLower(requiredScope)) {
						hasAccess = true
						break
					}
				}
			}

			if !hasAccess {
				respondError(w, http.StatusForbidden, "UNAUTHORIZED", "access denied – missing required scope: "+requiredScope)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func CorrelationIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cid := r.Header.Get("X-Correlation-ID")
		if cid == "" {
			b := make([]byte, 16)
			_, _ = rand.Read(b)
			b[6] = (b[6] & 0x0f) | 0x40
			b[8] = (b[8] & 0x3f) | 0x80
			cid = fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
		}
		ctx := context.WithValue(r.Context(), correlationKey{}, cid)
		w.Header().Set("X-Correlation-ID", cid)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func TenantContextMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.Header.Get("X-Tenant-ID")
		auth := r.Header.Get("Authorization")

		// Fallback for dev-tokens: "Bearer dev-token-for-UUID"
		if tenantID == "" && auth != "" {
			if strings.HasPrefix(auth, "Bearer dev-token-for-") {
				tenantID = strings.TrimPrefix(auth, "Bearer dev-token-for-")
			}
		}

		slog.Info("tenant extraction", "header_tid", r.Header.Get("X-Tenant-ID"), "auth_header", auth, "extracted_tid", tenantID)

		if tenantID != "" {
			ctx := context.WithValue(r.Context(), tenantKey{}, tenantID)
			if brandID := r.Header.Get("X-Brand-ID"); brandID != "" {
				ctx = context.WithValue(ctx, brandKey{}, brandID)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Context().Value(tenantKey{}).(string); !ok {
			respondError(w, http.StatusUnauthorized, "MISSING_TENANT", "X-Tenant-ID header or Bearer dev-token is required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func RecoveryMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					logger.Error("http panic recovered", "path", r.URL.Path, "panic", rec, "stack", string(debug.Stack()))
					respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "an unexpected error occurred")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

func LoggingMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rw := &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}
			next.ServeHTTP(rw, r)
			logger.Info("http request",
				"method", r.Method,
				"path", r.URL.Path,
				"status", rw.statusCode,
				"duration_ms", time.Since(start).Milliseconds(),
			)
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
