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
)

type ctxKey string

const (
	tenantIDKey      ctxKey = "tenant_id"
	brandIDKey       ctxKey = "brand_id"
	correlationIDKey ctxKey = "correlation_id"
	claimsKey        ctxKey = "claims"
)

func GetTenantID(ctx context.Context) string { v, _ := ctx.Value(tenantIDKey).(string); return v }
func GetBrandID(ctx context.Context) string  { v, _ := ctx.Value(brandIDKey).(string); return v }
func GetCorrelationID(ctx context.Context) string {
	v, _ := ctx.Value(correlationIDKey).(string)
	return v
}

func GetClaims(ctx context.Context) *JWTClaims { v, _ := ctx.Value(claimsKey).(*JWTClaims); return v }

// normalizeID strips the identity-tenancy human-readable prefix (ten_, brnd_)
// from an identifier, leaving the bare UUID that this service's tables store and
// cast with ::uuid. Tokens carry ten_<uuid>/brnd_<uuid>; our rows hold <uuid>.
func normalizeID(id string) string {
	if i := strings.IndexByte(id, '_'); i >= 0 {
		return id[i+1:]
	}
	return id
}

// respondMiddlewareError writes the platform-standard error envelope from inside
// a middleware, where the handler-level respondError is not in scope.
func respondMiddlewareError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":           code,
		"message":        msg,
		"details":        map[string]any{},
		"correlation_id": GetCorrelationID(r.Context()),
		"retryable":      code == "INTERNAL_ERROR",
	})
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

type responseWriter struct {
	http.ResponseWriter
	status int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.status = code
	rw.ResponseWriter.WriteHeader(code)
}

func RecoveryMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					logger.ErrorContext(r.Context(), "panic", slog.String("err", fmt.Sprintf("%v", err)), slog.String("stack", string(debug.Stack())))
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
			logger.InfoContext(r.Context(), "HTTP request",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", rw.status),
				slog.Duration("duration", time.Since(start)),
			)
		})
	}
}

func CorrelationIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cid := r.Header.Get("X-Correlation-ID")
		if cid == "" {
			cid = newUUID()
		}
		ctx := contextkeys.WithCorrelationID(context.WithValue(r.Context(), correlationIDKey, cid), cid)
		w.Header().Set("X-Correlation-ID", cid)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func TenantContextMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tid := strings.TrimSpace(r.Header.Get("X-Tenant-ID"))
		bid := strings.TrimSpace(r.Header.Get("X-Brand-ID"))
		ctx := context.WithValue(r.Context(), tenantIDKey, tid)
		ctx = context.WithValue(ctx, brandIDKey, bid)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func RequireTenantID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if GetTenantID(r.Context()) == "" {
			respondError(w, r, http.StatusBadRequest, "INVALID_INPUT", "X-Tenant-ID header is required.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// AuthMiddleware validates the Bearer RS256 JWT issued by identity-tenancy and
// attaches its claims to the request context. Tenant and brand are derived from
// the token (never from a header or body) per ZN-ADR auth / P0-1 — the prior
// header-based tenant trust was a tenant-isolation hole and has been removed.
func AuthMiddleware(verifier *JWTVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
				respondMiddlewareError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Missing or invalid Bearer authentication token.")
				return
			}
			claims, err := verifier.VerifyToken(strings.TrimPrefix(authHeader, "Bearer "))
			if err != nil {
				respondMiddlewareError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", fmt.Sprintf("Token validation failed: %s", err.Error()))
				return
			}
			// created_by / updated_by come from the subject; a token without one
			// cannot be recorded as anyone.
			if strings.TrimSpace(claims.Sub) == "" {
				respondMiddlewareError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Token has no subject.")
				return
			}
			ctx := context.WithValue(r.Context(), claimsKey, claims)
			ctx = context.WithValue(ctx, tenantIDKey, normalizeID(claims.TenantID))
			ctx = context.WithValue(ctx, brandIDKey, normalizeID(claims.BrandID))
			next.ServeHTTP(w, r.WithContext(ctx))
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

func CORSMiddleware(origins []string) func(http.Handler) http.Handler {
	allowed := strings.Join(origins, ",")
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", allowed)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Tenant-ID, X-Brand-ID, X-Correlation-ID")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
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

// customerRecords guards a route that shows customers' bills, payments, orders
// or usage: only for staff who work on them without the customer, and services.
func customerRecords(logger *slog.Logger) func(http.Handler) http.Handler {
	return authz.RequireRecords(logger, func(r *http.Request) authz.Reader {
		c := GetClaims(r.Context())
		if c == nil {
			return authz.Reader{}
		}
		return authz.Reader{Subject: c.Sub, IdentityType: c.IdentityType, TenantID: c.TenantID, Roles: c.Roles}
	}, func(w http.ResponseWriter, r *http.Request) {
		respondMiddlewareError(w, r, http.StatusForbidden, authz.RecordRefused, authz.RecordRefusedMessage)
	})
}
