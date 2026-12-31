package http

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/authz"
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
			// The verified subject is the actor every usecase records. It is
			// taken from the token, so a caller cannot act as someone else.
			ctx = pgstore.WithActorID(ctx, claims.Sub)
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
				respondError(w, r, http.StatusForbidden, "UNAUTHORIZED", "Access denied – missing subject credentials.")
				return
			}
			if need := action(r); !claimsAllow(claims, need) {
				respondError(w, r, http.StatusForbidden, "UNAUTHORIZED", fmt.Sprintf("Access denied – missing required permission: %s", need))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// claimsAllow is the access rule shared by HTTP and gRPC (AuthenticateBearer),
// so both grant exactly the same access.
func claimsAllow(claims *JWTClaims, action string) bool {
	return authz.Allows(claims.Roles, action)
}

// PermissionFulfilManual is the identity-tenancy permission (action pattern)
// that lets internal staff work the manual fulfilment queue. It is granted
// through an ordinary role or access policy in identity-tenancy, which places
// the action string in the token's roles claim (deriveRoles).
const PermissionFulfilManual = "orders:fulfil_manual"

// humanIdentityType is identity-tenancy's identity_type for an interactive
// user. Machine (service-account) tokens carry "Machine".
const humanIdentityType = "Human"

// claimsHavePermission is an EXACT permission check, stricter than
// claimsAllow:
//
//   - The permission must appear verbatim in the roles claim. A role whose name
//     merely contains a fragment of it ("order_viewer", "orders:fulfil") does
//     not match, and the comparison is case-sensitive like the action patterns
//     identity-tenancy grants.
//   - Admin roles are NOT a bypass. role_tenant_admin/role_platform_admin are
//     what identity-tenancy issues for a wildcard policy, and a wildcard is
//     exactly what this permission exists to avoid relying on: manual
//     completion asserts a supplier-side action happened, so it is granted to
//     named staff, not inherited from administration.
//   - Only a human identity qualifies. Service-account tokens carry their
//     allowed scopes in the same claim, and a machine cannot attest that an
//     operator completed work at a supplier.
//   - The subject must be present, because it is the operator recorded on the
//     task and in evidence.
func claimsHavePermission(claims *JWTClaims, permission string) bool {
	if claims == nil || permission == "" || strings.TrimSpace(claims.Sub) == "" {
		return false
	}
	if claims.IdentityType != humanIdentityType {
		return false
	}
	for _, role := range claims.Roles {
		if role == permission {
			return true
		}
	}
	return false
}

// RequirePermission refuses the request with 403 unless the verified token
// carries exactly the given permission (see claimsHavePermission).
func RequirePermission(permission string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !claimsHavePermission(GetClaims(r.Context()), permission) {
				writeErrorReq(w, r, http.StatusForbidden, "FORBIDDEN",
					fmt.Sprintf("Access denied – this operation requires the %s permission.", permission))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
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
func AuthenticateBearer(verifier *JWTVerifier, token, action, headerTenant, headerBrand string) (tenantID, brandID string, err error) {
	if verifier == nil {
		return "", "", errors.New("no token verifier configured")
	}
	claims, err := verifier.VerifyToken(token)
	if err != nil {
		return "", "", err
	}
	if !claimsAllow(claims, action) {
		return "", "", ErrMissingScope
	}
	// Reads over gRPC show the same orders and lines as the HTTP routes.
	if action == "order:read" && !(authz.Reader{IdentityType: claims.IdentityType, Roles: claims.Roles}).SeesRecords() {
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
		respondError(w, r, http.StatusForbidden, authz.RecordRefused, authz.RecordRefusedMessage)
	})
}
