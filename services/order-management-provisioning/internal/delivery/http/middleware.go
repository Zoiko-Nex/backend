package http

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"zoikonex/order-management-provisioning/internal/customeraccount"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

type claimsContextKey string

const claimsKey claimsContextKey = "jwt_claims"

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// normalizeID strips identity-tenancy display prefixes (ten_, brnd_, usr_) so the
// identifier can be cast to ::uuid by the repositories.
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
// token, never a header).
func AuthMiddleware(verifier *JWTVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
				respondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Missing or invalid Bearer token.")
				return
			}
			token := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
			claims, err := verifier.VerifyToken(token)
			if err != nil {
				respondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", fmt.Sprintf("Token validation failed: %s", err.Error()))
				return
			}

			tenantID, brandID := resolveTenantAndBrand(claims, r.Header.Get("X-Tenant-ID"), r.Header.Get("X-Brand-ID"))

			ctx := customeraccount.WithBearerToken(r.Context(), token)
			ctx = customeraccount.WithVerifiedTenantID(ctx, claims.TenantID)
			ctx = context.WithValue(ctx, pgstore.TenantIDKey, tenantID)
			ctx = context.WithValue(ctx, pgstore.BrandIDKey, brandID)
			ctx = context.WithValue(ctx, claimsKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// resolveTenantAndBrand decides which tenant/brand a request operates on.
// Default: the caller's own verified JWT claims - safe for every ordinary
// caller regardless of what headers they send. The one deliberate exception:
// a platform-wide role (see isPlatformLevelRole) may override via
// X-Tenant-ID/X-Brand-ID to operate on a DIFFERENT tenant, for the platform
// console's cross-tenant activity view. This is an explicit opt-in override
// gated on a verified claim, not a default-trust-the-header model - that
// model's original version in identity-tenancy was the source of a real
// cross-tenant data leak, fixed earlier this session.
func resolveTenantAndBrand(claims *JWTClaims, headerTenant, headerBrand string) (tenantID, brandID string) {
	tenantID = normalizeID(claims.TenantID)
	brandID = normalizeID(claims.BrandID)

	if headerTenant != "" && isPlatformLevelRole(claims.Roles) {
		tenantID = normalizeID(headerTenant)
		if headerBrand != "" {
			brandID = normalizeID(headerBrand)
		}
	}
	return tenantID, brandID
}

// isPlatformLevelRole mirrors identity-tenancy's helper of the same name.
// Deliberately narrower than RequireScope's admin-bypass list: only a
// platform-wide role may direct this service to operate on a tenant other
// than the caller's own JWT tenant_id. role_tenant_admin does NOT qualify,
// since by definition it is scoped to that admin's own tenant.
func isPlatformLevelRole(roles []string) bool {
	for _, role := range roles {
		if role == "role_platform_admin" || role == "Platform Owner" {
			return true
		}
	}
	return false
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

// GetClaims returns the verified JWT claims bound by AuthMiddleware, or nil.
func GetClaims(ctx context.Context) *JWTClaims {
	v, _ := ctx.Value(claimsKey).(*JWTClaims)
	return v
}

// RequireScope asserts the authenticated subject holds the required scope/role.
func RequireScope(requiredScope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := GetClaims(r.Context())
			if claims == nil {
				respondError(w, r, http.StatusForbidden, "UNAUTHORIZED", "Access denied – missing subject credentials.")
				return
			}
			if !claimsHaveScope(claims, requiredScope) {
				respondError(w, r, http.StatusForbidden, "UNAUTHORIZED", fmt.Sprintf("Access denied – missing required scope: %s", requiredScope))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// claimsHaveScope is RequireScope's access rule, shared with AuthenticateBearer
// so HTTP and gRPC grant exactly the same access.
func claimsHaveScope(claims *JWTClaims, requiredScope string) bool {
	for _, role := range claims.Roles {
		if role == "role_tenant_admin" || role == "role_platform_admin" || role == "Platform Owner" || role == "Tenant Admin" {
			return true
		}
	}
	for _, role := range claims.Roles {
		if strings.Contains(strings.ToLower(role), strings.ToLower(requiredScope)) {
			return true
		}
	}
	return false
}

var (
	// ErrMissingTenantClaim: the token verified but names no tenant to act for.
	ErrMissingTenantClaim = errors.New("verified token carries no tenant")
	// ErrMissingScope: the token verified but lacks the required scope.
	ErrMissingScope = errors.New("token lacks the required scope")
)

// AuthenticateBearer is the transport-neutral form of the HTTP tenant chain
// (AuthMiddleware → RequireScope → RequireTenantID), for transports without
// http.Request, i.e. gRPC. It verifies an identity-tenancy RS256 token and
// resolves the tenant/brand with resolveTenantAndBrand, so the same rules apply:
// the tenant is the verified claim, and headerTenant/headerBrand are honoured only
// for a verified platform-level role (the existing platform-admin override).
func AuthenticateBearer(verifier *JWTVerifier, token, requiredScope, headerTenant, headerBrand string) (tenantID, brandID string, err error) {
	if verifier == nil {
		return "", "", errors.New("no token verifier configured")
	}
	claims, err := verifier.VerifyToken(token)
	if err != nil {
		return "", "", err
	}
	if !claimsHaveScope(claims, requiredScope) {
		return "", "", ErrMissingScope
	}
	tenantID, brandID = resolveTenantAndBrand(claims, headerTenant, headerBrand)
	if tenantID == "" {
		return "", "", ErrMissingTenantClaim
	}
	return tenantID, brandID, nil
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
