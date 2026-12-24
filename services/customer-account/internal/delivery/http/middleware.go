package http

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/authz"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	"zoikonex/customer-account/internal/repository/postgres"
)

type contextKey string

const claimsKey = contextKey("claims")

func GetTenantID(ctx context.Context) string      { return postgres.GetTenantID(ctx) }
func GetBrandID(ctx context.Context) string       { return postgres.GetBrandID(ctx) }
func GetCorrelationID(ctx context.Context) string { return postgres.GetCorrelationID(ctx) }

func GetClaims(ctx context.Context) *JWTClaims {
	v, _ := ctx.Value(claimsKey).(*JWTClaims)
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

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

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
		gz := gzip.NewWriter(w)
		defer gz.Close()
		next.ServeHTTP(&gzipResponseWriter{ResponseWriter: w, writer: gz}, r)
	})
}

func respondMiddlewareError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	corrID := GetCorrelationID(r.Context())
	retryable := code == "INTERNAL_ERROR" || code == "PROVIDER_TIMEOUT"
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code": code, "message": msg, "details": map[string]any{},
		"correlation_id": corrID, "retryable": retryable,
	})
}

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

func RecoveryMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					logger.ErrorContext(r.Context(), "HTTP handler panic",
						slog.String("panic", fmt.Sprintf("%v", err)),
						slog.String("stack", string(debug.Stack())),
					)
					respondMiddlewareError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.")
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
			status := http.StatusOK
			if crw, ok := w.(*customResponseWriter); ok {
				status = crw.status
			}
			logger.InfoContext(r.Context(), "HTTP request",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", status),
				slog.Duration("duration", time.Since(start)),
				slog.String("tenant_id", GetTenantID(r.Context())),
				slog.String("correlation_id", GetCorrelationID(r.Context())),
			)
		})
	}
}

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

func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if GetTenantID(r.Context()) == "" {
			respondMiddlewareError(w, r, http.StatusBadRequest, "INVALID_INPUT", "Missing mandatory X-Tenant-ID header.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// AuthMiddleware validates Bearer JWT from identity service.
// Tenant context is extracted from JWT claims, not from request body.
func AuthMiddleware(verifier *JWTVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
				respondMiddlewareError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Missing or invalid Bearer token.")
				return
			}
			claims, err := verifier.VerifyToken(strings.TrimPrefix(authHeader, "Bearer "))
			if err != nil {
				respondMiddlewareError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", fmt.Sprintf("Token validation failed: %s", err.Error()))
				return
			}
			// Tenant context comes from JWT — architecture rule: never from request body.
			// identity-tenancy issues prefixed identifiers (ten_<uuid>, brnd_<uuid>);
			// our tables store and cast bare UUIDs, so normalize before propagating.
			ctx := context.WithValue(r.Context(), claimsKey, claims)
			// Kept so calls made on the caller's behalf (the KYC check on
			// activation) carry the caller's own identity, never a service one.
			ctx = contextkeys.WithBearerToken(ctx, strings.TrimPrefix(authHeader, "Bearer "))
			ctx = context.WithValue(ctx, postgres.TenantIDKey, normalizeID(claims.TenantID))
			ctx = context.WithValue(ctx, postgres.BrandIDKey, normalizeID(claims.BrandID))
			if crw, ok := w.(*customResponseWriter); ok {
				crw.ctx = ctx
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func RequireRole(role string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := GetClaims(r.Context())
			if claims == nil {
				respondMiddlewareError(w, r, http.StatusForbidden, "UNAUTHORIZED", "Missing subject credentials.")
				return
			}
			for _, roleVal := range claims.Roles {
				if roleVal == "role_tenant_admin" || roleVal == "role_platform_admin" || roleVal == role {
					next.ServeHTTP(w, r)
					return
				}
			}
			respondMiddlewareError(w, r, http.StatusForbidden, "UNAUTHORIZED", fmt.Sprintf("Missing required role: %s", role))
		})
	}
}

// RequireScope lets a request through only when its verified roles grant
// action exactly or by wildcard ("prefix:*", "*"); tenant and platform admins
// pass. It uses the shared platform check (backend #117), so a role that only
// mentions a word, or a read grant on a write route, no longer passes.
func RequireScope(action string) func(http.Handler) http.Handler {
	return requirePermission(func(*http.Request) string { return action })
}

// RequireExplicitScope needs action granted by name: no admin role and no
// wildcard passes (authz.AllowsExplicit). For Safe Connections, whose records
// only a trained, chosen handler may see.
func RequireExplicitScope(action string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := GetClaims(r.Context())
			if claims == nil || !authz.AllowsExplicit(claims.Roles, action) {
				respondMiddlewareError(w, r, http.StatusForbidden, "UNAUTHORIZED",
					fmt.Sprintf("Access denied – this needs %s granted by name; administrator roles do not include it.", action))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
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
				respondMiddlewareError(w, r, http.StatusForbidden, "UNAUTHORIZED", "Access denied – missing subject credentials.")
				return
			}
			if need := action(r); !authz.Allows(claims.Roles, need) {
				respondMiddlewareError(w, r, http.StatusForbidden, "UNAUTHORIZED", fmt.Sprintf("Access denied – missing required permission: %s", need))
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
