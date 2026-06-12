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

// TenantContextMiddleware extracts X-Tenant-ID and X-Brand-ID from headers.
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

// RequireScope asserts that the authenticated user possesses the required OAuth scope or role.
func RequireScope(requiredScope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := GetClaims(r.Context())
			if claims == nil {
				respondMiddlewareError(w, r, http.StatusForbidden, "UNAUTHORIZED", "Access denied – missing subject credentials.")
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
				for _, r := range claims.Roles {
					if strings.Contains(strings.ToLower(r), strings.ToLower(requiredScope)) {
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
