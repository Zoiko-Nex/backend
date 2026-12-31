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

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/usage-ingestion-mediation/internal/repository/postgres"
)

type contextKey string

const (
	tenantIDCtxKey      contextKey = "tenant_id"
	brandIDCtxKey       contextKey = "brand_id"
	correlationIDCtxKey contextKey = "correlation_id"
)

// IdempotencyStore defines the interface for idempotency key lookups.
type IdempotencyStore interface {
	Exists(ctx context.Context, key string) (bool, error)
	Set(ctx context.Context, key string, ttl time.Duration) error
}

// GetTenantID returns the tenant identifier bound by AuthMiddleware.
func GetTenantID(ctx context.Context) string {
	v, _ := ctx.Value(tenantIDCtxKey).(string)
	return v
}

// GetBrandID returns the brand identifier bound by AuthMiddleware.
func GetBrandID(ctx context.Context) string {
	v, _ := ctx.Value(brandIDCtxKey).(string)
	return v
}

// GetCorrelationID returns the correlation id set by CorrelationIDMiddleware.
func GetCorrelationID(ctx context.Context) string {
	v, _ := ctx.Value(correlationIDCtxKey).(string)
	return v
}

func getTenantIDFromCtx(ctx context.Context) string {
	v, _ := ctx.Value(tenantIDCtxKey).(string)
	return v
}

func getBrandIDFromCtx(ctx context.Context) string {
	v, _ := ctx.Value(brandIDCtxKey).(string)
	return v
}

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

func LoggingMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rw := &responseWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rw, r)
			dur := time.Since(start)

			attrs := []any{
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", rw.status),
				slog.Duration("duration", dur),
			}
			if rw.status >= 400 {
				logger.WarnContext(r.Context(), "HTTP request completed", attrs...)
			} else {
				logger.InfoContext(r.Context(), "HTTP request completed", attrs...)
			}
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

func CorrelationIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Correlation-Id")
		if id == "" {
			id = generateUUID()
		}
		w.Header().Set("X-Correlation-Id", id)
		ctx := context.WithValue(r.Context(), correlationIDCtxKey, id)
		ctx = context.WithValue(ctx, postgres.CorrelationIDKey, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// TenantContextMiddleware reads tenant/brand from headers. Used in tests and
// dev flows that don't carry a full JWT. Protected production routes use
// AuthMiddleware instead (architecture rule: tenant comes from the token).
func TenantContextMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.Header.Get("X-Tenant-Id")
		brandID := r.Header.Get("X-Brand-Id")
		ctx := context.WithValue(r.Context(), tenantIDCtxKey, tenantID)
		ctx = context.WithValue(ctx, brandIDCtxKey, brandID)
		ctx = context.WithValue(ctx, postgres.TenantIDKey, tenantID)
		ctx = context.WithValue(ctx, postgres.BrandIDKey, brandID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" || r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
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
// tenant/brand from the verified claims (architecture rule: tenant comes from the
// token, never a header). It populates both the local context keys and the
// repository context keys.
func AuthMiddleware(verifier *JWTVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/health" || r.URL.Path == "/healthz" {
				next.ServeHTTP(w, r)
				return
			}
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
			ctx = context.WithValue(ctx, rolesCtxKey, claims.Roles)
			ctx = context.WithValue(ctx, recordReader{}, authz.Reader{Subject: claims.Sub, IdentityType: claims.IdentityType, TenantID: tenantID, Roles: claims.Roles})
			ctx = context.WithValue(ctx, actorKey{}, claims.Sub)
			// Kept so reads made on the caller's behalf (carrier usage) carry
			// the caller's own identity.
			ctx = contextkeys.WithBearerToken(ctx, strings.TrimPrefix(authHeader, "Bearer "))
			ctx = context.WithValue(ctx, postgres.TenantIDKey, tenantID)
			ctx = context.WithValue(ctx, postgres.BrandIDKey, brandID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func CORSMiddleware(allowedOrigins []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			for _, o := range allowedOrigins {
				if o == "*" || strings.EqualFold(o, origin) {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					break
				}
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
				writeError(w, http.StatusInternalServerError, "IDEMPOTENCY_CHECK_FAILED", "failed to check idempotency key", true)
				return
			}
			if exists {
				writeJSON(w, http.StatusConflict, map[string]string{
					"code":    "IDEMPOTENCY_KEY_USED",
					"message": "request with this idempotency key has already been processed",
				})
				return
			}
			if err := store.Set(r.Context(), key, 24*time.Hour); err != nil {
				writeError(w, http.StatusInternalServerError, "IDEMPOTENCY_SET_FAILED", "failed to record idempotency key", true)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// PingHandler is used by the /healthz endpoint to verify DB connectivity.
func PingHandler(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "degraded", "service": "usage-ingestion-mediation"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": "usage-ingestion-mediation"})
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, errCode, msg string, retryable bool) {
	writeErrorEnvelope(w, "", code, errCode, msg, retryable)
}

// writeErrorCtx emits the error envelope with the correlation id from the request.
func writeErrorCtx(w http.ResponseWriter, r *http.Request, code int, errCode, msg string, retryable bool) {
	writeErrorEnvelope(w, GetCorrelationID(r.Context()), code, errCode, msg, retryable)
}

// writeErrorEnvelope emits the mandated platform error envelope (CLAUDE.md §9):
// {code, message, details, correlation_id, retryable}.
func writeErrorEnvelope(w http.ResponseWriter, correlationID string, code int, errCode, msg string, retryable bool) {
	writeJSON(w, code, map[string]any{
		"code":           errCode,
		"message":        msg,
		"details":        map[string]any{},
		"correlation_id": correlationID,
		"retryable":      retryable,
	})
}

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// rolesCtxKey carries the verified token's roles claim.
type rolesKey struct{}

var rolesCtxKey = rolesKey{}

func requestRoles(r *http.Request) []string {
	roles, _ := r.Context().Value(rolesCtxKey).([]string)
	return roles
}

func denyAction(w http.ResponseWriter, r *http.Request, action string) {
	writeErrorCtx(w, r, http.StatusForbidden, "FORBIDDEN", "access denied – missing permission: "+action, false)
}

// requireAction guards a route with a usage action (usage:read / usage:write).
func requireAction(action string, h http.HandlerFunc) http.Handler {
	return authz.RequireAction(action, requestRoles, denyAction)(h)
}

// actorOf returns the authenticated caller (the token's sub) recorded as
// created_by / updated_by. It is never taken from the request body, which let
// any caller name anyone. AuthMiddleware refuses a token without a subject.
type actorKey struct{}

func actorOf(r *http.Request) string {
	a, _ := r.Context().Value(actorKey{}).(string)
	return a
}

// recordReader carries who asks, for customerRecords.
type recordReader struct{}

// customerRecords guards a route that shows customers' usage or balances: only
// for staff who work on them without the customer, and services.
func customerRecords(logger *slog.Logger) func(http.Handler) http.Handler {
	return authz.RequireRecords(logger, func(r *http.Request) authz.Reader {
		by, _ := r.Context().Value(recordReader{}).(authz.Reader)
		return by
	}, func(w http.ResponseWriter, r *http.Request) {
		writeErrorCtx(w, r, http.StatusForbidden, authz.RecordRefused, authz.RecordRefusedMessage, false)
	})
}
