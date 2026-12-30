package mfa

import (
	"context"
	"errors"
	"testing"
	"time"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/mfa"
)

// ─── Test doubles ────────────────────────────────────────────────────────────

type fakeRepo struct {
	enrolment  *mfa.Enrolment
	recovery   map[string]bool // hash -> used
	challenges map[string]*mfa.Challenge

	activateCalls int
	replaceCalls  int
	disabled      bool
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{recovery: map[string]bool{}, challenges: map[string]*mfa.Challenge{}}
}

func (f *fakeRepo) GetEnrolment(context.Context, string) (*mfa.Enrolment, error) {
	return f.enrolment, nil
}

func (f *fakeRepo) SetPendingSecret(_ context.Context, _, secret string, startedAt time.Time) error {
	if f.enrolment == nil {
		return mfa.ErrNoCredential
	}
	f.enrolment.PendingSecret = secret
	f.enrolment.PendingStartedAt = &startedAt
	return nil
}

func (f *fakeRepo) ActivateEnrolment(_ context.Context, _, pendingSecret string, at time.Time) (bool, error) {
	f.activateCalls++
	if f.enrolment == nil || f.enrolment.PendingSecret != pendingSecret {
		return false, nil
	}
	f.enrolment.Secret = pendingSecret
	f.enrolment.EnrolledAt = &at
	f.enrolment.PendingSecret = ""
	f.enrolment.PendingStartedAt = nil
	return true, nil
}

func (f *fakeRepo) DisableEnrolment(context.Context, string) error {
	f.disabled = true
	if f.enrolment != nil {
		f.enrolment.Secret = ""
		f.enrolment.EnrolledAt = nil
		f.enrolment.PendingSecret = ""
		f.enrolment.PendingStartedAt = nil
	}
	f.recovery = map[string]bool{}
	return nil
}

func (f *fakeRepo) ReplaceRecoveryCodes(_ context.Context, _ string, hashes []string) error {
	f.replaceCalls++
	f.recovery = map[string]bool{}
	for _, h := range hashes {
		f.recovery[h] = false
	}
	return nil
}

func (f *fakeRepo) ConsumeRecoveryCode(_ context.Context, _, hash string) (bool, error) {
	used, ok := f.recovery[hash]
	if !ok || used {
		return false, nil
	}
	f.recovery[hash] = true
	return true, nil
}

func (f *fakeRepo) CancelChallenges(context.Context, string, time.Time) error { return nil }

func (f *fakeRepo) CountUnusedRecoveryCodes(context.Context, string) (int, error) {
	n := 0
	for _, used := range f.recovery {
		if !used {
			n++
		}
	}
	return n, nil
}

func (f *fakeRepo) CreateChallenge(_ context.Context, c *mfa.Challenge) error {
	c.ID = "challenge-" + c.TokenHash[:8]
	stored := *c
	f.challenges[c.TokenHash] = &stored
	return nil
}

func (f *fakeRepo) GetChallenge(_ context.Context, tokenHash string) (*mfa.Challenge, error) {
	c, ok := f.challenges[tokenHash]
	if !ok {
		return nil, nil
	}
	copied := *c
	return &copied, nil
}

func (f *fakeRepo) IncrementChallengeAttempts(_ context.Context, id string) (int, error) {
	for _, c := range f.challenges {
		if c.ID == id {
			c.Attempts++
			return c.Attempts, nil
		}
	}
	return 0, errors.New("challenge not found")
}

func (f *fakeRepo) ConsumeChallenge(_ context.Context, id string, at time.Time) (bool, error) {
	for _, c := range f.challenges {
		if c.ID == id {
			if c.ConsumedAt != nil {
				return false, nil
			}
			c.ConsumedAt = &at
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeRepo) LockFailures(context.Context, string, time.Time) (int, error) { return 0, nil }

func (f *fakeRepo) DeleteExpiredChallenges(context.Context, time.Time) (int64, error) { return 0, nil }

type fakePolicy struct{ required bool }

func (f *fakePolicy) RequireMFA(context.Context, string) (bool, error) { return f.required, nil }
func (f *fakePolicy) SetRequireMFA(_ context.Context, _ string, required bool, _ string) error {
	f.required = required
	return nil
}

type fakeOutbox struct{ events []string }

func (f *fakeOutbox) Create(_ context.Context, o *audit.Outbox) error {
	f.events = append(f.events, o.EventType)
	return nil
}
func (f *fakeOutbox) GetPending(context.Context, int) ([]audit.Outbox, error) { return nil, nil }
func (f *fakeOutbox) MarkProcessed(context.Context, string) error             { return nil }

type passthroughTx struct{}

func (passthroughTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

func newUsecase(t *testing.T, enrolment *mfa.Enrolment) (*usecase, *fakeRepo, *fakePolicy, *fakeOutbox) {
	t.Helper()
	repo := newFakeRepo()
	repo.enrolment = enrolment
	policy := &fakePolicy{}
	outbox := &fakeOutbox{}
	u := &usecase{
		repo:       repo,
		policyRepo: policy,
		outboxRepo: outbox,
		txManager:  passthroughTx{},
		now:        func() time.Time { return time.Now().UTC() },
	}
	return u, repo, policy, outbox
}

func emptyEnrolment() *mfa.Enrolment {
	return &mfa.Enrolment{AuthenticatorID: "auth-1", IdentityID: "user-1"}
}

// ─── Enrolment ───────────────────────────────────────────────────────────────

// The secret must not become the live one until a code proves the user
// actually scanned it. Activating on generation locks out anyone who closes
// the tab mid-enrolment.
func TestBeginEnrolmentLeavesFactorInactive(t *testing.T) {
	u, repo, _, _ := newUsecase(t, emptyEnrolment())

	enrolment, err := u.BeginEnrolment(context.Background(), "user-1", "ZoikoNex", "ops@example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if enrolment.Secret == "" || enrolment.ProvisioningURI == "" {
		t.Fatal("enrolment must return both a secret and a provisioning URI")
	}
	if repo.enrolment.Active() {
		t.Fatal("MFA became active before any code was verified")
	}
	if repo.enrolment.PendingSecret != enrolment.Secret {
		t.Fatal("the generated secret was not stored as pending")
	}
}

func TestBeginEnrolmentRefusesWhenAlreadyActive(t *testing.T) {
	now := time.Now().UTC()
	e := emptyEnrolment()
	e.Secret = "JBSWY3DPEHPK3PXP"
	e.EnrolledAt = &now

	u, _, _, _ := newUsecase(t, e)
	if _, err := u.BeginEnrolment(context.Background(), "user-1", "ZoikoNex", "ops@example.com"); !errors.Is(err, mfa.ErrAlreadyEnrolled) {
		t.Fatalf("error = %v, want ErrAlreadyEnrolled", err)
	}
}

func TestConfirmEnrolmentActivatesAndIssuesRecoveryCodes(t *testing.T) {
	u, repo, _, outbox := newUsecase(t, emptyEnrolment())
	ctx := context.Background()

	enrolment, err := u.BeginEnrolment(ctx, "user-1", "ZoikoNex", "ops@example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	code, err := mfa.Code(enrolment.Secret, time.Now().UTC())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	codes, err := u.ConfirmEnrolment(ctx, "user-1", code)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(codes) != mfa.RecoveryCodeCount {
		t.Fatalf("got %d recovery codes, want %d", len(codes), mfa.RecoveryCodeCount)
	}
	if !repo.enrolment.Active() {
		t.Fatal("MFA is not active after a correct confirming code")
	}
	if len(outbox.events) != 1 || outbox.events[0] != "MFAEnrolled" {
		t.Fatalf("outbox events = %v, want one MFAEnrolled", outbox.events)
	}
}

func TestConfirmEnrolmentRejectsWrongCode(t *testing.T) {
	u, repo, _, _ := newUsecase(t, emptyEnrolment())
	ctx := context.Background()

	if _, err := u.BeginEnrolment(ctx, "user-1", "ZoikoNex", "ops@example.com"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := u.ConfirmEnrolment(ctx, "user-1", "000000"); !errors.Is(err, mfa.ErrInvalidCode) {
		t.Fatalf("error = %v, want ErrInvalidCode", err)
	}
	if repo.enrolment.Active() {
		t.Fatal("a wrong code activated the second factor")
	}
}

// An enrolment left unconfirmed past its window must not be completable: the
// user has long since navigated away and the QR code is gone.
func TestConfirmEnrolmentRejectsStalePending(t *testing.T) {
	u, repo, _, _ := newUsecase(t, emptyEnrolment())
	ctx := context.Background()

	enrolment, err := u.BeginEnrolment(ctx, "user-1", "ZoikoNex", "ops@example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	stale := time.Now().UTC().Add(-mfa.PendingEnrolmentTTL - time.Minute)
	repo.enrolment.PendingStartedAt = &stale

	code, err := mfa.Code(enrolment.Secret, time.Now().UTC())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := u.ConfirmEnrolment(ctx, "user-1", code); !errors.Is(err, mfa.ErrNoPendingEnrolment) {
		t.Fatalf("error = %v, want ErrNoPendingEnrolment", err)
	}
}

// ─── Login challenge ─────────────────────────────────────────────────────────

func enrolActive(t *testing.T) (*usecase, *fakeRepo, string) {
	t.Helper()
	u, repo, _, _ := newUsecase(t, emptyEnrolment())
	ctx := context.Background()

	enrolment, err := u.BeginEnrolment(ctx, "user-1", "ZoikoNex", "ops@example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	code, err := mfa.Code(enrolment.Secret, time.Now().UTC())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := u.ConfirmEnrolment(ctx, "user-1", code); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return u, repo, enrolment.Secret
}

func TestVerifyChallengeAcceptsCorrectCode(t *testing.T) {
	u, _, secret := enrolActive(t)
	ctx := context.Background()

	token, err := u.CreateChallenge(ctx, "user-1", "tenant-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	code, err := mfa.Code(secret, time.Now().UTC())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, err := u.VerifyChallenge(ctx, token, code)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.IdentityID != "user-1" || got.TenantID != "tenant-1" {
		t.Fatalf("verified challenge = %+v, want user-1/tenant-1", got)
	}
	if got.UsedRecovery {
		t.Fatal("a TOTP code must not be reported as a recovery code")
	}
}

// One password verification yields at most one session. A replayed step-up
// token is the difference between a second factor and a bearer token that
// anyone who sees the login response can reuse.
func TestVerifyChallengeIsSingleUse(t *testing.T) {
	u, _, secret := enrolActive(t)
	ctx := context.Background()

	token, err := u.CreateChallenge(ctx, "user-1", "tenant-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	code, err := mfa.Code(secret, time.Now().UTC())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := u.VerifyChallenge(ctx, token, code); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := u.VerifyChallenge(ctx, token, code); !errors.Is(err, mfa.ErrChallengeNotFound) {
		t.Fatalf("second use error = %v, want ErrChallengeNotFound", err)
	}
}

func TestVerifyChallengeRejectsExpired(t *testing.T) {
	u, repo, secret := enrolActive(t)
	ctx := context.Background()

	token, err := u.CreateChallenge(ctx, "user-1", "tenant-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, c := range repo.challenges {
		c.ExpiresAt = time.Now().UTC().Add(-time.Minute)
	}
	code, err := mfa.Code(secret, time.Now().UTC())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := u.VerifyChallenge(ctx, token, code); !errors.Is(err, mfa.ErrChallengeNotFound) {
		t.Fatalf("error = %v, want ErrChallengeNotFound", err)
	}
}

// Six digits is a millionth chance per guess; without a cap, five minutes is
// enough to try a lot of them.
func TestVerifyChallengeCapsAttempts(t *testing.T) {
	u, _, _ := enrolActive(t)
	ctx := context.Background()

	token, err := u.CreateChallenge(ctx, "user-1", "tenant-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var lastErr error
	for i := 0; i < mfa.MaxChallengeAttempts+2; i++ {
		_, lastErr = u.VerifyChallenge(ctx, token, "000000")
	}
	if !errors.Is(lastErr, mfa.ErrTooManyAttempts) {
		t.Fatalf("error after %d wrong codes = %v, want ErrTooManyAttempts", mfa.MaxChallengeAttempts+2, lastErr)
	}
}

// A challenge issued for one user must never mint another user's session. The
// identity comes from the stored challenge, never from the caller.
func TestVerifyChallengeBindsToItsOwnIdentity(t *testing.T) {
	u, _, secret := enrolActive(t)
	ctx := context.Background()

	token, err := u.CreateChallenge(ctx, "user-1", "tenant-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	code, err := mfa.Code(secret, time.Now().UTC())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, err := u.VerifyChallenge(ctx, token, code)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.IdentityID != "user-1" {
		t.Fatalf("identity = %s, want the one recorded on the challenge", got.IdentityID)
	}
}

// ─── Recovery codes ──────────────────────────────────────────────────────────

func TestVerifyChallengeAcceptsRecoveryCodeOnce(t *testing.T) {
	u, repo, _, _ := newUsecase(t, emptyEnrolment())
	ctx := context.Background()

	enrolment, err := u.BeginEnrolment(ctx, "user-1", "ZoikoNex", "ops@example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	code, err := mfa.Code(enrolment.Secret, time.Now().UTC())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	recovery, err := u.ConfirmEnrolment(ctx, "user-1", code)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_ = repo

	token, err := u.CreateChallenge(ctx, "user-1", "tenant-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, err := u.VerifyChallenge(ctx, token, recovery[0])
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !got.UsedRecovery {
		t.Fatal("using a recovery code must be reported, so the user knows one was spent")
	}

	// The same code must not work twice.
	token2, err := u.CreateChallenge(ctx, "user-1", "tenant-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := u.VerifyChallenge(ctx, token2, recovery[0]); !errors.Is(err, mfa.ErrInvalidCode) {
		t.Fatalf("reusing a recovery code: error = %v, want ErrInvalidCode", err)
	}
}

// Users retype recovery codes by hand, lowercase and without the hyphen.
func TestRecoveryCodeAcceptedInAnyTranscription(t *testing.T) {
	u, _, _, _ := newUsecase(t, emptyEnrolment())
	ctx := context.Background()

	enrolment, _ := u.BeginEnrolment(ctx, "user-1", "ZoikoNex", "ops@example.com")
	code, _ := mfa.Code(enrolment.Secret, time.Now().UTC())
	recovery, err := u.ConfirmEnrolment(ctx, "user-1", code)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	messy := " " + mfa.NormaliseRecoveryCode(recovery[1]) + " "
	token, _ := u.CreateChallenge(ctx, "user-1", "tenant-1")
	if _, err := u.VerifyChallenge(ctx, token, messy); err != nil {
		t.Fatalf("a hyphen-free, padded recovery code was rejected: %v", err)
	}
}

// Regenerating must require a current code: otherwise a live session alone
// buys a set of permanent bypass credentials.
func TestRegenerateRecoveryCodesRequiresCurrentCode(t *testing.T) {
	u, _, secret := enrolActive(t)
	ctx := context.Background()

	if _, err := u.RegenerateRecoveryCodes(ctx, "user-1", "000000"); !errors.Is(err, mfa.ErrInvalidCode) {
		t.Fatalf("error = %v, want ErrInvalidCode", err)
	}

	code, _ := mfa.Code(secret, time.Now().UTC())
	codes, err := u.RegenerateRecoveryCodes(ctx, "user-1", code)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(codes) != mfa.RecoveryCodeCount {
		t.Fatalf("got %d codes, want %d", len(codes), mfa.RecoveryCodeCount)
	}
}

// ─── Disable ─────────────────────────────────────────────────────────────────

func TestDisableClearsFactorAndRecoveryCodes(t *testing.T) {
	u, repo, _ := enrolActive(t)
	ctx := context.Background()

	if err := u.Disable(ctx, "user-1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.enrolment.Active() {
		t.Fatal("MFA is still active after Disable")
	}
	if n, _ := repo.CountUnusedRecoveryCodes(ctx, "auth-1"); n != 0 {
		t.Fatalf("%d recovery codes survived Disable — they would still open the account", n)
	}
}

func TestDisableRefusesWhenNotEnrolled(t *testing.T) {
	u, _, _, _ := newUsecase(t, emptyEnrolment())
	if err := u.Disable(context.Background(), "user-1"); !errors.Is(err, mfa.ErrNotEnrolled) {
		t.Fatalf("error = %v, want ErrNotEnrolled", err)
	}
}

// ─── Status and policy ───────────────────────────────────────────────────────

func TestStatusReportsEnrolmentAndPolicy(t *testing.T) {
	u, _, secret := enrolActive(t)
	ctx := context.Background()

	if err := u.SetRequireMFA(ctx, "tenant-1", true, "admin-1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	s, err := u.Status(ctx, "user-1", "tenant-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !s.Enabled {
		t.Fatal("status should report the factor as enabled")
	}
	if !s.RequiredByTenant {
		t.Fatal("status should reflect the tenant policy")
	}
	if s.RecoveryCodesRemaining != mfa.RecoveryCodeCount {
		t.Fatalf("recovery codes remaining = %d, want %d", s.RecoveryCodesRemaining, mfa.RecoveryCodeCount)
	}
	if s.EnrolledAt == nil {
		t.Fatal("status should carry the enrolment timestamp")
	}
	_ = secret
}

func TestIsEnrolledFalseWithoutCredentialRow(t *testing.T) {
	u, _, _, _ := newUsecase(t, nil)
	enrolled, err := u.IsEnrolled(context.Background(), "user-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if enrolled {
		t.Fatal("an account with no credential row must not be treated as enrolled")
	}
}
