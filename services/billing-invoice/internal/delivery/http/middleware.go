package http

import (
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/zoiko/zoikonex/packages/platform/authz"
	"github.com/zoiko/zoikonex/packages/platform/contextkeys"
)

type claimsKey struct{}

func withClaims(ctx context.Context, claims *JWTClaims) context.Context {
	return context.WithValue(ctx, claimsKey{}, claims)
}

// GetClaims returns the verified JWT claims attached by AuthMiddleware, or nil.
func GetClaims(r *http.Request) *JWTClaims {
	v, _ := r.Context().Value(claimsKey{}).(*JWTClaims)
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
// tenant/brand context from its claims — architecture rule: tenant context comes
// from the JWT, never from a request header or body. identity-tenancy mints
// prefixed identifiers (ten_<uuid>, brnd_<uuid>); we normalize them to the bare
// UUIDs the billing.* tables store and cast.
func AuthMiddleware(verifier *JWTVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
				writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "missing or invalid Bearer token")
				return
			}
			rawToken := strings.TrimPrefix(authHeader, "Bearer ")
			claims, err := verifier.VerifyToken(rawToken)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "token validation failed: "+err.Error())
				return
			}
			ctx := contextkeys.WithTenantID(r.Context(), normalizeID(claims.TenantID))
			if claims.BrandID != "" {
				ctx = contextkeys.WithBrandID(ctx, normalizeID(claims.BrandID))
			}
			if claims.Sub != "" {
				ctx = contextkeys.WithActor(ctx, claims.Sub, claims.IdentityType)
			}
			ctx = withClaims(ctx, claims)
			ctx = contextkeys.WithBearerToken(ctx, rawToken)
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
			claims := GetClaims(r)
			if claims == nil {
				writeError(w, http.StatusForbidden, "UNAUTHORIZED", "access denied – missing subject credentials")
				return
			}
			if need := action(r); !authz.Allows(claims.Roles, need) {
				writeError(w, http.StatusForbidden, "UNAUTHORIZED", "access denied – missing required permission: "+need)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

var gzipPool = sync.Pool{
	New: func() interface{} {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

type gzipResponseWriter struct {
	io.Writer
	http.ResponseWriter
}

func (w gzipResponseWriter) Write(b []byte) (int, error) {
	return w.Writer.Write(b)
}

// GzipMiddleware applies best-speed compression to JSON payloads.
func GzipMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}

		w.Header().Set("Content-Encoding", "gzip")
		gz := gzipPool.Get().(*gzip.Writer)
		defer gzipPool.Put(gz)

		gz.Reset(w)
		defer gz.Close()

		next.ServeHTTP(gzipResponseWriter{Writer: gz, ResponseWriter: w}, r)
	})
}

// customerRecords guards a route that shows customers' bills, payments, orders
// or usage: only for staff who work on them without the customer, and services.
func customerRecords(logger *slog.Logger) func(http.Handler) http.Handler {
	return authz.RequireRecords(logger, func(r *http.Request) authz.Reader {
		c := GetClaims(r)
		if c == nil {
			return authz.Reader{}
		}
		return authz.Reader{Subject: c.Sub, IdentityType: c.IdentityType, TenantID: c.TenantID, Roles: c.Roles}
	}, func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusForbidden, authz.RecordRefused, authz.RecordRefusedMessage)
	})
}
