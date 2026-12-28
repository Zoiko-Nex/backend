package http

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/zoiko/zoikonex/packages/platform/mailer"
	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/authorization"
	"zoikonex/identity-tenancy/internal/domain/mfa"
	"zoikonex/identity-tenancy/internal/domain/session"
	"zoikonex/identity-tenancy/internal/domain/tenant"
	"zoikonex/identity-tenancy/internal/domain/user"
	"zoikonex/identity-tenancy/internal/mailtemplates"
	auditUC "zoikonex/identity-tenancy/internal/usecase/audit"
	authzUC "zoikonex/identity-tenancy/internal/usecase/authorization"
	identityUC "zoikonex/identity-tenancy/internal/usecase/identity"
	inviteUC "zoikonex/identity-tenancy/internal/usecase/invite"
	mfaUC "zoikonex/identity-tenancy/internal/usecase/mfa"
	piiUC "zoikonex/identity-tenancy/internal/usecase/piivault"
	tenantUC "zoikonex/identity-tenancy/internal/usecase/tenant"
)

type HTTPHandler struct {
	logger      *slog.Logger
	jwtManager  *JWTManager
	pool        *pgxpool.Pool
	tenantUC    tenantUC.TenantUsecase
	userUC      identityUC.UserUsecase
	credUC      identityUC.CredentialUsecase
	saUC        identityUC.ServiceAccountUsecase
	sessionUC   identityUC.SessionUsecase
	authzUC     authzUC.AuthorizationUsecase
	auditUC     auditUC.AuditUsecase
	userRepo    user.UserRepository
	saRepo      user.ServiceAccountRepository
	sessionRepo session.SessionRepository
	inviteUC    inviteUC.InviteUsecase
	mfaUC       mfaUC.Usecase
	piiUC       *piiUC.Usecase // nil: the vault is not set up
	mailer      mailer.Mailer
	// platformDomainSuffix identifies the synthetic platform tenant (see
	// migrations/000009) so deriveRoles can tell a platform-wide wildcard
	// grant apart from an ordinary tenant's own admin wildcard grant.
	platformDomainSuffix string
	// appBaseURL is the frontend origin used to build invite-acceptance links.
	appBaseURL string
	// inviteTTL is how long a freshly issued invite stays valid.
	inviteTTL time.Duration
	// orgName is the display name used in outbound email (SMTP "from" name).
	orgName string
	// policyHMACKey signs and verifies AccessPolicy records (ZN-ADR policy
	// integrity). Must be the same key used everywhere else a policy is
	// signed (bootstrap, gRPC admin service) or signatures won't verify.
	policyHMACKey string
}

func NewHTTPHandler(
	logger *slog.Logger,
	jwtManager *JWTManager,
	pool *pgxpool.Pool,
	tenantUC tenantUC.TenantUsecase,
	userUC identityUC.UserUsecase,
	credUC identityUC.CredentialUsecase,
	saUC identityUC.ServiceAccountUsecase,
	sessionUC identityUC.SessionUsecase,
	authzUC authzUC.AuthorizationUsecase,
	auditUC auditUC.AuditUsecase,
	userRepo user.UserRepository,
	saRepo user.ServiceAccountRepository,
	sessionRepo session.SessionRepository,
	inviteUsecase inviteUC.InviteUsecase,
	mfaUsecase mfaUC.Usecase,
	mailerSvc mailer.Mailer,
	platformDomainSuffix string,
	appBaseURL string,
	inviteTTL time.Duration,
	orgName string,
	policyHMACKey string,
) *HTTPHandler {
	return &HTTPHandler{
		logger:               logger,
		jwtManager:           jwtManager,
		pool:                 pool,
		tenantUC:             tenantUC,
		userUC:               userUC,
		credUC:               credUC,
		saUC:                 saUC,
		sessionUC:            sessionUC,
		authzUC:              authzUC,
		auditUC:              auditUC,
		userRepo:             userRepo,
		saRepo:               saRepo,
		sessionRepo:          sessionRepo,
		inviteUC:             inviteUsecase,
		mfaUC:                mfaUsecase,
		mailer:               mailerSvc,
		platformDomainSuffix: platformDomainSuffix,
		appBaseURL:           appBaseURL,
		inviteTTL:            inviteTTL,
		orgName:              orgName,
		policyHMACKey:        policyHMACKey,
	}
}

// ─── HELPER BINDERS ──────────────────────────────────────────────────────────

func (h *HTTPHandler) respondJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if data != nil {
		_ = json.NewEncoder(w).Encode(data)
	}
}

func (h *HTTPHandler) respondError(w http.ResponseWriter, status int, code, msg string) {
	retryable := false
	if code == "INTERNAL_ERROR" || code == "PROVIDER_TIMEOUT" {
		retryable = true
	}

	h.respondJSON(w, status, map[string]any{
		"code":      code,
		"message":   msg,
		"details":   map[string]any{},
		"retryable": retryable,
	})
}

// deriveRoles maps a user's real access policies to the JWT role claim.
// "role_platform_admin" is the one role string every service's RequireScope
// treats as a full bypass (see internal/delivery/http/middleware.go and its
// byte-for-byte copies in every other service) — a subject holding a
// wildcard allow policy (action="*", resource="*"), such as the bootstrap
// super-admin, gets it here. Everyone else keeps the existing default.
// Falls back to the pre-existing default on lookup failure so a transient
// DB error degrades to normal-user access rather than granting it.
// deriveRoles resolves the JWT "roles" claim for a user at login time. It
// does NOT default to a tenant-admin bypass — a wildcard-holding user (the
// only case any RequireScope check should treat as a full bypass) gets
// role_platform_admin or role_tenant_admin depending on whether their
// wildcard is scoped to the synthetic platform tenant or an ordinary
// customer tenant. Everyone else gets their real assigned role names plus
// the raw action patterns granted by GetEffectivePermissions — no user is
// silently treated as an admin just for having logged in.
// deriveGroups returns the user's real group memberships in this tenant for
// the groups claim. On a lookup failure it returns none, never a default
// group: a missing claim denies, a made-up one would grant.
func (h *HTTPHandler) deriveGroups(ctx context.Context, tenantID, userID string) []string {
	names, err := h.authzUC.GetUserGroupNames(ctx, tenantID, userID)
	if err != nil {
		h.logger.Warn("failed to resolve user group names", slog.String("user_id", userID), slog.String("error", err.Error()))
		return nil
	}
	return names
}

func (h *HTTPHandler) deriveRoles(ctx context.Context, tenantID, userID string) []string {
	isWildcard, err := h.authzUC.HasWildcardAccess(ctx, tenantID, "User", userID)
	if err != nil {
		h.logger.Warn("failed to evaluate wildcard access for role derivation",
			slog.String("user_id", userID), slog.String("error", err.Error()))
		return nil
	}
	if isWildcard {
		if h.isPlatformTenant(ctx, tenantID) {
			return []string{"role_platform_admin"}
		}
		return []string{"role_tenant_admin"}
	}

	roleNames, err := h.authzUC.GetUserRoleNames(ctx, tenantID, userID)
	if err != nil {
		h.logger.Warn("failed to resolve user role names", slog.String("user_id", userID), slog.String("error", err.Error()))
	}
	rules, err := h.authzUC.GetEffectivePermissions(ctx, tenantID, userID)
	if err != nil {
		h.logger.Warn("failed to resolve effective permissions", slog.String("user_id", userID), slog.String("error", err.Error()))
	}

	// Role names and action patterns come from rows a tenant can write. Outside
	// the platform tenant, never let one carry admin or platform authority into
	// the token: admin roles above are only ever derived from wildcard access.
	platform := h.isPlatformTenant(ctx, tenantID)
	seen := make(map[string]bool, len(roleNames)+len(rules))
	var claims []string
	for _, name := range roleNames {
		if seen[name] {
			continue
		}
		seen[name] = true
		if !platform && authorization.IsReservedRoleName(name) {
			h.logger.Warn("dropped reserved role name from token claims",
				slog.String("user_id", userID), slog.String("tenant_id", tenantID), slog.String("role", name))
			continue
		}
		claims = append(claims, name)
	}
	for _, rule := range rules {
		if strings.ToLower(rule.Effect) != "allow" || seen[rule.ActionPattern] {
			continue
		}
		seen[rule.ActionPattern] = true
		if !platform && authorization.IsPlatformLevelAction(rule.ActionPattern) {
			h.logger.Warn("dropped platform-level action from token claims",
				slog.String("user_id", userID), slog.String("tenant_id", tenantID), slog.String("action", rule.ActionPattern))
			continue
		}
		claims = append(claims, rule.ActionPattern)
	}
	return claims
}

// filterClientScopes is deriveRoles' guard for client-credential tokens, whose
// roles claim is the client's allowed scopes verbatim. Outside the platform
// tenant it drops any scope that reads as admin or platform authority, the same
// rule deriveRoles applies to role names and policy actions. Registration
// refuses reserved names too; this also covers clients stored before that.
func (h *HTTPHandler) filterClientScopes(ctx context.Context, tenantID, clientID string, scopes []string, platform bool) []string {
	if platform {
		return scopes
	}
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		if authorization.IsPlatformLevelAction(s) {
			h.logger.Warn("dropped platform-level scope from client token claims",
				slog.String("client_id", clientID), slog.String("tenant_id", tenantID), slog.String("scope", s))
			continue
		}
		out = append(out, s)
	}
	return out
}

// isPlatformTenant reports whether tenantID is the synthetic platform
// tenant created by migrations/000009 (identified by its stable domain
// suffix, not a hardcoded id).
func (h *HTTPHandler) isPlatformTenant(ctx context.Context, tenantID string) bool {
	if h.platformDomainSuffix == "" {
		return false
	}
	platformTenant, err := h.tenantUC.ResolveTenantByDomain(ctx, h.platformDomainSuffix)
	if err != nil || platformTenant == nil {
		return false
	}
	return platformTenant.ID == tenantID
}

// ─── AUTHENTICATION APIs ──────────────────────────────────────────────────────

// generateSecureToken returns "<prefix>_<64 hex chars>" from 32 bytes of
// crypto/rand — unlike time.Now().Format(...)-based tokens (guessable to
// within one attempt by anyone who can observe roughly when the request
// happened) or sha256.New().Sum(data) (which, with no prior Write, does not
// hash data at all — it just appends sha256("") to it), this is unpredictable
// and safe to use as a bearer credential.
func generateSecureToken(prefix string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("failed to generate secure token: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(b), nil
}

// hashToken returns the hex-encoded SHA-256 digest of token, for storing a
// lookup hash instead of the bearer secret itself.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// tenantSignInBlockedReason reports why tenantID's users may not sign in, or
// "" when sign-in is allowed.
//
// A tenant record exists from the moment it is provisioned, but provisioning
// only reserves the domain and seeds the first brand — it is not consent to
// use the platform. Until a platform admin activates the tenant (PATCH
// /v1/tenants/{id} with ACTIVATE), and for as long as it is suspended or
// archived, no user of that tenant may hold a session. Without this check the
// suspend button in the super-admin console changed a string in a table and
// nothing else: every user of a suspended tenant kept signing in normally,
// which is precisely the opposite of what the operator was told the button
// does ("Suspending blocks sign-in for every user in this tenant").
//
// The platform tenant itself is seeded Active by migration 000009, so the
// super-admin console is unaffected.
func (h *HTTPHandler) tenantSignInBlockedReason(ctx context.Context, tenantID string) (string, error) {
	t, err := h.tenantUC.GetTenant(ctx, tenantID)
	if err != nil {
		return "", err
	}
	if t == nil {
		return "This tenant no longer exists.", nil
	}
	switch t.Status {
	case tenant.StateActive:
		return "", nil
	case tenant.StateProvisioned:
		return "This tenant has not been activated yet. A platform administrator must activate it before its users can sign in.", nil
	case tenant.StateSuspended:
		return "This tenant is suspended. Sign-in is blocked until a platform administrator reactivates it.", nil
	case tenant.StateArchived:
		return "This tenant has been archived and can no longer be used.", nil
	default:
		return "This tenant is not in a state that permits sign-in.", nil
	}
}

type loginRequest struct {
	Email             string `json:"email"`
	Password          string `json:"password"`
	DeviceFingerprint string `json:"device_fingerprint"`
}

func (h *HTTPHandler) Login(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}

	if req.Email == "" || req.Password == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Email and Password are required parameters.")
		return
	}

	// 1. Fetch User Profile
	u, err := h.userRepo.GetByEmail(r.Context(), tenantID, req.Email)
	if err != nil {
		h.logger.Error("failed to look up user by email", slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Database profile read failed.")
		return
	}
	if u == nil {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid email or password.")
		return
	}

	// 2. Validate Password via CredentialUsecase. No plaintext fallback: a
	// bcrypt mismatch (wrong password, or a malformed/non-bcrypt stored hash)
	// must always deny, never fall through to a raw string comparison.
	verifyFn := func(storedHash, rawPassword string) bool {
		return bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(rawPassword)) == nil
	}

	verified, err := h.credUC.VerifyPassword(r.Context(), u.ID, req.Password, verifyFn)
	if err != nil {
		if errors.Is(err, user.ErrAccountLocked) {
			h.respondError(w, http.StatusLocked, "ACCOUNT_LOCKED", "Account is temporarily locked due to repeated authentication failures.")
			return
		}
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Password verification failed.")
		return
	}
	if !verified {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid email or password.")
		return
	}

	// 3. Tenant lifecycle gate. Checked against the user's OWN tenant
	// (u.TenantID) rather than the resolved request tenant, so a session can
	// never be minted for a tenant that is merely provisioned, suspended or
	// archived. Deliberately after password verification: answering before it
	// would tell an unauthenticated caller which tenants exist and what state
	// they are in.
	blocked, err := h.tenantSignInBlockedReason(r.Context(), u.TenantID)
	if err != nil {
		h.logger.Error("failed to read tenant during login", slog.String("tenant_id", u.TenantID), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Tenant status check failed.")
		return
	}
	if blocked != "" {
		h.respondError(w, http.StatusForbidden, "TENANT_NOT_ACTIVE", blocked)
		return
	}

	// 4. Second factor. An enrolled user gets a challenge instead of tokens:
	// the password proved one factor, and the session is not issued until the
	// other one is proved too. The step-up token is the only thing tying the
	// two halves together — POST /v1/sessions/mfa mints a session for the
	// identity recorded against the challenge, never for one the caller names.
	enrolled, err := h.mfaUC.IsEnrolled(r.Context(), u.ID)
	if err != nil {
		h.logger.Error("failed to read MFA enrolment during login", slog.String("user_id", u.ID), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Second-factor check failed.")
		return
	}
	if enrolled {
		stepUpToken, err := h.mfaUC.CreateChallenge(r.Context(), u.ID, u.TenantID)
		if err != nil {
			h.logger.Error("failed to create MFA challenge", slog.String("user_id", u.ID), slog.String("error", err.Error()))
			h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not start the second-factor step.")
			return
		}
		// 401 with a step_up_token, not 200: the caller is not authenticated
		// yet. `error` is carried alongside the envelope's `code` because the
		// deployed console reads the former.
		h.respondJSON(w, http.StatusUnauthorized, map[string]any{
			"code":          "MFA_REQUIRED",
			"error":         "MFA_REQUIRED",
			"message":       "Enter the 6-digit code from your authenticator app.",
			"step_up_token": stepUpToken,
			"expires_in":    int(mfa.ChallengeTTL.Seconds()),
			"details":       map[string]any{},
			"retryable":     false,
		})
		return
	}

	// 5. If this tenant requires a second factor and the user has none, say so
	// rather than handing out a session: the whole point of the policy is that
	// an unenrolled account cannot be used until it enrols.
	required, err := h.mfaUC.RequireMFA(r.Context(), u.TenantID)
	if err != nil {
		h.logger.Error("failed to read tenant MFA policy", slog.String("tenant_id", u.TenantID), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Second-factor policy check failed.")
		return
	}
	if required {
		h.respondError(w, http.StatusForbidden, "MFA_ENROLMENT_REQUIRED",
			"This tenant requires two-factor authentication. Ask an administrator for an enrolment link, or sign in where you can complete enrolment.")
		return
	}

	// 6. Generate tokens and session
	tokens, err := h.issueSession(r.Context(), u, req.DeviceFingerprint)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	h.respondJSON(w, http.StatusOK, tokens)
}

// issueSession mints the session row, signs the access token and returns the
// token payload. Login and the MFA step-up both end here, so the two paths
// cannot drift into issuing subtly different sessions — the previous MFA
// implementation signed a JWT of its own, for a hardcoded identity.
func (h *HTTPHandler) issueSession(ctx context.Context, u *user.User, deviceFingerprint string) (map[string]any, error) {
	sessionID, err := generateSecureToken("ses")
	if err != nil {
		return nil, fmt.Errorf("Failed to generate session identifier.")
	}
	refToken, err := generateSecureToken("ref")
	if err != nil {
		return nil, fmt.Errorf("Failed to generate refresh token.")
	}
	refHash := hashToken(refToken)

	expiresAt := time.Now().Add(24 * time.Hour) // Ephemeral session TTL: 24h
	s, err := h.sessionUC.CreateSession(ctx, sessionID, u.ID, refHash, deviceFingerprint, expiresAt)
	if err != nil {
		return nil, fmt.Errorf("Failed to construct user session.")
	}

	// Sign RS256 JWT
	claims := JWTClaims{
		Iss:          "https://identity.zoikonex.com",
		Sub:          u.ID,
		Aud:          "https://api.zoikonex.com",
		Exp:          time.Now().Add(15 * time.Minute).Unix(), // JWT TTL: 15m
		Nbf:          time.Now().Unix(),
		Iat:          time.Now().Unix(),
		Jti:          s.ID,
		TenantID:     u.TenantID,
		BrandID:      u.BrandID,
		IdentityType: "Human",
		Email:        u.Email,
		Groups:       h.deriveGroups(ctx, u.TenantID, u.ID),
		Roles:        h.deriveRoles(ctx, u.TenantID, u.ID),
		// Asserted only by this service, from the subject's own tenant, so
		// consumers need not trust a role name alone for platform authority.
		PlatformTenant: h.isPlatformTenant(ctx, u.TenantID),
	}

	accessToken, err := h.jwtManager.SignToken(claims)
	if err != nil {
		return nil, fmt.Errorf("Failed to sign access token.")
	}

	return map[string]any{
		"session_id":    s.ID,
		"access_token":  accessToken,
		"refresh_token": refToken,
		"expires_in":    900,
	}, nil
}

type mfaRequest struct {
	StepUpToken       string `json:"step_up_token"`
	MFACode           string `json:"mfa_code"`
	DeviceFingerprint string `json:"device_fingerprint"`
}

// VerifyMFA completes a sign-in that Login left half-finished.
//
// This endpoint once accepted one of two hardcoded 6-digit codes from any
// unauthenticated caller and minted a tenant-admin JWT for a hardcoded
// identity — a total authentication bypass. Three properties prevent that
// shape from returning, and each is load-bearing:
//
//   - The code is checked against the secret of the identity recorded on the
//     challenge. The caller never names whose session to mint.
//   - The challenge is single-use and short-lived, consumed in one statement
//     so two concurrent requests cannot both succeed.
//   - Wrong codes are counted against the challenge and capped, because a
//     six-digit space is small enough to grind down inside five minutes.
//
// Success goes through the same issueSession path as an ordinary login, so an
// MFA session is not a differently-shaped session.
func (h *HTTPHandler) VerifyMFA(w http.ResponseWriter, r *http.Request) {
	var req mfaRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}
	if req.StepUpToken == "" || req.MFACode == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "step_up_token and mfa_code are required.")
		return
	}

	verified, err := h.mfaUC.VerifyChallenge(r.Context(), req.StepUpToken, req.MFACode)
	if err != nil {
		status, code, msg := mfaErrorStatus(err)
		if status == http.StatusInternalServerError {
			h.logger.Error("MFA verification failed", slog.String("error", err.Error()))
		}
		h.respondError(w, status, code, msg)
		return
	}

	u, err := h.userRepo.GetByID(r.Context(), verified.IdentityID)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to look up the account.")
		return
	}
	if u == nil {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "This account no longer exists.")
		return
	}

	// The tenant can have been suspended in the seconds between the password
	// step and this one. Re-checking costs one read and closes the window.
	blocked, err := h.tenantSignInBlockedReason(r.Context(), u.TenantID)
	if err != nil {
		h.logger.Error("failed to read tenant during MFA verification", slog.String("tenant_id", u.TenantID), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Tenant status check failed.")
		return
	}
	if blocked != "" {
		h.respondError(w, http.StatusForbidden, "TENANT_NOT_ACTIVE", blocked)
		return
	}

	tokens, err := h.issueSession(r.Context(), u, req.DeviceFingerprint)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}
	// Signals the console to tell the user a recovery code was spent, since
	// they have one fewer way back in than they think.
	tokens["used_recovery_code"] = verified.UsedRecovery
	h.respondJSON(w, http.StatusOK, tokens)
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

func (h *HTTPHandler) RefreshToken(w http.ResponseWriter, r *http.Request) {
	var req refreshRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}

	if req.RefreshToken == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "refresh_token is a required field.")
		return
	}

	// 1. Atomically consume the refresh token: at most one concurrent request
	// bearing this exact token can ever get the session back (see
	// ConsumeByRefreshToken's doc comment) — closing the replay race a
	// separate get-then-delete would allow.
	refHash := hashToken(req.RefreshToken)
	s, err := h.sessionRepo.ConsumeByRefreshToken(r.Context(), refHash)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Session lookups failed.")
		return
	}
	if s == nil {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid or rotated refresh token.")
		return
	}

	// Look up the real user behind this session — do not carry forward any
	// assumption about who they are; the claims below must reflect s.UserID.
	refreshedUser, err := h.userRepo.GetByID(r.Context(), s.UserID)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to look up session owner.")
		return
	}
	if refreshedUser == nil {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Session owner no longer exists.")
		return
	}

	// Re-check the tenant on every refresh. Access tokens live 15 minutes but
	// refresh tokens live 24 hours, so without this a user whose tenant is
	// suspended mid-session simply keeps minting new access tokens for the
	// rest of the day and the suspension does not bite until tomorrow.
	blockedReason, err := h.tenantSignInBlockedReason(r.Context(), refreshedUser.TenantID)
	if err != nil {
		h.logger.Error("failed to read tenant during refresh", slog.String("tenant_id", refreshedUser.TenantID), slog.String("error", err.Error()))
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Tenant status check failed.")
		return
	}
	if blockedReason != "" {
		h.respondError(w, http.StatusForbidden, "TENANT_NOT_ACTIVE", blockedReason)
		return
	}

	newSessionID, err := generateSecureToken("ses")
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to generate session identifier.")
		return
	}
	newRefToken, err := generateSecureToken("ref")
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to generate refresh token.")
		return
	}
	newRefHash := hashToken(newRefToken)

	expiresAt := time.Now().Add(24 * time.Hour)
	_, err = h.sessionUC.CreateSession(r.Context(), newSessionID, s.UserID, newRefHash, s.DeviceFingerprint, expiresAt)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to rotate session.")
		return
	}

	claims := JWTClaims{
		Iss:          "https://identity.zoikonex.com",
		Sub:          refreshedUser.ID,
		Aud:          "https://api.zoikonex.com",
		Exp:          time.Now().Add(15 * time.Minute).Unix(),
		Nbf:          time.Now().Unix(),
		Iat:          time.Now().Unix(),
		Jti:          newSessionID,
		TenantID:     refreshedUser.TenantID,
		BrandID:      refreshedUser.BrandID,
		IdentityType: "Human",
		Email:        refreshedUser.Email,
		Groups:       h.deriveGroups(r.Context(), refreshedUser.TenantID, refreshedUser.ID),
		Roles:        h.deriveRoles(r.Context(), refreshedUser.TenantID, refreshedUser.ID),
		// Re-derived on every refresh, like the roles claim.
		PlatformTenant: h.isPlatformTenant(r.Context(), refreshedUser.TenantID),
	}

	accessToken, err := h.jwtManager.SignToken(claims)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to sign access token.")
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"access_token":  accessToken,
		"refresh_token": newRefToken,
		"expires_in":    900,
	})
}

// ─── TENANT APIs ──────────────────────────────────────────────────────────────

type provisionRequest struct {
	Name         string `json:"name"`
	DomainSuffix string `json:"domain_suffix"`
	BrandName    string `json:"brand_name"`
	BrandCode    string `json:"brand_code"`
}

func (h *HTTPHandler) ProvisionTenant(w http.ResponseWriter, r *http.Request) {
	var req provisionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}

	if req.Name == "" || req.DomainSuffix == "" || req.BrandName == "" || req.BrandCode == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "All provision request fields are mandatory.")
		return
	}

	// tenant_id / brand_id columns are UUID; generate real UUIDs (not display
	// prefixes) so the ::uuid casts in the repository succeed.
	tenantID := newUUID()
	brandID := newUUID()

	// A tenant must be provisioned with at least one active brand (domain invariant).
	// Build it from the request body, giving the brand a valid UUID + code.
	brands := []tenant.Brand{
		{
			ID:       brandID,
			Name:     req.BrandName,
			CodeName: req.BrandCode,
		},
	}

	// Construct and run usecase
	// For simple implementation matching gRPC server tenancy_server.go:
	err := h.tenantUC.ProvisionTenant(r.Context(), tenantID, req.Name, req.DomainSuffix, brands)
	if err != nil {
		if strings.Contains(err.Error(), "idx_tenants_domain_lower") || strings.Contains(err.Error(), "duplicate key") {
			h.respondError(w, http.StatusConflict, "DOMAIN_ALREADY_EXISTS", fmt.Sprintf("A tenant with domain suffix '%s' already exists.", req.DomainSuffix))
			return
		}
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Provisioning failed: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, map[string]any{
		"tenant_id":  tenantID,
		"brand_id":   brandID,
		"status":     "Provisioned",
		"created_at": time.Now().UTC().Format(time.RFC3339),
	})
}

type updateTenantRequest struct {
	Action string `json:"action"` // ACTIVATE | SUSPEND | REACTIVATE | ARCHIVE
	Reason string `json:"reason"`
}

// UpdateTenant drives the tenant lifecycle state machine (Provisioned ->
// Active -> Suspended -> Archived). Platform-admin only: a tenant's own
// users manage their own operational data, never their own tenant record.
func (h *HTTPHandler) UpdateTenant(w http.ResponseWriter, r *http.Request) {
	tenantID := r.PathValue("id")
	if tenantID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Tenant ID path parameter is required.")
		return
	}

	var req updateTenantRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}

	var err error
	switch req.Action {
	case "ACTIVATE":
		err = h.tenantUC.ActivateTenant(r.Context(), tenantID)
	case "SUSPEND":
		err = h.tenantUC.SuspendTenant(r.Context(), tenantID, req.Reason)
	case "REACTIVATE":
		err = h.tenantUC.ReactivateTenant(r.Context(), tenantID)
	case "ARCHIVE":
		err = h.tenantUC.ArchiveTenant(r.Context(), tenantID)
	default:
		h.respondError(w, http.StatusBadRequest, "INVALID_INPUT", fmt.Sprintf("Unknown action: %s. Valid: ACTIVATE, SUSPEND, REACTIVATE, ARCHIVE.", req.Action))
		return
	}
	if err != nil {
		h.respondError(w, http.StatusUnprocessableEntity, "INVALID_INPUT", err.Error())
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"tenant_id":  tenantID,
		"action":     req.Action,
		"updated_at": time.Now().UTC().Format(time.RFC3339),
	})
}

type createTenantAdminRequest struct {
	Email        string `json:"email"`
	FullName     string `json:"full_name"`
	Password     string `json:"password"`
	BrandID      string `json:"brand_id"`
	DomainSuffix string `json:"domain_suffix"`
	SendEmail    bool   `json:"send_email"`
}

// CreateTenantAdmin onboards a tenant's first operator in one call: registers
// the user, binds a password credential, activates the account, and grants a
// tenant-scoped wildcard access policy (the same recipe
// internal/bootstrap/superadmin.go uses for the platform super-admin, scoped
// to this tenant instead of the platform tenant). Without this there is no
// way for a newly-provisioned tenant to ever log in.
func (h *HTTPHandler) CreateTenantAdmin(w http.ResponseWriter, r *http.Request) {
	tenantID := r.PathValue("id")
	if tenantID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Tenant ID path parameter is required.")
		return
	}

	var req createTenantAdminRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}
	if req.Email == "" || req.FullName == "" || req.Password == "" || req.BrandID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "email, full_name, password and brand_id are required.")
		return
	}
	if len(req.Password) < 12 {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Password must be at least 12 characters.")
		return
	}

	if ok, err := h.brandBelongsToTenant(r.Context(), tenantID, req.BrandID); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to validate brand: %s", err.Error()))
		return
	} else if !ok {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "brand_id does not belong to this tenant.")
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to hash password.")
		return
	}

	userID := newUUID()
	if err := h.userUC.RegisterUser(r.Context(), userID, tenantID, req.BrandID, req.Email, req.FullName); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to register admin user: %s", err.Error()))
		return
	}

	credID := newUUID()
	if err := h.credUC.BindCredential(r.Context(), credID, userID, string(hash), ""); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to bind credential: %s", err.Error()))
		return
	}

	if err := h.userUC.ActivateUser(r.Context(), userID, credID); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to activate admin user: %s", err.Error()))
		return
	}

	wildcardRules := []authorization.PolicyRule{{Effect: "allow", ActionPattern: "*", ResourcePattern: "*"}}
	hmacKey := []byte(h.policyHMACKey)
	policyID := newUUID()
	if err := h.authzUC.CreatePolicy(r.Context(), policyID, tenantID, "Tenant-Admin-"+req.Email, "User", userID, wildcardRules, hmacKey); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to grant tenant-admin access: %s", err.Error()))
		return
	}

	emailSent := false
	if req.SendEmail && h.mailer != nil {
		loginURL := "https://zoikonex.com/login"
		if req.DomainSuffix != "" {
			cleanDomain := strings.TrimPrefix(strings.TrimPrefix(req.DomainSuffix, "https://"), "http://")
			loginURL = fmt.Sprintf("https://%s/login", cleanDomain)
		}
		tenantName := "Your Organization"
		if t, err := h.tenantUC.GetTenant(r.Context(), tenantID); err == nil && t != nil && t.Name != "" {
			tenantName = t.Name
		}
		subject, htmlBody, textBody := mailtemplates.TenantCredentialsEmail(req.FullName, tenantName, loginURL, tenantID, req.Email, req.Password)
		if err := h.mailer.Send(r.Context(), req.Email, subject, htmlBody, textBody); err == nil {
			emailSent = true
			h.logger.Info("sent tenant admin credentials email", slog.String("email", req.Email), slog.String("tenant_id", tenantID))
		} else {
			h.logger.Warn("failed to send tenant admin credentials email", slog.String("email", req.Email), slog.String("error", err.Error()))
		}
	}

	h.respondJSON(w, http.StatusCreated, map[string]any{
		"user_id":    userID,
		"email":      req.Email,
		"tenant_id":  tenantID,
		"status":     "Active",
		"email_sent": emailSent,
		"created_at": time.Now().UTC().Format(time.RFC3339),
	})
}

type sendTenantCredentialsRequest struct {
	AdminName    string `json:"admin_name"`
	FullName     string `json:"full_name"`
	Email        string `json:"email"`
	Password     string `json:"password"`
	TenantName   string `json:"tenant_name"`
	DomainSuffix string `json:"domain_suffix"`
}

// SendTenantCredentials dispatches an email with login credentials to a tenant admin.
func (h *HTTPHandler) SendTenantCredentials(w http.ResponseWriter, r *http.Request) {
	tenantID := r.PathValue("id")
	if tenantID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Tenant ID path parameter is required.")
		return
	}

	var req sendTenantCredentialsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}
	if req.Email == "" || req.Password == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "email and password are required.")
		return
	}

	adminName := req.AdminName
	if adminName == "" {
		adminName = req.FullName
	}

	tenantName := req.TenantName
	if tenantName == "" {
		tenantName = "Your Organization"
		if t, err := h.tenantUC.GetTenant(r.Context(), tenantID); err == nil && t != nil && t.Name != "" {
			tenantName = t.Name
		}
	}

	loginURL := "https://zoikonex.com/login"
	if req.DomainSuffix != "" {
		cleanDomain := strings.TrimPrefix(strings.TrimPrefix(req.DomainSuffix, "https://"), "http://")
		loginURL = fmt.Sprintf("https://%s/login", cleanDomain)
	}

	subject, htmlBody, textBody := mailtemplates.TenantCredentialsEmail(adminName, tenantName, loginURL, tenantID, req.Email, req.Password)
	if h.mailer != nil {
		if err := h.mailer.Send(r.Context(), req.Email, subject, htmlBody, textBody); err != nil {
			h.logger.Error("failed to send credentials email",
				slog.String("tenant_id", tenantID),
				slog.String("email", req.Email),
				slog.String("error", err.Error()),
			)
			h.respondError(w, http.StatusBadGateway, "MAIL_DELIVERY_FAILED", "Credentials email could not be delivered: "+err.Error())
			return
		}
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"status":    "SENT",
		"email":     req.Email,
		"tenant_id": tenantID,
		"sent_at":   time.Now().UTC().Format(time.RFC3339),
	})
}

// ResolveTenant looks up a tenant's id from its public domain_suffix "slug"
// (e.g. "platform.zoikonex.io" or "golite.zoikonex.com"). Intentionally unauthenticated: a login form
// must resolve tenant slug -> id before it has a token, and only the
// non-sensitive id/name/status are returned (no brands, no PII).
func (h *HTTPHandler) ResolveTenant(w http.ResponseWriter, r *http.Request) {
	domain := strings.TrimSpace(r.URL.Query().Get("domain"))
	if domain == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Query parameter 'domain' is required.")
		return
	}

	// Normalize domain: strip scheme (http://, https://), port suffix (:8080), and www. prefix
	domain = strings.ToLower(domain)
	if idx := strings.Index(domain, "://"); idx != -1 {
		domain = domain[idx+3:]
	}
	if idx := strings.Index(domain, "/"); idx != -1 {
		domain = domain[:idx]
	}
	if host, _, err := net.SplitHostPort(domain); err == nil {
		domain = host
	}
	domain = strings.TrimPrefix(domain, "www.")

	t, err := h.tenantUC.ResolveTenantByDomain(r.Context(), domain)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Tenant lookup failed: %s", err.Error()))
		return
	}
	if t == nil {
		h.respondError(w, http.StatusNotFound, "NOT_FOUND", "No tenant found for the given domain.")
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"tenant_id":     t.ID,
		"name":          t.Name,
		"status":        t.Status,
		"domain_suffix": t.DomainSuffix,
	})
}

func (h *HTTPHandler) ListTenants(w http.ResponseWriter, r *http.Request) {
	tenants, err := h.tenantUC.ListTenants(r.Context())
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to list tenants: %s", err.Error()))
		return
	}

	out := make([]map[string]any, 0, len(tenants))
	for _, t := range tenants {
		var userCount int
		if err := h.pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM identity.users WHERE tenant_id = $1::uuid`, t.ID).Scan(&userCount); err != nil {
			h.logger.Warn("failed to count users for tenant", slog.String("tenant_id", t.ID), slog.String("error", err.Error()))
		}

		out = append(out, map[string]any{
			"tenant_id":     t.ID,
			"name":          t.Name,
			"domain_suffix": t.DomainSuffix,
			"status":        t.Status,
			"brand_count":   len(t.Brands),
			"brands":        t.Brands,
			"user_count":    userCount,
			"created_at":    t.CreatedAt.Format(time.RFC3339),
			"updated_at":    t.UpdatedAt.Format(time.RFC3339),
		})
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"tenants": out,
		"total":   len(out),
	})
}

type addBrandRequest struct {
	Name     string `json:"name"`
	CodeName string `json:"code_name"`
}

// AddBrand lets a tenant add an ADDITIONAL brand to their own tenant (e.g. a
// multi-brand tenant like "VI Group" adding "Idea" alongside its existing
// "Vodafone" brand). Deliberately tenant-scoped via X-Tenant-ID (like
// /v1/roles, /v1/groups) rather than living under /v1/tenants/{id}/* --
// that prefix is reserved for platform-admin-only operations.
func (h *HTTPHandler) AddBrand(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req addBrandRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}
	if req.Name == "" || req.CodeName == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "name and code_name are mandatory.")
		return
	}

	brand, err := h.tenantUC.AddBrand(r.Context(), tenantID, req.Name, req.CodeName)
	if err != nil {
		if errors.Is(err, tenant.ErrInactiveConfig) {
			h.respondError(w, http.StatusConflict, "TENANT_NOT_ACTIVE", "Brands can only be added while the tenant is Active.")
			return
		}
		if errors.Is(err, tenant.ErrBrandCodeExists) {
			h.respondError(w, http.StatusConflict, "BRAND_CODE_EXISTS", "A brand with this code name already exists for this tenant.")
			return
		}
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to add brand: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, map[string]any{
		"brand_id":   brand.ID,
		"name":       brand.Name,
		"code_name":  brand.CodeName,
		"created_at": brand.CreatedAt.Format(time.RFC3339),
	})
}

func (h *HTTPHandler) ListBrands(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	brands, err := h.tenantUC.ListBrands(r.Context(), tenantID)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to list brands: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"brands": brands})
}

// brandBelongsToTenant guards every path that accepts a client-supplied
// brand_id when creating/inviting a user. Without this, a caller could
// target a brand_id belonging to a DIFFERENT tenant -- identity.users and
// identity.user_invites have no DB-level FK from brand_id to
// tenancy.brands(tenant_id), so that mismatch would persist silently
// rather than fail loudly.
func (h *HTTPHandler) brandBelongsToTenant(ctx context.Context, tenantID, brandID string) (bool, error) {
	brands, err := h.tenantUC.ListBrands(ctx, tenantID)
	if err != nil {
		return false, err
	}
	for _, b := range brands {
		if b.ID == brandID {
			return true, nil
		}
	}
	return false, nil
}

// ─── USER APIs ────────────────────────────────────────────────────────────────

type onboardUserRequest struct {
	Email    string                     `json:"email"`
	FullName string                     `json:"full_name"`
	BrandID  string                     `json:"brand_id"`
	Password string                     `json:"password"`
	Rules    []authorization.PolicyRule `json:"rules"`
}

// OnboardUser creates a fully usable tenant operator in one call: registers
// the user, binds a password credential, activates the account, and — if
// any permission rules were selected — grants them via a user-scoped
// AccessPolicy. Previously this only registered the user with no
// credential, leaving them permanently stuck in "Registered" with no way
// to ever log in.
func (h *HTTPHandler) OnboardUser(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req onboardUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}

	if req.Email == "" || req.FullName == "" || req.BrandID == "" || req.Password == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Email, FullName, BrandID and Password are required onboard fields.")
		return
	}
	if len(req.Password) < 12 {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Password must be at least 12 characters.")
		return
	}

	if ok, err := h.brandBelongsToTenant(r.Context(), tenantID, req.BrandID); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to validate brand: %s", err.Error()))
		return
	} else if !ok {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "brand_id does not belong to this tenant.")
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to hash password.")
		return
	}

	userID := newUUID()
	if err := h.userUC.RegisterUser(r.Context(), userID, tenantID, req.BrandID, req.Email, req.FullName); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("User registration failed: %s", err.Error()))
		return
	}

	credID := newUUID()
	if err := h.credUC.BindCredential(r.Context(), credID, userID, string(hash), ""); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to bind credential: %s", err.Error()))
		return
	}

	if err := h.userUC.ActivateUser(r.Context(), userID, credID); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to activate user: %s", err.Error()))
		return
	}

	if len(req.Rules) > 0 {
		hmacKey := []byte(h.policyHMACKey)
		if err := h.authzUC.CreatePolicy(r.Context(), newUUID(), tenantID, "User-Access-"+req.Email, "User", userID, req.Rules, hmacKey); err != nil {
			h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("User created but granting access failed: %s", err.Error()))
			return
		}
	}

	h.respondJSON(w, http.StatusCreated, map[string]any{
		"user_id":    userID,
		"email":      req.Email,
		"status":     "Active",
		"created_at": time.Now().UTC().Format(time.RFC3339),
	})
}

type inviteUserRequest struct {
	Email    string `json:"email"`
	FullName string `json:"full_name"`
	BrandID  string `json:"brand_id"` // optional; defaults to the caller's brand
}

// CreateInvite issues a pending invite for a prospective user and emails them a
// tokenized acceptance link. The user is not created until they accept and set
// a password (see AcceptInvite). Tenant-scoped; requires tenant:user:create.
func (h *HTTPHandler) CreateInvite(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req inviteUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	if req.Email == "" || req.FullName == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "email and full_name are required.")
		return
	}

	brandID := req.BrandID
	if brandID == "" {
		brandID = GetBrandID(r.Context())
	}
	if brandID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "brand_id is required (absent from token and body).")
		return
	}
	if ok, err := h.brandBelongsToTenant(r.Context(), tenantID, brandID); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to validate brand: %s", err.Error()))
		return
	} else if !ok {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "brand_id does not belong to this tenant.")
		return
	}

	// Reject if the email already belongs to a user in this tenant.
	existing, err := h.userRepo.GetByEmail(r.Context(), tenantID, req.Email)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to check existing user: %s", err.Error()))
		return
	}
	if existing != nil {
		h.respondError(w, http.StatusConflict, "CONFLICT", "A user with this email already exists in this tenant.")
		return
	}

	invitedBy := ""
	if claims := GetClaims(r.Context()); claims != nil {
		invitedBy = claims.Sub
	}

	rawToken, inv, err := h.inviteUC.CreateInvite(r.Context(), tenantID, brandID, req.Email, req.FullName, invitedBy, h.inviteTTL)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to create invite: %s", err.Error()))
		return
	}

	acceptURL := h.buildAcceptURL(rawToken)
	subject, htmlBody, textBody := mailtemplates.InviteEmail(req.FullName, acceptURL, h.orgName)
	if err := h.mailer.Send(r.Context(), req.Email, subject, htmlBody, textBody); err != nil {
		// The invite row exists but the link never reached the invitee. Surface
		// the failure so the operator retries rather than assuming success.
		h.logger.Error("failed to send invite email",
			slog.String("invite_id", inv.ID),
			slog.String("email", req.Email),
			slog.String("error", err.Error()),
		)
		h.respondError(w, http.StatusBadGateway, "MAIL_DELIVERY_FAILED", "Invite was created but the email could not be delivered. Please retry.")
		return
	}

	h.respondJSON(w, http.StatusCreated, map[string]any{
		"invite_id":  inv.ID,
		"email":      inv.Email,
		"status":     inv.Status,
		"expires_at": inv.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

type acceptInviteRequest struct {
	Token    string `json:"token"`
	Password string `json:"password"`
	FullName string `json:"full_name"` // optional override of the invited name
}

// AcceptInvite consumes a valid invite token: it provisions the user, binds the
// supplied password, activates the account and marks the invite accepted.
// Public (no auth) — the token is the credential.
func (h *HTTPHandler) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	var req acceptInviteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}
	if req.Token == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "token is required.")
		return
	}
	if len(req.Password) < 12 {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Password must be at least 12 characters.")
		return
	}

	inv, err := h.inviteUC.ValidateToken(r.Context(), req.Token)
	if err != nil {
		switch {
		case errors.Is(err, inviteUC.ErrExpired):
			h.respondError(w, http.StatusGone, "INVITE_EXPIRED", "This invitation has expired. Please request a new one.")
		case errors.Is(err, inviteUC.ErrInvalidToken):
			h.respondError(w, http.StatusUnauthorized, "INVALID_TOKEN", "This invitation link is invalid or has already been used.")
		default:
			h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to validate invite: %s", err.Error()))
		}
		return
	}

	fullName := inv.FullName
	if strings.TrimSpace(req.FullName) != "" {
		fullName = req.FullName
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to hash password.")
		return
	}

	userID := newUUID()
	if err := h.userUC.RegisterUser(r.Context(), userID, inv.TenantID, inv.BrandID, inv.Email, fullName); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("User registration failed: %s", err.Error()))
		return
	}

	credID := newUUID()
	if err := h.credUC.BindCredential(r.Context(), credID, userID, string(hash), ""); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to bind credential: %s", err.Error()))
		return
	}

	if err := h.userUC.ActivateUser(r.Context(), userID, credID); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to activate user: %s", err.Error()))
		return
	}

	if err := h.inviteUC.MarkAccepted(r.Context(), inv); err != nil {
		// User is live; failing to close the invite would let the token be
		// reused. Log loudly — the unique email index still blocks a second
		// account, but the invite should be marked accepted.
		h.logger.Error("user activated but failed to mark invite accepted",
			slog.String("invite_id", inv.ID),
			slog.String("user_id", userID),
			slog.String("error", err.Error()),
		)
	}

	h.respondJSON(w, http.StatusCreated, map[string]any{
		"user_id":    userID,
		"email":      inv.Email,
		"status":     "Active",
		"created_at": time.Now().UTC().Format(time.RFC3339),
	})
}

// buildAcceptURL composes the frontend acceptance link carrying the raw token.
func (h *HTTPHandler) buildAcceptURL(rawToken string) string {
	base := strings.TrimRight(h.appBaseURL, "/")
	q := url.Values{}
	q.Set("token", rawToken)
	return fmt.Sprintf("%s/accept-invite?%s", base, q.Encode())
}

func (h *HTTPHandler) ListUsers(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var users []map[string]string

	rows, err := h.pool.Query(r.Context(),
		`SELECT id, email, full_name, status, created_at FROM identity.users WHERE tenant_id = $1::uuid ORDER BY created_at DESC LIMIT 100`,
		tenantID,
	)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to list users: %s", err.Error()))
		return
	}
	defer rows.Close()
	for rows.Next() {
		var idUUID, email, fullName, status string
		var createdAt time.Time
		if err := rows.Scan(&idUUID, &email, &fullName, &status, &createdAt); err != nil {
			h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to scan user row: %s", err.Error()))
			return
		}
		users = append(users, map[string]string{
			"user_id":    idUUID,
			"email":      email,
			"full_name":  fullName,
			"status":     status,
			"created_at": createdAt.UTC().Format(time.RFC3339),
		})
	}
	if err := rows.Err(); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Error iterating user rows: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"users": users,
		"total": len(users),
	})
}

// ListAuditTrails exposes the tamper-evident audit hash chain for a tenant.
// Any authenticated caller with audit:read may view their OWN tenant's
// history (via authTenantChain's normal X-Tenant-ID handling); a platform
// admin may view any tenant's history the same way other platform-console
// routes work. If any row's signature fails to verify against its true
// predecessor, the request fails closed with 409 rather than silently
// returning data that may have been tampered with — see
// internal/usecase/audit/audit.go ListAuditTrails.
func (h *HTTPHandler) ListAuditTrails(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	q := r.URL.Query()
	actorID := q.Get("actor_id")
	eventType := q.Get("event_type")
	cursor := q.Get("cursor")

	limit := 50
	if raw := q.Get("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	var startTime, endTime time.Time
	if raw := q.Get("start_time"); raw != "" {
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
			startTime = parsed
		}
	}
	if raw := q.Get("end_time"); raw != "" {
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
			endTime = parsed
		}
	}

	logs, nextCursor, err := h.auditUC.ListAuditTrails(r.Context(), tenantID, actorID, eventType, startTime, endTime, limit, cursor)
	if err != nil {
		if errors.Is(err, audit.ErrInvalidSignature) {
			h.respondError(w, http.StatusConflict, "AUDIT_CHAIN_TAMPERED", "Audit hash-chain verification failed - this tenant's audit history may have been tampered with.")
			return
		}
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to list audit trails: %s", err.Error()))
		return
	}

	// row_signature is server-side tamper-evidence (ZN-ADR-018) - already
	// verified internally by the usecase above, never returned on the wire.
	out := make([]map[string]any, 0, len(logs))
	for _, l := range logs {
		out = append(out, map[string]any{
			"id":         l.ID,
			"tenant_id":  l.TenantID,
			"event_type": l.EventType,
			"actor_id":   l.ActorID,
			"actor_type": l.ActorType,
			"client_ip":  l.ClientIP,
			"user_agent": l.UserAgent,
			"payload":    l.PayloadJSON,
			"timestamp":  l.Timestamp.UTC().Format(time.RFC3339),
		})
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"audit_trails": out,
		"next_cursor":  nextCursor,
	})
}

// GetMe resolves the caller's own identity, roles and effective permissions.
// This is what powers permission-aware UI: rather than trusting the coarse
// role_tenant_admin/role_platform_admin claim alone, the frontend renders
// nav/actions from the actual policy rules bound to this user (directly or
// via group membership).
func (h *HTTPHandler) GetMe(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if claims == nil {
		h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing subject credentials.")
		return
	}

	isPlatformAdmin := false
	for _, role := range claims.Roles {
		if role == "role_platform_admin" {
			isPlatformAdmin = true
			break
		}
	}

	rules, err := h.authzUC.GetEffectivePermissions(r.Context(), claims.TenantID, claims.Sub)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to resolve permissions: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"user_id":           claims.Sub,
		"email":             claims.Email,
		"tenant_id":         claims.TenantID,
		"brand_id":          claims.BrandID,
		"roles":             claims.Roles,
		"is_platform_admin": isPlatformAdmin,
		"permissions":       rules,
	})
}

// ─── SESSIONS APIs ────────────────────────────────────────────────────────────

func (h *HTTPHandler) ListSessions(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())

	sessions, err := h.sessionRepo.ListByUserID(r.Context(), claims.Sub)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to list sessions: %s", err.Error()))
		return
	}

	sessionsList := make([]map[string]any, 0, len(sessions))
	for _, s := range sessions {
		sessionsList = append(sessionsList, map[string]any{
			"session_id":         s.ID,
			"device_fingerprint": s.DeviceFingerprint,
			"expires_at":         s.ExpiresAt.UTC().Format(time.RFC3339),
			"is_current":         s.ID == claims.Jti,
		})
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"sessions": sessionsList,
	})
}

// ─── AUTHORIZATION APIs ───────────────────────────────────────────────────────

type createRoleRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (h *HTTPHandler) CreateRole(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req createRoleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}

	if req.Name == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Role name parameter is mandatory.")
		return
	}

	// role id column is UUID — generate a real one.
	roleID := newUUID()
	err := h.authzUC.CreateRole(r.Context(), roleID, tenantID, req.Name, req.Description)
	if errors.Is(err, authorization.ErrReservedRoleName) {
		h.respondError(w, http.StatusBadRequest, "RESERVED_ROLE_NAME", "That role name is reserved for administrators. Choose another name.")
		return
	}
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to create role: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, map[string]any{
		"role_id":    roleID,
		"name":       req.Name,
		"created_at": time.Now().UTC().Format(time.RFC3339),
	})
}

func (h *HTTPHandler) ListRoles(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	roles, err := h.authzUC.ListRoles(r.Context(), tenantID)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to list roles: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"roles": roles})
}

func (h *HTTPHandler) ListPermissions(w http.ResponseWriter, r *http.Request) {
	perms, err := h.authzUC.ListPermissions(r.Context())
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to list permissions: %s", err.Error()))
		return
	}

	// Platform-level actions (group_label "platform" -- tenant provisioning,
	// cross-tenant listing) must never be offered to a tenant's own role
	// editor: a tenant admin building a role for their own staff should never
	// even SEE "list all tenants" / "create tenants" as an option, let alone
	// be able to check it. RequireScope already blocks a non-platform-admin
	// from actually exercising such a grant, but that's not a substitute for
	// this filter -- the catalog itself must not leak platform-only actions
	// into a tenant-scoped response in the first place.
	claims := GetClaims(r.Context())
	if claims == nil || !isPlatformLevelRole(claims.Roles) {
		tenantScoped := make([]authorization.Permission, 0, len(perms))
		for _, p := range perms {
			if p.GroupLabel != "platform" {
				tenantScoped = append(tenantScoped, p)
			}
		}
		perms = tenantScoped
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"permissions": perms})
}

type setRolePermissionsRequest struct {
	Rules []authorization.PolicyRule `json:"rules"`
}

func (h *HTTPHandler) GetRolePermissions(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	roleID := r.PathValue("id")
	if roleID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Role ID path parameter is required.")
		return
	}

	rules, err := h.authzUC.GetRolePermissions(r.Context(), tenantID, roleID)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to load role permissions: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"role_id": roleID,
		"rules":   rules,
	})
}

func (h *HTTPHandler) SetRolePermissions(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	roleID := r.PathValue("id")
	if roleID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Role ID path parameter is required.")
		return
	}

	var req setRolePermissionsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}

	hmacKey := []byte(h.policyHMACKey)
	if h.rejectPrivilegedRules(w, r, tenantID, req.Rules) {
		return
	}
	if err := h.authzUC.SetRolePermissions(r.Context(), tenantID, roleID, roleID, req.Rules, hmacKey); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to set role permissions: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"role_id": roleID,
		"rules":   req.Rules,
	})
}

// roleMembershipTarget validates the (roleID, userID) pair a membership change
// is about: both must be UUIDs (authorization.role_members keys on UUID columns,
// so anything else fails as a cast error rather than a clean 4xx), the role must
// belong to the caller's tenant, and the user must exist inside it. Without the
// tenant checks, knowing a bare UUID would be enough to bind a role across a
// tenant boundary. Returns false once it has written the error response.
func (h *HTTPHandler) roleMembershipTarget(w http.ResponseWriter, r *http.Request, roleID, userID string) bool {
	if roleID == "" || userID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Role ID and user ID are required.")
		return false
	}
	if !isUUID(roleID) {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Role ID must be a UUID.")
		return false
	}
	if !isUUID(userID) {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "user_id must be a UUID.")
		return false
	}

	tenantID := GetTenantID(r.Context())

	roles, err := h.authzUC.ListRoles(r.Context(), tenantID)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to load roles: %s", err.Error()))
		return false
	}
	roleFound := false
	for _, role := range roles {
		if role.ID == roleID {
			roleFound = true
			break
		}
	}
	if !roleFound {
		h.respondError(w, http.StatusNotFound, "ROLE_NOT_FOUND", "No such role in this tenant.")
		return false
	}

	u, err := h.userRepo.GetByID(r.Context(), userID)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Database profile read failed.")
		return false
	}
	if u == nil || u.TenantID != tenantID {
		h.respondError(w, http.StatusNotFound, "USER_NOT_FOUND", "No such user in this tenant.")
		return false
	}
	return true
}

func (h *HTTPHandler) AssignRoleMember(w http.ResponseWriter, r *http.Request) {
	roleID := r.PathValue("id")

	var req addGroupMemberRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}
	if !h.roleMembershipTarget(w, r, roleID, req.UserID) {
		return
	}

	if err := h.authzUC.AssignRoleToUser(r.Context(), GetTenantID(r.Context()), roleID, req.UserID); err != nil {
		if h.respondMembershipError(w, err) {
			return
		}
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to assign role: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"role_id": roleID, "user_id": req.UserID, "status": "Assigned"})
}

func (h *HTTPHandler) RemoveRoleMember(w http.ResponseWriter, r *http.Request) {
	roleID := r.PathValue("id")
	userID := r.PathValue("userId")
	if !h.roleMembershipTarget(w, r, roleID, userID) {
		return
	}

	if err := h.authzUC.RemoveRoleFromUser(r.Context(), GetTenantID(r.Context()), roleID, userID); err != nil {
		if h.respondMembershipError(w, err) {
			return
		}
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to remove role assignment: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"role_id": roleID, "user_id": userID, "status": "Removed"})
}

func (h *HTTPHandler) ListRoleMembers(w http.ResponseWriter, r *http.Request) {
	roleID := r.PathValue("id")
	if roleID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Role ID path parameter is required.")
		return
	}
	if !isUUID(roleID) {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Role ID must be a UUID.")
		return
	}

	userIDs, err := h.authzUC.GetRoleMembers(r.Context(), GetTenantID(r.Context()), roleID)
	if err != nil {
		if h.respondMembershipError(w, err) {
			return
		}
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to list role members: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"role_id": roleID, "user_ids": userIDs})
}

type mapPolicyRequest struct {
	SubjectID   string                     `json:"subject_id"`
	SubjectType string                     `json:"subject_type"`
	Rules       []authorization.PolicyRule `json:"rules"`
}

func (h *HTTPHandler) MapPolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req mapPolicyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}

	if req.SubjectID == "" || req.SubjectType == "" || len(req.Rules) == 0 {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "subject_id, subject_type and rules list are mandatory fields.")
		return
	}

	// A wildcard allow rule (action="*", resource="*") grants full access to
	// whatever it's bound to — equivalent to platform/tenant admin. Only a
	// caller who already holds that level of access may grant it to someone
	// else; otherwise any subject with plain "tenant:policy:write" could
	// escalate themselves (or anyone) to full admin. Bootstrap and the
	// create-tenant-admin flow bind wildcard policies directly via the
	// usecase, not through this endpoint, so they are unaffected.
	if h.rejectPrivilegedRules(w, r, tenantID, req.Rules) {
		return
	}

	// policy id column is UUID — generate a real one.
	policyID := newUUID()
	policyName := "Policy-" + req.SubjectID

	// Call Usecase
	hmacKey := []byte(h.policyHMACKey)
	err := h.authzUC.CreatePolicy(r.Context(), policyID, tenantID, policyName, req.SubjectType, req.SubjectID, req.Rules, hmacKey)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to create dynamic policy: %s", err.Error()))
		return
	}

	// Per ZN-ADR-018, the policy signature is server-side tamper-evidence —
	// verified internally via AccessPolicy.Verify, never returned on the
	// public wire (see TestIdentityDenylist). The previous hardcoded
	// placeholder signature violated that rule; the fix is to drop the field,
	// not to return a real one.
	h.respondJSON(w, http.StatusCreated, map[string]any{
		"policy_id":  policyID,
		"subject_id": req.SubjectID,
		"status":     "Active",
	})
}

// containsWildcardAllow reports whether any rule grants unrestricted access
// (effect=allow, action_pattern="*", resource_pattern="*").
func containsWildcardAllow(rules []authorization.PolicyRule) bool {
	for _, rule := range rules {
		if strings.ToLower(rule.Effect) == "allow" && rule.ActionPattern == "*" && rule.ResourcePattern == "*" {
			return true
		}
	}
	return false
}

// rejectPrivilegedRules writes a 403 and returns true when rules would grant
// more than a tenant user may hand out: a full wildcard (only an admin may
// grant it), or a platform-level action outside the platform tenant.
// MapPolicy, SetRolePermissions and SetGroupPermissions all write rules that
// end up in the roles claim, so all three must apply the same check.
func (h *HTTPHandler) rejectPrivilegedRules(w http.ResponseWriter, r *http.Request, tenantID string, rules []authorization.PolicyRule) bool {
	if containsWildcardAllow(rules) {
		claims := GetClaims(r.Context())
		if claims == nil || !hasAdminRole(claims.Roles) {
			h.respondError(w, http.StatusForbidden, "UNAUTHORIZED", "Wildcard resource policies can only be granted by a platform or tenant admin.")
			return true
		}
	}
	if h.isPlatformTenant(r.Context(), tenantID) {
		return false
	}
	for _, rule := range rules {
		if strings.ToLower(rule.Effect) != "allow" || (rule.ActionPattern == "*" && rule.ResourcePattern == "*") {
			continue
		}
		if authorization.IsPlatformLevelAction(rule.ActionPattern) {
			h.respondError(w, http.StatusForbidden, "PLATFORM_ACTION_NOT_ALLOWED",
				fmt.Sprintf("Action %q is platform-level and cannot be granted inside a tenant.", rule.ActionPattern))
			return true
		}
	}
	return false
}

// hasAdminRole mirrors the admin-bypass check in RequireScope (middleware.go)
// so the two stay consistent about what counts as "already an admin".
func hasAdminRole(roles []string) bool {
	for _, role := range roles {
		if role == "role_tenant_admin" || role == "role_platform_admin" || role == "Platform Owner" || role == "Tenant Admin" {
			return true
		}
	}
	return false
}

// respondMembershipError maps the tenant-scoped not-found errors of the
// role/group membership usecases to client responses. A role, group or user in
// another tenant gets the same 404 as one that does not exist. Returns false
// (and writes nothing) for any other error.
func (h *HTTPHandler) respondMembershipError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, authorization.ErrRoleNotFound):
		h.respondError(w, http.StatusNotFound, "ROLE_NOT_FOUND", "No such role in this tenant.")
	case errors.Is(err, authorization.ErrGroupNotFound):
		h.respondError(w, http.StatusNotFound, "NOT_FOUND", "No such group in this tenant.")
	case errors.Is(err, authorization.ErrMemberNotFound):
		h.respondError(w, http.StatusNotFound, "USER_NOT_FOUND", "No such user in this tenant.")
	case errors.Is(err, authorization.ErrGroupHumanOnly):
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Groups can only contain human users.")
	default:
		return false
	}
	return true
}

type addGroupMemberRequest struct {
	UserID string `json:"user_id"`
}

func (h *HTTPHandler) ManageGroupMembership(w http.ResponseWriter, r *http.Request) {
	// Native Standard Library Wildcard extraction from Path
	groupID := r.PathValue("id")
	if groupID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Group ID path value is mandatory.")
		return
	}

	var req addGroupMemberRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}

	if req.UserID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "user_id is a required JSON body parameter.")
		return
	}
	if !isUUID(groupID) || !isUUID(req.UserID) {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Group ID and user_id must be UUIDs.")
		return
	}

	err := h.authzUC.AddGroupMember(r.Context(), GetTenantID(r.Context()), groupID, req.UserID)
	if err != nil {
		if h.respondMembershipError(w, err) {
			return
		}
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to map user to group: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"group_id": groupID,
		"user_id":  req.UserID,
		"status":   "Linked",
	})
}

type createGroupRequest struct {
	Name string `json:"name"`
}

func (h *HTTPHandler) CreateGroup(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req createGroupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}
	if req.Name == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Group name parameter is mandatory.")
		return
	}

	groupID := newUUID()
	if err := h.authzUC.CreateGroup(r.Context(), groupID, tenantID, req.Name); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to create group: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusCreated, map[string]any{
		"group_id":   groupID,
		"name":       req.Name,
		"created_at": time.Now().UTC().Format(time.RFC3339),
	})
}

func (h *HTTPHandler) ListGroups(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	groups, err := h.authzUC.ListGroups(r.Context(), tenantID)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to list groups: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

func (h *HTTPHandler) GetGroupPermissions(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	groupID := r.PathValue("id")
	if groupID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Group ID path parameter is required.")
		return
	}

	rules, err := h.authzUC.GetGroupPermissions(r.Context(), tenantID, groupID)
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to load group permissions: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"group_id": groupID,
		"rules":    rules,
	})
}

func (h *HTTPHandler) SetGroupPermissions(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())
	groupID := r.PathValue("id")
	if groupID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Group ID path parameter is required.")
		return
	}

	var req setRolePermissionsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse json request payload.")
		return
	}

	hmacKey := []byte(h.policyHMACKey)
	if h.rejectPrivilegedRules(w, r, tenantID, req.Rules) {
		return
	}
	if err := h.authzUC.SetGroupPermissions(r.Context(), tenantID, groupID, groupID, req.Rules, hmacKey); err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to set group permissions: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{
		"group_id": groupID,
		"rules":    req.Rules,
	})
}

func (h *HTTPHandler) ListGroupMembers(w http.ResponseWriter, r *http.Request) {
	groupID := r.PathValue("id")
	if groupID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Group ID path parameter is required.")
		return
	}
	if !isUUID(groupID) {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Group ID must be a UUID.")
		return
	}

	userIDs, err := h.authzUC.GetGroupMembers(r.Context(), GetTenantID(r.Context()), groupID)
	if err != nil {
		if h.respondMembershipError(w, err) {
			return
		}
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to list group members: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"group_id": groupID, "user_ids": userIDs})
}

func (h *HTTPHandler) RemoveGroupMemberHandler(w http.ResponseWriter, r *http.Request) {
	groupID := r.PathValue("id")
	userID := r.PathValue("userId")
	if groupID == "" || userID == "" {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Group ID and user ID path parameters are required.")
		return
	}
	if !isUUID(groupID) || !isUUID(userID) {
		h.respondError(w, http.StatusBadRequest, "BAD_REQUEST", "Group ID and user ID must be UUIDs.")
		return
	}

	if err := h.authzUC.RemoveGroupMember(r.Context(), GetTenantID(r.Context()), groupID, userID); err != nil {
		if h.respondMembershipError(w, err) {
			return
		}
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", fmt.Sprintf("Failed to remove group member: %s", err.Error()))
		return
	}

	h.respondJSON(w, http.StatusOK, map[string]any{"group_id": groupID, "user_id": userID, "status": "Removed"})
}

// ─── OAUTH2 / OIDC PROVIDER APIs ──────────────────────────────────────────────

// OIDCConfig serves the OIDC discovery document.
//
// The issuer is read from OIDC_ISSUER rather than hardcoded. It used to name
// https://identity.zoikonex.com unconditionally, which meant every non-production
// deployment published a discovery document pointing clients at production —
// a staging client would then validate tokens against the wrong JWKS and fail
// in a way that looks like a token bug rather than a config one.
func (h *HTTPHandler) OIDCConfig(w http.ResponseWriter, r *http.Request) {
	issuer := os.Getenv("OIDC_ISSUER")
	if issuer == "" {
		issuer = "https://identity.zoikonex.com"
	}
	issuer = strings.TrimRight(issuer, "/")

	h.respondJSON(w, http.StatusOK, map[string]any{
		"issuer":                                issuer,
		"authorization_endpoint":                issuer + "/oauth/v1/authorize",
		"token_endpoint":                        issuer + "/oauth/v1/token",
		"jwks_uri":                              issuer + "/oauth/v1/jwks",
		"scopes_supported":                      []string{"openid", "profile", "email", "platform:admin:read", "platform:admin:write", "tenant:user:create", "tenant:auth:write"},
		"response_types_supported":              []string{},
		"grant_types_supported":                 []string{"client_credentials"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func (h *HTTPHandler) JWKS(w http.ResponseWriter, r *http.Request) {
	h.respondJSON(w, http.StatusOK, h.jwtManager.GetJWKS())
}

// Authorize is intentionally not implemented: the authorization_code flow has
// no real client/redirect-URI registration or session/login check behind it
// yet, and this endpoint used to blindly 302-redirect to any caller-supplied
// redirect_uri with a static, non-single-use code — an open redirect chained
// with an authentication bypass in TokenExchange's authorization_code case.
// Build proper client + redirect-URI registration and a real login/consent
// step before re-enabling this.
func (h *HTTPHandler) Authorize(w http.ResponseWriter, r *http.Request) {
	h.respondError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "The authorization_code OAuth flow is not yet implemented. Use POST /v1/sessions for interactive login.")
}

func (h *HTTPHandler) TokenExchange(w http.ResponseWriter, r *http.Request) {
	grantType := r.FormValue("grant_type")
	if grantType == "" {
		// Attempt to parse JSON body fallback
		var jsonBody map[string]string
		if json.NewDecoder(r.Body).Decode(&jsonBody) == nil {
			grantType = jsonBody["grant_type"]
		}
	}

	switch grantType {
	case "authorization_code":
		// Not implemented — see Authorize's doc comment. This used to mint a
		// valid, signed tenant-admin JWT for a hardcoded identity without
		// ever validating the "code" parameter at all (i.e. unconditional
		// authentication bypass for anyone who could reach this endpoint).
		h.respondError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "The authorization_code OAuth flow is not yet implemented. Use POST /v1/sessions for interactive login.")

	case "client_credentials":
		clientID := r.FormValue("client_id")
		clientSecret := r.FormValue("client_secret")

		cc, err := h.saRepo.GetClientByID(r.Context(), clientID)
		if err != nil {
			h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Database client credential query failed.")
			return
		}
		if cc == nil {
			h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid Client ID or secret.")
			return
		}

		// Verify client secret. No plaintext fallback (see Login's verifyFn).
		if bcrypt.CompareHashAndPassword([]byte(cc.ClientSecretHash), []byte(clientSecret)) != nil {
			h.respondError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid Client ID or secret.")
			return
		}

		// Retrieve the technical SA profile
		sa, err := h.saRepo.GetByID(r.Context(), cc.ServiceAccountID)
		if err != nil || sa == nil {
			h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Associated Service Account details missing.")
			return
		}

		sessionID := "ses_cc_" + cc.ID
		// From the service account's own tenant, never from the client.
		platformTenant := h.isPlatformTenant(r.Context(), sa.TenantID)
		claims := JWTClaims{
			Iss:          "https://identity.zoikonex.com",
			Sub:          sa.ID,
			Aud:          "https://api.zoikonex.com",
			Exp:          time.Now().Add(15 * time.Minute).Unix(),
			Nbf:          time.Now().Unix(),
			Iat:          time.Now().Unix(),
			Jti:          sessionID,
			TenantID:     sa.TenantID,
			BrandID:      sa.BrandID,
			IdentityType: "Machine",
			Email:        sa.TechnicalName + "@serviceaccount.zoikonex.internal",
			Groups:       []string{},
			// Allowed scopes become the roles claim verbatim, so filter them
			// the way deriveRoles filters a user's role names and actions.
			Roles:          h.filterClientScopes(r.Context(), sa.TenantID, cc.ClientID, cc.AllowedScopes, platformTenant),
			PlatformTenant: platformTenant,
		}

		accessToken, err := h.jwtManager.SignToken(claims)
		if err != nil {
			h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to sign client credentials token.")
			return
		}

		h.respondJSON(w, http.StatusOK, map[string]any{
			"access_token": accessToken,
			"token_type":   "Bearer",
			"expires_in":   900,
		})

	default:
		h.respondError(w, http.StatusBadRequest, "UNSUPPORTED_GRANT_TYPE", "Requested grant_type is not supported by ZoikoNex.")
	}
}
