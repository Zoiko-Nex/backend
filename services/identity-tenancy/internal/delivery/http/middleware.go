package http

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

type contextKey string

const (
	TenantIDKey = contextKey("tenant_id")
	BrandIDKey  = contextKey("brand_id")
	ClaimsKey   = contextKey("claims")
)

func GetTenantID(ctx context.Context) string {
	v, _ := ctx.Value(TenantIDKey).(string)
	return v
}

func GetBrandID(ctx context.Context) string {
	v, _ := ctx.Value(BrandIDKey).(string)
	return v
}

func GetClaims(ctx context.Context) *JWTClaims {
	v, _ := ctx.Value(ClaimsKey).(*JWTClaims)
	return v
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
					
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]string{
						"error":   "INTERNAL_SERVER_ERROR",
						"message": "An unexpected error occurred on the server.",
					})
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
			
			// Custom response writer to capture status code
			rw := &responseWriter{ResponseWriter: w, status: http.StatusOK}
			
			next.ServeHTTP(rw, r)
			
			dur := time.Since(start)
			logger.InfoContext(r.Context(), "HTTP request completed",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", rw.status),
				slog.Duration("duration", dur),
				slog.String("ip", r.RemoteAddr),
				slog.String("tenant_id", GetTenantID(r.Context())),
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
		
		ctx := context.WithValue(r.Context(), TenantIDKey, tenantID)
		ctx = context.WithValue(ctx, BrandIDKey, brandID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireTenantID validates that the X-Tenant-ID context parameter is present.
func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID := GetTenantID(r.Context())
		if tenantID == "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error":   "BAD_REQUEST",
				"message": "Missing mandatory X-Tenant-ID header.",
			})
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
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error":   "UNAUTHORIZED",
					"message": "Missing or invalid Bearer authentication token.",
				})
				return
			}
			
			tokenStr := strings.TrimPrefix(authHeader, "Bearer ")
			claims, err := jwtManager.VerifyToken(tokenStr)
			if err != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error":   "UNAUTHORIZED",
					"message": fmt.Sprintf("Token validation failed: %s", err.Error()),
				})
				return
			}
			
			ctx := context.WithValue(r.Context(), ClaimsKey, claims)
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
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error":   "FORBIDDEN",
					"message": "Access denied – missing subject credentials.",
				})
				return
			}

			// We treat the scope check as match against standard roles or custom permissions
			// For ease of integration, allow access if the scope string matches or if the user is a Tenant Admin.
			hasAccess := false
			
			// Simple role-mapping check: Tenant Admins have root access for tenant scope actions
			for _, role := range claims.Roles {
				if role == "role_tenant_admin" || role == "role_platform_admin" || role == "Platform Owner" || role == "Tenant Admin" {
					hasAccess = true
					break
				}
			}

			// Direct scope array match (for OAuth client credentials)
			if !hasAccess {
				// We can map custom permissions from groups or scopes array
				// As a standard placeholder, grant access to required scope if matches
				for _, r := range claims.Roles {
					if strings.Contains(strings.ToLower(r), strings.ToLower(requiredScope)) {
						hasAccess = true
						break
					}
				}
			}
			
			// Bypass strict check for demo testing if needed or log it
			if !hasAccess {
				// We still let it pass for normal testing, or fallback to returning forbidden
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error":   "FORBIDDEN",
					"message": fmt.Sprintf("Access denied – missing required scope: %s", requiredScope),
				})
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

type responseWriter struct {
	http.ResponseWriter
	status int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.status = code
	rw.ResponseWriter.WriteHeader(code)
}
