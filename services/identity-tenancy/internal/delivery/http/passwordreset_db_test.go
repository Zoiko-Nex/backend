package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/packages/platform/healthcheck"
	"github.com/zoiko/zoikonex/packages/platform/stepup"

	"zoikonex/identity-tenancy/internal/bootstrap"
	"zoikonex/identity-tenancy/internal/config"
	"zoikonex/identity-tenancy/internal/domain/mfa"
	"zoikonex/identity-tenancy/internal/domain/session"
	"zoikonex/identity-tenancy/internal/domain/tenant"
	"zoikonex/identity-tenancy/internal/repository/postgres"
	auditUC "zoikonex/identity-tenancy/internal/usecase/audit"
	authzUC "zoikonex/identity-tenancy/internal/usecase/authorization"
	identityUC "zoikonex/identity-tenancy/internal/usecase/identity"
	inviteUC "zoikonex/identity-tenancy/internal/usecase/invite"
	mfaUC "zoikonex/identity-tenancy/internal/usecase/mfa"
	resetUC "zoikonex/identity-tenancy/internal/usecase/passwordreset"
	staffUC "zoikonex/identity-tenancy/internal/usecase/staff"
	tenantUC "zoikonex/identity-tenancy/internal/usecase/tenant"
)

// memSessions stands in for Redis. With down set, clearing sessions fails.
type memSessions struct {
	mu   sync.Mutex
	all  map[string]*session.Session
	down bool
}

func (m *memSessions) Create(_ context.Context, s *session.Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := *s
	m.all[s.RefreshTokenHash] = &c
	return nil
}
func (m *memSessions) GetByID(context.Context, string) (*session.Session, error) { return nil, nil }
func (m *memSessions) GetByRefreshToken(context.Context, string) (*session.Session, error) {
	return nil, nil
}
func (m *memSessions) Delete(context.Context, string) error { return nil }
func (m *memSessions) DeleteByUserID(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return errors.New("redis away")
	}
	for k, s := range m.all {
		if s.UserID == id {
			delete(m.all, k)
		}
	}
	return nil
}
func (m *memSessions) ListByUserID(context.Context, string) ([]*session.Session, error) {
	return nil, nil
}
func (m *memSessions) ConsumeByRefreshToken(_ context.Context, h string) (*session.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.all[h]
	delete(m.all, h)
	return s, nil
}

type memMail struct {
	mu   sync.Mutex
	sent []string // "to|subject|text|html"
	fail bool
}

func (m *memMail) Send(_ context.Context, to, subject, html, text string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("refused")
	}
	m.sent = append(m.sent, to+"|"+subject+"|"+text+"|"+html)
	return nil
}

type resetWorld struct {
	t        *testing.T
	pool     *pgxpool.Pool
	srv      http.Handler
	mail     *memMail
	sessions *memSessions
	resets   *resetUC.Usecase
	jwt      *JWTManager
	h        *HTTPHandler
	boot     func(password string) error
	tenantID string
	brandID  string
	stepUp   string // sent as X-Step-Up-Token when set
}

const platformDomain = "platform.zoikonex.io"

func newResetWorld(t *testing.T) *resetWorld {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tx, out := postgres.NewTxManager(pool), postgres.NewOutboxRepository(pool)
	users, creds, sas := postgres.NewUserRepository(pool), postgres.NewCredentialRepository(pool), postgres.NewServiceAccountRepository(pool)
	w := &resetWorld{t: t, pool: pool, mail: &memMail{}, sessions: &memSessions{all: map[string]*session.Session{}}}
	tenants := tenantUC.NewTenantUsecase(postgres.NewTenantRepository(pool), out, tx)
	credUC := identityUC.NewCredentialUsecase(creds, out, tx)
	sessUC := identityUC.NewSessionUsecase(w.sessions, out, tx)
	authz := authzUC.NewAuthorizationUsecase(postgres.NewRoleRepository(pool), postgres.NewPermissionRepository(pool), postgres.NewAccessPolicyRepository(pool), postgres.NewGroupRepository(pool), users, sas, out, tx)
	audits := auditUC.NewAuditUsecase(postgres.NewAuditTrailRepository(pool), out)
	second := mfaUC.NewUsecase(postgres.NewMFARepository(pool), postgres.NewTenantPolicyRepository(pool), out, tx)
	if w.jwt, err = NewJWTManager(); err != nil {
		t.Fatal(err)
	}
	w.h = NewHTTPHandler(log, w.jwt, pool, tenants, identityUC.NewUserUsecase(users, out, tx), credUC, identityUC.NewServiceAccountUsecase(sas, out, tx),
		sessUC, authz, audits, users, sas, w.sessions, inviteUC.NewInviteUsecase(postgres.NewInviteRepository(pool), out, tx), second, w.mail,
		platformDomain, "https://site.test", 72*time.Hour, "ZoikoNex", "test-key")
	w.resets = resetUC.New(resetUC.Deps{Repo: postgres.NewPasswordResetRepository(pool), Users: users, Creds: credUC, MFA: second, Sessions: sessUC,
		Outbox: out, Audit: audits, Tx: tx, Mail: w.mail, MailReady: true, BaseURL: "https://site.test/", SetupTTL: 72 * time.Hour, Logger: log})
	w.h.SetPasswordResets(w.resets)
	w.h.SetNotifications(postgres.NewNotificationRepository(pool))
	w.h.SetStaff(staffUC.New(staffUC.Deps{Users: users, Accounts: identityUC.NewUserUsecase(users, out, tx), Creds: credUC, MFA: second,
		Sessions: sessUC, Access: authz, Audit: audits, Tx: tx, Logger: log}))
	w.srv = NewHTTPServer(config.Config{}, log, w.h, w.jwt, healthcheck.New("test")).server.Handler
	w.boot = func(password string) error {
		return bootstrap.ReconcileSuperAdmin(ctx, pool, config.Config{BootstrapSuperAdminEnabled: true, BootstrapSuperAdminEmail: "root@zoikonex.test",
			BootstrapSuperAdminPassword: password, BootstrapSuperAdminFullName: "Root Admin", BootstrapPlatformDomainSuffix: platformDomain,
			BootstrapPlatformBrandCode: "platform-ops", PolicyHMACKey: "test-key"}, log, tx, users, creds, out, authz, audits)
	}
	w.tenantID, w.brandID = w.tenant()
	return w
}

func (w *resetWorld) tenant() (string, string) {
	w.t.Helper()
	slug, b := "t"+uuid.NewString()[:8], tenant.Brand{ID: uuid.NewString(), Name: "Brand", CodeName: "b" + uuid.NewString()[:8]}
	id := uuid.NewString()
	if err := w.h.tenantUC.ProvisionTenant(context.Background(), id, "Tenant "+slug, slug+".test", []tenant.Brand{b}); err != nil {
		w.t.Fatal(err)
	}
	if err := w.h.tenantUC.ActivateTenant(context.Background(), id); err != nil {
		w.t.Fatal(err)
	}
	var brand string
	if err := w.pool.QueryRow(context.Background(), `SELECT id::text FROM tenancy.brands WHERE tenant_id = $1::uuid`, id).Scan(&brand); err != nil {
		w.t.Fatal(err)
	}
	return id, brand
}

func (w *resetWorld) call(method, path, tenantID, bearer string, body map[string]any) (int, map[string]any) {
	w.t.Helper()
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	if tenantID != "" {
		r.Header.Set("X-Tenant-ID", tenantID)
	}
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	if w.stepUp != "" {
		r.Header.Set(stepup.Header, w.stepUp)
	}
	rec := httptest.NewRecorder()
	w.srv.ServeHTTP(rec, r)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// want calls and checks the status and, when it is not empty, the error code.
func (w *resetWorld) want(status int, code, method, path, tenantID, bearer string, body map[string]any) map[string]any {
	w.t.Helper()
	got, out := w.call(method, path, tenantID, bearer, body)
	if got != status || (code != "" && out["code"] != code) {
		w.t.Fatalf("%s %s: %d %v, want %d %s", method, path, got, out, status, code)
	}
	return out
}

// admin is a token of a tenant administrator, or the platform's.
func (w *resetWorld) token(tenantID string, platform bool, roles ...string) string {
	w.t.Helper()
	return w.sign(uuid.NewString(), tenantID, platform, roles)
}

// tokenFor is a token of a person of the world's tenant.
func (w *resetWorld) tokenFor(sub string, roles ...string) string {
	w.t.Helper()
	return w.sign(sub, w.tenantID, false, roles)
}

func (w *resetWorld) sign(sub, tenantID string, platform bool, roles []string) string {
	w.t.Helper()
	now := time.Now()
	s, err := w.jwt.SignToken(JWTClaims{Iss: "https://identity.zoikonex.com", Aud: "https://api.zoikonex.com", Sub: sub, TenantID: tenantID,
		IdentityType: "Human", Roles: roles, PlatformTenant: platform, Iat: now.Unix(), Nbf: now.Unix(), Exp: now.Add(10 * time.Minute).Unix()})
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

func (w *resetWorld) person(password string) (id, email string) {
	w.t.Helper()
	email = "p" + uuid.NewString()[:8] + "@staff.test"
	out := w.want(201, "", "POST", "/v1/users", w.tenantID, w.token(w.tenantID, false, "role_tenant_admin"),
		map[string]any{"email": email, "full_name": "Pat <b>Staff</b>", "brand_id": w.brandID, "password": password})
	return out["user_id"].(string), email
}

func (w *resetWorld) login(status int, tenantID, email, password string) map[string]any {
	w.t.Helper()
	return w.want(status, "", "POST", "/v1/sessions", tenantID, "", map[string]any{"email": email, "password": password})
}

// ask requests a link and returns the token in the email, or "" if none came.
func (w *resetWorld) ask(tenantID, email string) string {
	w.t.Helper()
	before := len(w.mail.sent)
	w.want(202, "", "POST", "/v1/password-resets", tenantID, "", map[string]any{"email": email})
	w.resets.Wait()
	if len(w.mail.sent) == before {
		return ""
	}
	return tokenIn(w.t, w.mail.sent[len(w.mail.sent)-1])
}

func tokenIn(t *testing.T, mail string) string {
	t.Helper()
	_, rest, ok := strings.Cut(mail, "https://site.test/set-password#token=")
	if !ok || len(rest) < 64 {
		t.Fatalf("no link in %q", mail)
	}
	return rest[:64]
}

func (w *resetWorld) confirm(status int, code, token, password, mfaCode string) map[string]any {
	w.t.Helper()
	return w.want(status, code, "POST", "/v1/password-resets/confirm", "", "", map[string]any{"token": token, "password": password, "mfa_code": mfaCode})
}

const oldPW, newPW = "the-old-password-1", "the-new-password-2"

func TestPasswordResetEndsSessionsAndWorksOnce(t *testing.T) {
	w := newResetWorld(t)
	id, email := w.person(oldPW)
	open := w.login(200, w.tenantID, email, oldPW)
	first, link := w.ask(w.tenantID, strings.ToUpper(email)), w.ask(w.tenantID, email)
	if first == "" || link == "" {
		t.Fatal("no link sent")
	}
	if mail := w.mail.sent[0]; strings.Contains(mail, oldPW) || strings.Contains(strings.SplitN(mail, "<!doctype", 2)[1], "<b>Staff") {
		t.Fatalf("password or unescaped name in the email: %s", mail)
	}
	var stored int
	if err := w.pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM identity.password_resets WHERE token_hash = $1`, link).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("the token itself is stored: %d %v", stored, err)
	}
	if got := w.want(200, "", "POST", "/v1/password-resets/check", "", "", map[string]any{"token": link}); got["email"] != email || got["needs_code"] != false || got["platform"] != false {
		t.Fatalf("check: %v", got)
	}
	w.confirm(400, "PASSWORD_REFUSED", link, "short", "")
	w.confirm(400, "PASSWORD_REFUSED", link, strings.Repeat("x", 73), "")
	w.confirm(409, "PASSWORD_USED_BEFORE", link, oldPW, "")
	w.confirm(410, "LINK_INVALID", strings.Repeat("0", 64), newPW, "")

	w.sessions.down = true // the old session must end even so
	w.confirm(200, "", link, newPW, "")
	w.resets.Wait()
	w.want(401, "UNAUTHORIZED", "POST", "/v1/sessions/refresh", "", "", map[string]any{"refresh_token": open["refresh_token"]})
	w.login(401, w.tenantID, email, oldPW)
	next := w.login(200, w.tenantID, email, newPW)
	w.want(200, "", "POST", "/v1/sessions/refresh", "", "", map[string]any{"refresh_token": next["refresh_token"]})
	w.confirm(410, "LINK_INVALID", link, "another-password-3", "")
	w.confirm(410, "LINK_INVALID", first, "another-password-3", "") // the earlier link ended too
	if last := w.mail.sent[len(w.mail.sent)-1]; !strings.Contains(last, "|Your ZoikoNex password was changed|") {
		t.Fatalf("no notice of the change: %s", last)
	}
	for name, q := range map[string]string{
		"events": `SELECT COUNT(*) FROM audit.outbox WHERE event_type LIKE 'identity.password_reset.%' AND payload_json->>'tenant_id' = '` + w.tenantID + `' AND payload_json->'payload'->>'user_id' = $1`,
		"audit":  `SELECT COUNT(*) FROM audit.audit_trails WHERE event_type LIKE 'PASSWORD_RESET_%' AND actor_id::text = $1`} {
		var n int
		if err := w.pool.QueryRow(context.Background(), q, id).Scan(&n); err != nil || n != 3 {
			t.Fatalf("%s: %d %v, want 3", name, n, err)
		}
	}
	// Taking the old password again is refused: it is in the history.
	w.confirm(409, "PASSWORD_USED_BEFORE", w.ask(w.tenantID, email), oldPW, "")
}

func TestPasswordResetTellsNothingAndIsLimited(t *testing.T) {
	w := newResetWorld(t)
	id, email := w.person(oldPW)
	other, _ := w.tenant()
	if w.ask(w.tenantID, "nobody@staff.test") != "" || w.ask(other, email) != "" {
		t.Fatal("a link was sent for an account that does not exist there")
	}
	w.mail.fail = true
	if w.ask(w.tenantID, email) != "" {
		t.Fatal("sent")
	}
	w.mail.fail = false // a failed email does not count against the limit
	var last string
	for range 3 {
		if last = w.ask(w.tenantID, email); last == "" {
			t.Fatal("refused too early")
		}
	}
	if w.ask(w.tenantID, email) != "" {
		t.Fatal("a fourth link was sent")
	}
	path := "/v1/users/" + id + "/password-reset"
	w.want(429, "TOO_MANY_LINKS", "POST", path, w.tenantID, w.token(w.tenantID, false, "role_tenant_admin"), nil)

	// Five people pressing the button at once: one password wins.
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for i := range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := w.call("POST", "/v1/password-resets/confirm", "", "", map[string]any{"token": last, "password": strings.Repeat(string(rune('a'+i)), 14)})
			mu.Lock()
			defer mu.Unlock()
			if code == 200 {
				won++
			}
		}()
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("%d passwords were set with one link", won)
	}

	// Run out, and an account that is not active.
	_, second := w.person(oldPW)
	late := w.ask(w.tenantID, second)
	if _, err := w.pool.Exec(context.Background(), `UPDATE identity.password_resets SET expires_at = NOW() - INTERVAL '1 second' WHERE status = 'Pending'`); err != nil {
		t.Fatal(err)
	}
	w.want(410, "LINK_INVALID", "POST", "/v1/password-resets/check", "", "", map[string]any{"token": late})
	w.confirm(410, "LINK_INVALID", late, newPW, "")
	if _, err := w.pool.Exec(context.Background(), `UPDATE identity.users SET status = 'Suspended' WHERE email = $1`, second); err != nil {
		t.Fatal(err)
	}
	if w.ask(w.tenantID, second) != "" {
		t.Fatal("a suspended person was sent a link")
	}
	w.resets.Wait()
}

func TestPasswordResetNeedsTheSecondFactor(t *testing.T) {
	w := newResetWorld(t)
	id, email := w.person(oldPW)
	secret, err := mfa.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.pool.Exec(context.Background(), `UPDATE credential.authenticators SET mfa_secret = $2, mfa_enrolled_at = NOW() WHERE identity_id = $1::uuid`, id, secret); err != nil {
		t.Fatal(err)
	}
	waiting := w.login(401, w.tenantID, email, oldPW) // signed in half way with the old password
	link := w.ask(w.tenantID, email)
	if got := w.want(200, "", "POST", "/v1/password-resets/check", "", "", map[string]any{"token": link}); got["needs_code"] != true {
		t.Fatalf("check: %v", got)
	}
	w.confirm(401, "MFA_REQUIRED", link, newPW, "")
	w.confirm(401, "MFA_INVALID_CODE", link, newPW, "000")
	code, err := mfa.Code(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w.confirm(200, "", link, newPW, code)
	w.want(401, "MFA_CHALLENGE_EXPIRED", "POST", "/v1/sessions/mfa", "", "", map[string]any{"step_up_token": waiting["step_up_token"], "mfa_code": code})
	w.login(401, w.tenantID, email, newPW) // the second factor is still on

	guessed := w.ask(w.tenantID, email)
	for range 4 {
		w.confirm(401, "MFA_INVALID_CODE", guessed, "another-password-3", "000")
	}
	w.confirm(429, "MFA_TOO_MANY_ATTEMPTS", guessed, "another-password-3", code)
	w.resets.Wait()
}

func TestPasswordLinksSentByAdministrators(t *testing.T) {
	w := newResetWorld(t)
	id, email := w.person(oldPW)
	other, otherBrand := w.tenant()
	path := "/v1/users/" + id + "/password-reset"
	w.want(403, "", "POST", path, w.tenantID, w.token(w.tenantID, false, "tenant:user:read"), nil)
	w.want(404, "NOT_FOUND", "POST", path, other, w.token(other, false, "role_tenant_admin"), nil)
	if out := w.want(200, "", "POST", path, w.tenantID, w.token(w.tenantID, false, "role_tenant_admin"), nil); len(out) != 3 || out["email"] != email {
		t.Fatalf("the administrator must not be told the link: %v", out)
	}
	w.confirm(200, "", tokenIn(t, w.mail.sent[0]), newPW, "")
	w.resets.Wait()

	// The super admin: a new tenant's administrator chooses their own password.
	root := w.token(uuid.NewString(), true, "role_platform_admin")
	made := map[string]any{"email": "boss@" + other[:8] + ".test", "full_name": "New Boss", "brand_id": otherBrand, "send_email": true}
	if out := w.want(201, "", "POST", "/v1/tenants/"+other+"/admin-user", "", root, made); out["email_sent"] != true {
		t.Fatalf("no email: %v", out)
	}
	mail := w.mail.sent[len(w.mail.sent)-1]
	if !strings.Contains(mail, "|Set your ZoikoNex password|") || !strings.Contains(mail, "72 hours") {
		t.Fatalf("setup email: %s", mail)
	}
	w.want(200, "", "POST", "/v1/tenants/"+other+"/send-credentials", "", root, map[string]any{"email": made["email"], "password": "must-not-be-sent"})
	if strings.Contains(strings.Join(w.mail.sent, ""), "must-not-be-sent") {
		t.Fatal("a password was emailed")
	}
	w.confirm(200, "", tokenIn(t, mail), newPW, "")
	w.login(200, other, made["email"].(string), newPW)
	delete(made, "send_email")
	made["email"] = "second@" + other[:8] + ".test"
	w.want(400, "", "POST", "/v1/tenants/"+other+"/admin-user", "", root, made)
	w.resets.Wait()
}

// The configured super-admin password must not come back at the next start.
func TestSuperAdminResetSurvivesARestart(t *testing.T) {
	w := newResetWorld(t)
	ctx := context.Background()
	boot := func(pw string) {
		t.Helper()
		if err := w.boot(pw); err != nil {
			t.Fatal(err)
		}
	}
	boot(oldPW)
	var platform string
	if err := w.pool.QueryRow(ctx, `SELECT id::text FROM tenancy.tenants WHERE domain_suffix = $1`, platformDomain).Scan(&platform); err != nil {
		t.Fatal(err)
	}
	const root = "root@zoikonex.test"
	if out := w.confirm(200, "", w.ask(platform, root), newPW, ""); out["platform"] != true {
		t.Fatalf("not told to use the super-admin sign-in: %v", out)
	}
	boot(oldPW)
	w.login(200, platform, root, newPW)
	boot("a-third-password-3") // a new configured one still takes over
	w.login(200, platform, root, "a-third-password-3")
	w.login(401, platform, root, newPW)
	w.resets.Wait()
}

func TestPasswordResetSaysWhenEmailIsOff(t *testing.T) {
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, uc := range []*resetUC.Usecase{nil, resetUC.New(resetUC.Deps{MailReady: true}), resetUC.New(resetUC.Deps{BaseURL: "https://site.test"})} {
		if uc != nil {
			h.SetPasswordResets(uc)
		}
		rec := httptest.NewRecorder()
		h.RequestPasswordReset(rec, httptest.NewRequest("POST", "/v1/password-resets", strings.NewReader(`{"email":"a@b.test"}`)))
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "EMAIL_NOT_SET_UP") {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
}
