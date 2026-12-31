package http

import (
	"context"
	_ "embed"
	"log/slog"
	"net/http"
	"time"

	"zoikonex/identity-tenancy/internal/config"
)

//go:embed openapi.yaml
var openapiYAML []byte

//go:embed swagger.html
var swaggerHTML []byte

type HTTPServer struct {
	server *http.Server
	logger *slog.Logger
}

func NewHTTPServer(cfg config.Config, logger *slog.Logger, handler *HTTPHandler, jwtManager *JWTManager, health http.Handler) *HTTPServer {
	mux := http.NewServeMux()

	// ─── Health (public, unauthenticated) ─────────────────────────────────────
	// Probes Postgres (hard) and Redis (soft); see HealthHandler. Registered raw
	// — no logging middleware — so frequent container/k8s probes don't flood logs.
	mux.Handle("GET /health", health)

	// ─── Middleware Chains helpers ────────────────────────────────────────────
	recovery := RecoveryMiddleware(logger)
	logging := LoggingMiddleware(logger)

	// Helper to chain standard global middlewares (recovery + logging)
	standardChain := func(h http.Handler) http.Handler {
		return CorrelationIDMiddleware(recovery(logging(h)))
	}

	// Helper for tenant isolation routes (requires tenant ID header check)
	tenantChain := func(h http.Handler) http.Handler {
		return standardChain(TenantContextMiddleware(RequireTenantID(h)))
	}

	// Helper for authenticated tenant isolation routes (tenant ID + Bearer JWT + scope check).
	// RequireTenantMatchOrPlatformAdmin closes the gap where the X-Tenant-ID
	// header alone (checked by tenantChain) could point at a tenant other
	// than the caller's own — see its doc comment in middleware.go.
	authTenantChain := func(h http.Handler, scope string) http.Handler {
		auth := AuthMiddleware(jwtManager)
		scopeCheck := RequireScope(scope)
		return tenantChain(auth(handler.refuseInactive(RequireTenantMatchOrPlatformAdmin(scopeCheck(h)))))
	}

	// Helper for direct authenticated routes (Bearer JWT check only)
	authChain := func(h http.Handler, scope string) http.Handler {
		auth := AuthMiddleware(jwtManager)
		scopeCheck := RequireScope(scope)
		return standardChain(auth(handler.refuseInactive(scopeCheck(h))))
	}

	// Helper for self-lookup routes: valid JWT required, but no scope check —
	// every authenticated subject may read their own identity/permissions.
	selfChain := func(h http.Handler) http.Handler {
		auth := AuthMiddleware(jwtManager)
		return standardChain(auth(handler.refuseInactive(h)))
	}

	// ─── Route Declarations ───────────────────────────────────────────────────

	// 0. Swagger UI documentation routes
	mux.Handle("GET /swagger/openapi.yaml", standardChain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-yaml")
		_, _ = w.Write(openapiYAML)
	})))
	mux.Handle("GET /swagger", standardChain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(swaggerHTML)
	})))
	mux.Handle("GET /swagger/", standardChain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(swaggerHTML)
	})))

	// 1. Authentication / Session routes (Aligned with v2.3 Plural Noun Resources)
	mux.Handle("POST /v1/sessions", TenantContextMiddleware(RequireTenantID(standardChain(http.HandlerFunc(handler.Login)))))
	mux.Handle("POST /v1/sessions/mfa", standardChain(http.HandlerFunc(handler.VerifyMFA)))
	mux.Handle("POST /v1/sessions/mfa/enrol", standardChain(http.HandlerFunc(handler.BeginSignInMFASetup)))
	mux.Handle("POST /v1/sessions/mfa/activate", standardChain(http.HandlerFunc(handler.ConfirmSignInMFASetup)))
	mux.Handle("POST /v1/sessions/refresh", standardChain(http.HandlerFunc(handler.RefreshToken)))

	// 2. Tenant administration
	// Split into read/write so a platform-level role can be granted view-only
	// access (e.g. support staff who can see tenants and audit history but
	// cannot onboard/suspend/archive them or create tenant admins). A role
	// holding role_platform_admin (full wildcard) still bypasses both checks
	// via RequireScope's admin shortcut.
	mux.Handle("POST /v1/tenants", authChain(http.HandlerFunc(handler.ProvisionTenant), "platform:admin:write"))
	mux.Handle("GET /v1/tenants", authChain(http.HandlerFunc(handler.ListTenants), "platform:admin:read"))
	mux.Handle("PATCH /v1/tenants/{id}", authChain(http.HandlerFunc(handler.UpdateTenant), "platform:admin:write"))
	mux.Handle("POST /v1/tenants/{id}/admin-user", authChain(http.HandlerFunc(handler.CreateTenantAdmin), "platform:admin:write"))
	mux.Handle("POST /v1/tenants/{id}/send-credentials", authChain(http.HandlerFunc(handler.SendTenantCredentials), "platform:admin:write"))
	mux.Handle("GET /v1/tenants/resolve", standardChain(http.HandlerFunc(handler.ResolveTenant)))

	// 2a. Brands -- tenant-scoped (own tenant only, via X-Tenant-ID), NOT
	// under /v1/tenants/{id}/* which is reserved for platform-admin-only ops.
	// Lets a multi-brand tenant (e.g. "VI Group") add brands like "Idea"
	// alongside its existing "Vodafone" brand.
	mux.Handle("POST /v1/brands", authTenantChain(http.HandlerFunc(handler.AddBrand), "tenant:brand:write"))
	mux.Handle("GET /v1/brands", authTenantChain(http.HandlerFunc(handler.ListBrands), "tenant:brand:read"))

	// 2b. Brand setup: companies, contacts and terms, approved by a second person.
	mux.Handle("GET /v1/brands/{id}/setup", authTenantChain(http.HandlerFunc(handler.getBrandSetup), "tenant:brand:read"))
	mux.Handle("POST /v1/brands/{id}/setup", authTenantChain(http.HandlerFunc(handler.proposeBrandSetup), "tenant:brand:write"))
	mux.Handle("POST /v1/brands/{id}/setup/{setup_id}/approve", authTenantChain(handler.decideBrandSetup(true), "tenant:brand:approve"))
	mux.Handle("POST /v1/brands/{id}/setup/{setup_id}/reject", authTenantChain(handler.decideBrandSetup(false), "tenant:brand:approve"))
	mux.Handle("GET /v1/brands/{id}/terms", standardChain(AuthMiddleware(jwtManager)(http.HandlerFunc(handler.getBrandTerms)))) // services only
	mux.Handle("GET /v1/brands/{id}/selling", standardChain(AuthMiddleware(jwtManager)(handler.refuseInactive(http.HandlerFunc(handler.getBrandSelling)))))
	mux.Handle("POST /v1/brands/{id}/selling", authTenantChain(http.HandlerFunc(handler.putBrandSelling), "tenant:brand:approve"))
	mux.Handle("POST /v1/brand-setup-rule", authTenantChain(http.HandlerFunc(handler.putBrandSetupRule), "tenant:brand:approve"))

	// 3. User operations
	mux.Handle("POST /v1/users", authTenantChain(http.HandlerFunc(handler.OnboardUser), "tenant:user:create"))
	mux.Handle("GET /v1/users", authTenantChain(http.HandlerFunc(handler.ListUsers), "tenant:user:read"))
	mux.Handle("POST /v1/users/invite", authTenantChain(http.HandlerFunc(handler.CreateInvite), "tenant:user:create"))
	// Invite acceptance is public — the token is the credential (no session yet).
	mux.Handle("POST /v1/invites/accept", standardChain(http.HandlerFunc(handler.AcceptInvite)))

	mux.Handle("POST /v1/users/{id}/password-reset", authTenantChain(http.HandlerFunc(handler.SendPasswordReset), "tenant:user:create"))
	mux.Handle("POST /v1/users/{id}/suspend", authTenantChain(http.HandlerFunc(handler.SuspendStaff), "tenant:user:manage"))
	mux.Handle("POST /v1/users/{id}/restore", authTenantChain(http.HandlerFunc(handler.RestoreStaff), "tenant:user:manage"))
	mux.Handle("POST /v1/users/{id}/mfa/disable", authTenantChain(http.HandlerFunc(handler.TurnOffStaffMFA), "tenant:user:manage"))
	// Public: whoever forgot a password has no session, and the emailed token is the credential.
	mux.Handle("POST /v1/password-resets", TenantContextMiddleware(RequireTenantID(standardChain(http.HandlerFunc(handler.RequestPasswordReset)))))
	mux.Handle("POST /v1/password-resets/check", standardChain(http.HandlerFunc(handler.CheckPasswordReset)))
	mux.Handle("POST /v1/password-resets/confirm", standardChain(http.HandlerFunc(handler.ConfirmPasswordReset)))

	// 4. Session management
	mux.Handle("GET /v1/sessions", authChain(http.HandlerFunc(handler.ListSessions), "user:session:read"))
	mux.Handle("GET /v1/me", selfChain(http.HandlerFunc(handler.GetMe)))
	mux.Handle("GET /v1/me/notification-reads", selfChain(http.HandlerFunc(handler.GetNotificationReads)))
	mux.Handle("POST /v1/me/notification-reads", selfChain(http.HandlerFunc(handler.MarkNotificationsRead)))

	// 4a. Second factor (TOTP / Google Authenticator).
	//
	// selfChain, not authChain: these act on the CALLER's own enrolment, taken
	// from the JWT subject, so there is no scope to check — every
	// authenticated subject may manage their own second factor, and none of
	// them may touch anybody else's. Adding a scope here would let an admin
	// role reach these routes for other users, which is exactly what the
	// handlers refuse to do.
	mux.Handle("POST /v1/me/step-up", selfChain(http.HandlerFunc(handler.StepUp)))
	mux.Handle("GET /v1/me/mfa", selfChain(http.HandlerFunc(handler.GetMFAStatus)))
	mux.Handle("POST /v1/me/mfa/enrol", selfChain(http.HandlerFunc(handler.BeginMFAEnrolment)))
	mux.Handle("POST /v1/me/mfa/activate", selfChain(http.HandlerFunc(handler.ConfirmMFAEnrolment)))
	mux.Handle("POST /v1/me/mfa/recovery-codes", selfChain(http.HandlerFunc(handler.RegenerateMFARecoveryCodes)))
	// POST, not DELETE: turning the factor off requires the password in the
	// body, and a DELETE carrying a body is dropped or ignored by enough
	// proxies and clients that it is not worth the purity.
	mux.Handle("POST /v1/me/mfa/disable", selfChain(http.HandlerFunc(handler.DisableMFA)))

	// Tenant-wide second-factor policy. Tenant-scoped like /v1/roles, and
	// gated on the same write scope as other tenant security settings: it
	// decides whether a tenant's whole workforce needs an authenticator.
	mux.Handle("GET /v1/tenant-security/mfa", authTenantChain(http.HandlerFunc(handler.GetTenantMFAPolicy), "tenant:auth:read"))
	mux.Handle("PUT /v1/tenant-security/mfa", authTenantChain(http.HandlerFunc(handler.SetTenantMFAPolicy), "tenant:policy:write"))

	// 5. Authorization mappings
	mux.Handle("POST /v1/roles", authTenantChain(http.HandlerFunc(handler.CreateRole), "tenant:auth:write"))
	mux.Handle("GET /v1/roles", authTenantChain(http.HandlerFunc(handler.ListRoles), "tenant:auth:read"))
	// Permission catalog — the full, human-readable list of actions the
	// tenant-facing role/group permission picker lets an admin grant. Global
	// reference data, not tenant-scoped, but gated behind the same
	// "tenant:auth:read" scope as the role list it's rendered alongside.
	mux.Handle("GET /v1/permissions", authTenantChain(http.HandlerFunc(handler.ListPermissions), "tenant:auth:read"))
	mux.Handle("GET /v1/roles/{id}/permissions", authTenantChain(http.HandlerFunc(handler.GetRolePermissions), "tenant:auth:read"))
	mux.Handle("PUT /v1/roles/{id}/permissions", authTenantChain(http.HandlerFunc(handler.SetRolePermissions), "tenant:policy:write"))
	mux.Handle("POST /v1/roles/{id}/members", authTenantChain(http.HandlerFunc(handler.AssignRoleMember), "tenant:auth:write"))
	mux.Handle("GET /v1/roles/{id}/members", authTenantChain(http.HandlerFunc(handler.ListRoleMembers), "tenant:auth:read"))
	mux.Handle("DELETE /v1/roles/{id}/members/{userId}", authTenantChain(http.HandlerFunc(handler.RemoveRoleMember), "tenant:auth:write"))
	mux.Handle("POST /v1/policies", authTenantChain(http.HandlerFunc(handler.MapPolicy), "tenant:policy:write"))
	mux.Handle("POST /v1/groups", authTenantChain(http.HandlerFunc(handler.CreateGroup), "tenant:group:write"))
	mux.Handle("GET /v1/groups", authTenantChain(http.HandlerFunc(handler.ListGroups), "tenant:group:read"))
	mux.Handle("GET /v1/groups/{id}/permissions", authTenantChain(http.HandlerFunc(handler.GetGroupPermissions), "tenant:group:read"))
	mux.Handle("PUT /v1/groups/{id}/permissions", authTenantChain(http.HandlerFunc(handler.SetGroupPermissions), "tenant:policy:write"))
	mux.Handle("POST /v1/groups/{id}/members", authTenantChain(http.HandlerFunc(handler.ManageGroupMembership), "tenant:group:write"))
	mux.Handle("GET /v1/groups/{id}/members", authTenantChain(http.HandlerFunc(handler.ListGroupMembers), "tenant:group:read"))
	mux.Handle("DELETE /v1/groups/{id}/members/{userId}", authTenantChain(http.HandlerFunc(handler.RemoveGroupMemberHandler), "tenant:group:write"))

	// 5a. Audit trail — tenant-scoped like the routes above; a platform admin
	// views a specific tenant's history via X-Tenant-ID the same way as any
	// other platform-console route (see RequireTenantMatchOrPlatformAdmin).
	mux.Handle("GET /v1/audit-trails", authTenantChain(http.HandlerFunc(handler.ListAuditTrails), "tenant:audit:read"))

	// 5b. Personal data vault (ZN-ADR-013). Platform services only.
	pii := func(h http.Handler) http.Handler { return standardChain(AuthMiddleware(jwtManager)(h)) }
	mux.Handle("POST /v1/pii/store", pii(handler.piiService(fixedScope(ScopePIIStore), handler.storePII)))
	mux.Handle("POST /v1/pii/search", pii(handler.piiService(fixedScope(ScopePIISearch), handler.searchPII)))
	mux.Handle("GET /v1/pii/{token}", pii(handler.piiService(purposeScope, handler.readPII)))
	mux.Handle("GET /v1/pii/{token}/status", pii(handler.piiService(fixedScope(ScopePIIStore), handler.piiStatus)))
	mux.Handle("DELETE /v1/pii/{token}", pii(handler.piiService(fixedScope(ScopePIIErase), handler.erasePII)))

	// 6. Federated OIDC/OAuth2 specifications
	mux.Handle("GET /.well-known/openid-configuration", standardChain(http.HandlerFunc(handler.OIDCConfig)))
	mux.Handle("GET /oauth/v1/jwks", standardChain(http.HandlerFunc(handler.JWKS)))
	mux.Handle("GET /oauth/v1/authorize", standardChain(http.HandlerFunc(handler.Authorize)))
	mux.Handle("POST /oauth/v1/token", standardChain(http.HandlerFunc(handler.TokenExchange)))

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      CORSMiddleware(cfg.AllowedOrigins)(mux),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  30 * time.Second,
	}

	return &HTTPServer{
		server: srv,
		logger: logger,
	}
}

func (s *HTTPServer) Start() error {
	s.logger.Info("REST HTTP Gateway listening", slog.String("addr", s.server.Addr))
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *HTTPServer) Shutdown(ctx context.Context) error {
	s.logger.Info("Stopping REST HTTP Gateway...")
	return s.server.Shutdown(ctx)
}
