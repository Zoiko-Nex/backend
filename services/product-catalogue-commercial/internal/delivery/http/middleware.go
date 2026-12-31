package http

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/authz"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	pgstore "zoikonex/product-catalogue-commercial/internal/repository/postgres"
)

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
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

// AuthMiddleware validates the Bearer JWT issued by identity-tenancy and binds
// tenant/brand context from the verified claims (architecture rule: tenant comes
// from the token, never a header or body). The display prefixes identity-tenancy
// attaches (ten_/brnd_) are normalized to bare UUIDs for the ::uuid casts.
func AuthMiddleware(verifier *JWTVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
				respondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Missing or invalid Bearer token.")
				return
			}
			claims, err := verifier.VerifyToken(strings.TrimPrefix(authHeader, "Bearer "))
			if err != nil {
				respondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", fmt.Sprintf("Token validation failed: %s", err.Error()))
				return
			}
			ctx := context.WithValue(r.Context(), pgstore.TenantIDKey, normalizeID(claims.TenantID))
			ctx = context.WithValue(ctx, pgstore.BrandIDKey, normalizeID(claims.BrandID))
			ctx = context.WithValue(ctx, claimsContextKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// claimsCtxKey is the private context key under which AuthMiddleware stores the
// verified *JWTClaims for downstream authorization middleware (e.g. RequireScope).
type claimsCtxKey struct{}

var claimsContextKey = claimsCtxKey{}

// GetClaims returns the verified *JWTClaims bound by AuthMiddleware, or nil if
// the request did not pass through authentication.
func GetClaims(ctx context.Context) *JWTClaims {
	v, _ := ctx.Value(claimsContextKey).(*JWTClaims)
	return v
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

// RequireAnyScope lets a request through when its verified roles grant at
// least one of actions (same matching as RequireScope).
func RequireAnyScope(actions ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := GetClaims(r.Context())
			if claims == nil {
				respondError(w, r, http.StatusForbidden, "UNAUTHORIZED", "Access denied – missing subject credentials.")
				return
			}
			for _, a := range actions {
				if authz.Allows(claims.Roles, a) {
					next.ServeHTTP(w, r)
					return
				}
			}
			respondError(w, r, http.StatusForbidden, "UNAUTHORIZED", fmt.Sprintf("Access denied – missing required permission: one of %s", strings.Join(actions, ", ")))
		})
	}
}

// RequireMachineExplicitScope admits only a machine identity whose verified
// roles name action itself (issue #230). No admin role and no wildcard
// ("*", "catalogue:*") passes: being able to administer the catalogue is not
// being the service the action was granted to.
func RequireMachineExplicitScope(action string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := GetClaims(r.Context())
			if claims == nil {
				respondError(w, r, http.StatusForbidden, "UNAUTHORIZED", "Access denied – missing subject credentials.")
				return
			}
			if !strings.EqualFold(strings.TrimSpace(claims.IdentityType), machineIdentityType) {
				respondError(w, r, http.StatusForbidden, "MACHINE_CREDENTIAL_REQUIRED", "This endpoint is for service credentials only.")
				return
			}
			if !authz.AllowsExplicit(claims.Roles, action) {
				respondError(w, r, http.StatusForbidden, "UNAUTHORIZED", fmt.Sprintf("Access denied – missing required permission: %s", action))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// machineIdentityType is identity-tenancy's identity_type for a service
// account's client-credentials token.
const machineIdentityType = "Machine"

func requirePermission(action func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := GetClaims(r.Context())
			if claims == nil {
				respondError(w, r, http.StatusForbidden, "UNAUTHORIZED", "Access denied – missing subject credentials.")
				return
			}
			if need := action(r); !authz.Allows(claims.Roles, need) {
				respondError(w, r, http.StatusForbidden, "UNAUTHORIZED", fmt.Sprintf("Access denied – missing required permission: %s", need))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func GetTenantID(ctx context.Context) string {
	v, _ := ctx.Value(pgstore.TenantIDKey).(string)
	return v
}

func GetBrandID(ctx context.Context) string {
	v, _ := ctx.Value(pgstore.BrandIDKey).(string)
	return v
}

func GetCorrelationID(ctx context.Context) string {
	v, _ := ctx.Value(pgstore.CorrelationIDKey).(string)
	return v
}

func CorrelationIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		corrID := r.Header.Get("X-Correlation-ID")
		if corrID == "" {
			corrID = newUUID()
		}
		ctx := context.WithValue(r.Context(), pgstore.CorrelationIDKey, corrID)
		w.Header().Set("X-Correlation-ID", corrID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func TenantContextMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.Header.Get("X-Tenant-ID")
		brandID := r.Header.Get("X-Brand-ID")
		ctx := context.WithValue(r.Context(), pgstore.TenantIDKey, tenantID)
		ctx = context.WithValue(ctx, pgstore.BrandIDKey, brandID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if GetTenantID(r.Context()) == "" {
			respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Missing X-Tenant-ID header.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func RecoveryMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					logger.ErrorContext(r.Context(), "HTTP handler panic recovered",
						slog.String("panic", fmt.Sprintf("%v", err)),
						slog.String("stack", string(debug.Stack())),
					)
					respondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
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
			next.ServeHTTP(w, r)
			logger.InfoContext(r.Context(), "HTTP request",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Duration("duration", time.Since(start)),
				slog.String("tenant_id", GetTenantID(r.Context())),
				slog.String("correlation_id", GetCorrelationID(r.Context())),
			)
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

type gzipResponseWriter struct {
	http.ResponseWriter
	writer io.Writer
}

func (g *gzipResponseWriter) Write(b []byte) (int, error) {
	return g.writer.Write(b)
}

func GzipMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Vary", "Accept-Encoding")
		gz := gzip.NewWriter(w)
		defer gz.Close()
		next.ServeHTTP(&gzipResponseWriter{ResponseWriter: w, writer: gz}, r)
	})
}
