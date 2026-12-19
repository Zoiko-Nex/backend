package http

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/authz"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	pgstore "zoikonex/reporting-regulatory/internal/repository/postgres"
)

type contextKey string

const (
	claimsCtxKey contextKey = "claims"
)

// IdempotencyStore is the interface the idempotency middleware depends on.
type IdempotencyStore interface {
	Exists(ctx context.Context, key string) (bool, error)
	Set(ctx context.Context, key string, ttl time.Duration) error
}

type customResponseWriter struct {
	http.ResponseWriter
	ctx    context.Context
	status int
}

func (crw *customResponseWriter) WriteHeader(code int) {
	crw.status = code
	crw.ResponseWriter.WriteHeader(code)
}

func GetTenantID(ctx context.Context) string      { return pgstore.GetTenantID(ctx) }
func GetBrandID(ctx context.Context) string       { return pgstore.GetBrandID(ctx) }
func GetCorrelationID(ctx context.Context) string { return pgstore.GetCorrelationID(ctx) }

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// normalizeID strips identity-tenancy display prefixes so the value can be
// cast to ::uuid by the repositories.
func normalizeID(id string) string {
	for _, prefix := range []string{"ten_", "brnd_", "brand_", "usr_", "user_"} {
		if strings.HasPrefix(id, prefix) {
			return strings.TrimPrefix(id, prefix)
		}
	}
	return id
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, r *http.Request, code int, errCode, msg string, retryable bool) {
	writeJSON(w, code, map[string]any{
		"code":           errCode,
		"message":        msg,
		"details":        map[string]any{},
		"correlation_id": GetCorrelationID(r.Context()),
		"retryable":      retryable,
	})
}

// CorrelationIDMiddleware generates or propagates X-Correlation-ID.
func CorrelationIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		corrID := r.Header.Get("X-Correlation-ID")
		if corrID == "" {
			corrID = newUUID()
		}
		ctx := context.WithValue(r.Context(), pgstore.CorrelationIDKey, corrID)
		w.Header().Set("X-Correlation-ID", corrID)
		crw := &customResponseWriter{ResponseWriter: w, ctx: ctx, status: http.StatusOK}
		next.ServeHTTP(crw, r.WithContext(ctx))
	})
}

// RecoveryMiddleware catches panics and returns 500.
func RecoveryMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					logger.Error("HTTP handler panic",
						slog.String("panic", fmt.Sprintf("%v", err)),
						slog.String("stack", string(debug.Stack())),
					)
					writeError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected error occurred.", true)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// LoggingMiddleware logs every request.
func LoggingMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			next.ServeHTTP(w, r)
			status := http.StatusOK
			if crw, ok := w.(*customResponseWriter); ok {
				status = crw.status
			}
			logger.Info("HTTP request",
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

// AuthMiddleware validates the Bearer JWT and binds tenant/brand from claims.
// Architecture rule: tenant comes from the token, never from a header.
func AuthMiddleware(verifier *JWTVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
				writeError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "missing or invalid Bearer token", false)
				return
			}
			claims, err := verifier.VerifyToken(strings.TrimPrefix(authHeader, "Bearer "))
			if err != nil {
				writeError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", fmt.Sprintf("token validation failed: %s", err.Error()), false)
				return
			}
			tenantID := normalizeID(claims.TenantID)
			brandID := normalizeID(claims.BrandID)
			ctx := context.WithValue(r.Context(), pgstore.TenantIDKey, tenantID)
			ctx = context.WithValue(ctx, pgstore.BrandIDKey, brandID)
			ctx = context.WithValue(ctx, claimsCtxKey, claims)
			// Kept so reads made on the caller's behalf (the FCC SIM-change
			// record's sources) carry the caller's own identity.
			ctx = contextkeys.WithBearerToken(ctx, strings.TrimPrefix(authHeader, "Bearer "))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireTenantID rejects requests that have no tenant in context.
func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if GetTenantID(r.Context()) == "" {
			writeError(w, r, http.StatusBadRequest, "MISSING_TENANT_ID", "tenant context is required", false)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// IdempotencyMiddleware checks Idempotency-Key header on mutating requests.
func IdempotencyMiddleware(store IdempotencyStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet || r.Method == http.MethodOptions {
				next.ServeHTTP(w, r)
				return
			}
			key := r.Header.Get("Idempotency-Key")
			if key == "" {
				next.ServeHTTP(w, r)
				return
			}
			exists, err := store.Exists(r.Context(), key)
			if err != nil {
				writeError(w, r, http.StatusInternalServerError, "IDEMPOTENCY_CHECK_FAILED", "failed to check idempotency key", true)
				return
			}
			if exists {
				writeError(w, r, http.StatusConflict, "IDEMPOTENCY_KEY_USED", "request with this idempotency key has already been processed", false)
				return
			}
			if err := store.Set(r.Context(), key, 24*time.Hour); err != nil {
				writeError(w, r, http.StatusInternalServerError, "IDEMPOTENCY_SET_FAILED", "failed to record idempotency key", true)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CORSMiddleware sets CORS headers for allowed origins.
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

// actorOf names the caller for audit fields.
func actorOf(r *http.Request) string {
	if c, ok := r.Context().Value(claimsCtxKey).(*JWTClaims); ok && c != nil {
		if c.Email != "" {
			return c.Email
		}
		return c.Sub
	}
	return ""
}

func requestRoles(r *http.Request) []string {
	if c, ok := r.Context().Value(claimsCtxKey).(*JWTClaims); ok && c != nil {
		return c.Roles
	}
	return nil
}

func denyAction(w http.ResponseWriter, r *http.Request, action string) {
	writeError(w, r, http.StatusForbidden, "FORBIDDEN", "access denied – missing permission: "+action, false)
}

// requireAction guards a route with a reporting action (reporting:read / reporting:write).
func requireAction(action string, h http.HandlerFunc) http.Handler {
	return authz.RequireAction(action, requestRoles, denyAction)(h)
}
