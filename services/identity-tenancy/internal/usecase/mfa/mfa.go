// Package mfa holds the application logic for second-factor enrolment and
// verification. The RFC 6238 arithmetic lives in internal/domain/mfa; this
// package is the sequencing around it — which state transitions are legal,
// what is single-use, and what is audited.
package mfa

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/mfa"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

// Status is what a user sees about their own second factor. It deliberately
// carries no secret: once enrolment is confirmed, the secret is never
// readable again through the API, so a stolen session cannot clone the
// authenticator entry.
type Status struct {
	Enabled                bool       `json:"enabled"`
	EnrolledAt             *time.Time `json:"enrolled_at,omitempty"`
	PendingEnrolment       bool       `json:"pending_enrolment"`
	RecoveryCodesRemaining int        `json:"recovery_codes_remaining"`
	RequiredByTenant       bool       `json:"required_by_tenant"`
}

// Enrolment is the payload of a freshly started enrolment: what the QR code
// encodes, plus the same secret in text for a user who cannot scan it.
type Enrolment struct {
	Secret          string `json:"secret"`
	ProvisioningURI string `json:"provisioning_uri"`
	Issuer          string `json:"issuer"`
	Account         string `json:"account"`
}

// VerifiedChallenge is the outcome of a correct step-up: who it was, so the
// caller can mint exactly that user's session and nobody else's.
type VerifiedChallenge struct {
	IdentityID   string
	TenantID     string
	UsedRecovery bool
}

type Usecase interface {
	Status(ctx context.Context, identityID, tenantID string) (*Status, error)
	// BeginEnrolment generates a secret and stores it as pending. It is
	// deliberately repeatable: a user who loses the QR code before confirming
	// starts again and gets a fresh secret, rather than being stuck.
	BeginEnrolment(ctx context.Context, identityID, issuer, account string) (*Enrolment, error)
	// ConfirmEnrolment proves the pending secret with a code from the app and
	// returns one-time recovery codes, shown once and never again.
	ConfirmEnrolment(ctx context.Context, identityID, code string) ([]string, error)
	// Disable turns the second factor off. The caller must have re-proved the
	// password first — this method does not check it.
	Disable(ctx context.Context, identityID string) error
	// RegenerateRecoveryCodes replaces the unused set, proving possession with
	// a current TOTP code first.
	RegenerateRecoveryCodes(ctx context.Context, identityID, code string) ([]string, error)

	// IsEnrolled reports whether login must issue a challenge.
	IsEnrolled(ctx context.Context, identityID string) (bool, error)
	// CreateChallenge issues a single-use step-up token for a login attempt
	// whose password already verified. It returns the plaintext token; only
	// its hash is stored.
	CreateChallenge(ctx context.Context, identityID, tenantID string) (string, error)
	// VerifyChallenge checks a code (TOTP or recovery) against the challenge
	// and consumes it on success.
	VerifyChallenge(ctx context.Context, token, code string) (*VerifiedChallenge, error)

	// CreateSetupChallenge, BeginSetup and ConfirmSetup set up a second factor at
	// sign-in, for someone whose tenant requires one. See setup.go.
	CreateSetupChallenge(ctx context.Context, identityID, tenantID string) (string, error)
	SetupIdentity(ctx context.Context, token string) (string, error)
	BeginSetup(ctx context.Context, token, issuer, account string) (*Enrolment, error)
	ConfirmSetup(ctx context.Context, token, code string) ([]string, error)

	// StepUp checks the code of someone already signed in, for one action.
	StepUp(ctx context.Context, identityID, tenantID, purpose, code string) error

	// CancelChallenges ends sign-ins waiting for a code, after a password change.
	CancelChallenges(ctx context.Context, identityID string) error

	RequireMFA(ctx context.Context, tenantID string) (bool, error)
	SetRequireMFA(ctx context.Context, tenantID string, required bool, actorID string) error
}

type usecase struct {
	repo       mfa.Repository
	policyRepo mfa.TenantPolicyRepository
	outboxRepo audit.OutboxRepository
	txManager  postgres.TxManager
	now        func() time.Time
}

func NewUsecase(
	repo mfa.Repository,
	policyRepo mfa.TenantPolicyRepository,
	outboxRepo audit.OutboxRepository,
	txManager postgres.TxManager,
) Usecase {
	return &usecase{
		repo:       repo,
		policyRepo: policyRepo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
		now:        func() time.Time { return time.Now().UTC() },
	}
}

func (u *usecase) Status(ctx context.Context, identityID, tenantID string) (*Status, error) {
	e, err := u.repo.GetEnrolment(ctx, identityID)
	if err != nil {
		return nil, err
	}
	required, err := u.policyRepo.RequireMFA(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if e == nil {
		return &Status{RequiredByTenant: required}, nil
	}

	s := &Status{
		Enabled:          e.Active(),
		EnrolledAt:       e.EnrolledAt,
		PendingEnrolment: !e.Active() && e.PendingFresh(u.now()),
		RequiredByTenant: required,
	}
	if s.Enabled {
		remaining, err := u.repo.CountUnusedRecoveryCodes(ctx, e.AuthenticatorID)
		if err != nil {
			return nil, err
		}
		s.RecoveryCodesRemaining = remaining
	}
	return s, nil
}

func (u *usecase) BeginEnrolment(ctx context.Context, identityID, issuer, account string) (*Enrolment, error) {
	e, err := u.repo.GetEnrolment(ctx, identityID)
	if err != nil {
		return nil, err
	}
	if e == nil {
		return nil, mfa.ErrNoCredential
	}
	// Re-enrolling an active second factor would replace a working
	// authenticator entry with an unproved one. Turning it off first is an
	// explicit, password-gated act; it must not happen as a side effect.
	if e.Active() {
		return nil, mfa.ErrAlreadyEnrolled
	}

	secret, err := mfa.GenerateSecret()
	if err != nil {
		return nil, err
	}
	if err := u.repo.SetPendingSecret(ctx, identityID, secret, u.now()); err != nil {
		return nil, err
	}

	return &Enrolment{
		Secret:          secret,
		ProvisioningURI: mfa.ProvisioningURI(issuer, account, secret),
		Issuer:          issuer,
		Account:         account,
	}, nil
}

func (u *usecase) ConfirmEnrolment(ctx context.Context, identityID, code string) ([]string, error) {
	var plain []string

	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		e, err := u.repo.GetEnrolment(ctx, identityID)
		if err != nil {
			return err
		}
		if e == nil {
			return mfa.ErrNoCredential
		}
		if e.Active() {
			return mfa.ErrAlreadyEnrolled
		}
		if !e.PendingFresh(u.now()) {
			return mfa.ErrNoPendingEnrolment
		}
		if !mfa.Validate(e.PendingSecret, code, u.now()) {
			return mfa.ErrInvalidCode
		}

		activated, err := u.repo.ActivateEnrolment(ctx, identityID, e.PendingSecret, u.now())
		if err != nil {
			return err
		}
		if !activated {
			// The pending secret changed between reading and writing — a
			// second enrolment started in another tab. Confirming the one the
			// user is not looking at would lock them out.
			return mfa.ErrNoPendingEnrolment
		}

		codes, hashes, err := mfa.GenerateRecoveryCodes()
		if err != nil {
			return err
		}
		if err := u.repo.ReplaceRecoveryCodes(ctx, e.AuthenticatorID, hashes); err != nil {
			return err
		}
		plain = codes

		return u.emit(ctx, e.AuthenticatorID, "MFAEnrolled", map[string]any{
			"identity_id": identityID,
			"method":      "TOTP",
			"timestamp":   u.now(),
		})
	})
	if err != nil {
		return nil, err
	}
	return plain, nil
}

func (u *usecase) Disable(ctx context.Context, identityID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		e, err := u.repo.GetEnrolment(ctx, identityID)
		if err != nil {
			return err
		}
		if e == nil {
			return mfa.ErrNoCredential
		}
		if !e.Active() && !e.PendingFresh(u.now()) {
			return mfa.ErrNotEnrolled
		}
		if err := u.repo.DisableEnrolment(ctx, identityID); err != nil {
			return err
		}
		return u.emit(ctx, e.AuthenticatorID, "MFADisabled", map[string]any{
			"identity_id": identityID,
			"timestamp":   u.now(),
		})
	})
}

func (u *usecase) RegenerateRecoveryCodes(ctx context.Context, identityID, code string) ([]string, error) {
	var plain []string

	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		e, err := u.repo.GetEnrolment(ctx, identityID)
		if err != nil {
			return err
		}
		if e == nil || !e.Active() {
			return mfa.ErrNotEnrolled
		}
		// A current code proves the person asking still holds the
		// authenticator. Without it, anyone with a live session could mint
		// themselves a set of permanent bypass credentials.
		if !mfa.Validate(e.Secret, code, u.now()) {
			return mfa.ErrInvalidCode
		}

		codes, hashes, err := mfa.GenerateRecoveryCodes()
		if err != nil {
			return err
		}
		if err := u.repo.ReplaceRecoveryCodes(ctx, e.AuthenticatorID, hashes); err != nil {
			return err
		}
		plain = codes

		return u.emit(ctx, e.AuthenticatorID, "MFARecoveryCodesRegenerated", map[string]any{
			"identity_id": identityID,
			"timestamp":   u.now(),
		})
	})
	if err != nil {
		return nil, err
	}
	return plain, nil
}

func (u *usecase) IsEnrolled(ctx context.Context, identityID string) (bool, error) {
	e, err := u.repo.GetEnrolment(ctx, identityID)
	if err != nil {
		return false, err
	}
	return e.Active(), nil
}

func (u *usecase) CreateChallenge(ctx context.Context, identityID, tenantID string) (string, error) {
	return u.createChallenge(ctx, identityID, tenantID, mfa.ChallengeTTL)
}

func (u *usecase) createChallenge(ctx context.Context, identityID, tenantID string, ttl time.Duration) (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}

	c := &mfa.Challenge{
		TokenHash:  mfa.HashToken(token),
		IdentityID: identityID,
		TenantID:   tenantID,
		ExpiresAt:  u.now().Add(ttl),
	}
	if err := u.repo.CreateChallenge(ctx, c); err != nil {
		return "", err
	}

	// Opportunistic prune. Challenges are tiny and short-lived, so a sweep on
	// creation keeps the table bounded without a scheduled job.
	if _, err := u.repo.DeleteExpiredChallenges(ctx, u.now().Add(-time.Hour)); err != nil {
		return token, nil //nolint:nilerr // pruning is best-effort; the challenge is valid
	}
	return token, nil
}

// VerifyChallenge accepts either a TOTP code or one unused recovery code.
//
// Order matters: the recovery code is only tried when the TOTP fails, because
// a six-digit TOTP can never collide with the ten-character recovery format,
// and trying recovery first would burn a code on every mistyped TOTP.
func (u *usecase) VerifyChallenge(ctx context.Context, token, code string) (*VerifiedChallenge, error) {
	c, err := u.openChallenge(ctx, token)
	if err != nil {
		return nil, err
	}

	e, err := u.repo.GetEnrolment(ctx, c.IdentityID)
	if err != nil {
		return nil, err
	}
	if e == nil || !e.Active() {
		// The factor was turned off between the password step and this one.
		// Refusing is the safe read: the challenge was issued on the promise
		// of a second factor that no longer exists.
		return nil, mfa.ErrNotEnrolled
	}

	usedRecovery := false
	if !mfa.Validate(e.Secret, code, u.now()) {
		ok, err := u.repo.ConsumeRecoveryCode(ctx, e.AuthenticatorID, mfa.HashToken(mfa.NormaliseRecoveryCode(code)))
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, u.countWrongCode(ctx, c.ID)
		}
		usedRecovery = true
	}

	consumed, err := u.repo.ConsumeChallenge(ctx, c.ID, u.now())
	if err != nil {
		return nil, err
	}
	if !consumed {
		// Another request consumed it first. Only one session may come out of
		// one password verification.
		return nil, mfa.ErrChallengeNotFound
	}

	return &VerifiedChallenge{IdentityID: c.IdentityID, TenantID: c.TenantID, UsedRecovery: usedRecovery}, nil
}

// openChallenge finds a challenge that can still be answered.
func (u *usecase) openChallenge(ctx context.Context, token string) (*mfa.Challenge, error) {
	c, err := u.repo.GetChallenge(ctx, mfa.HashToken(token))
	if err != nil {
		return nil, err
	}
	if c == nil || c.ConsumedAt != nil || u.now().After(c.ExpiresAt) {
		return nil, mfa.ErrChallengeNotFound
	}
	if c.Attempts >= mfa.MaxChallengeAttempts {
		return nil, mfa.ErrTooManyAttempts
	}
	return c, nil
}

// countWrongCode records a wrong code and returns the error to answer with.
func (u *usecase) countWrongCode(ctx context.Context, challengeID string) error {
	attempts, err := u.repo.IncrementChallengeAttempts(ctx, challengeID)
	if err != nil {
		return err
	}
	if attempts >= mfa.MaxChallengeAttempts {
		return mfa.ErrTooManyAttempts
	}
	return mfa.ErrInvalidCode
}

func (u *usecase) CancelChallenges(ctx context.Context, identityID string) error {
	return u.repo.CancelChallenges(ctx, identityID, u.now())
}

func (u *usecase) RequireMFA(ctx context.Context, tenantID string) (bool, error) {
	return u.policyRepo.RequireMFA(ctx, tenantID)
}

func (u *usecase) SetRequireMFA(ctx context.Context, tenantID string, required bool, actorID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.policyRepo.SetRequireMFA(ctx, tenantID, required, actorID); err != nil {
			return err
		}
		return u.emit(ctx, tenantID, "TenantMFAPolicyChanged", map[string]any{
			"tenant_id":   tenantID,
			"require_mfa": required,
			"actor_id":    actorID,
			"timestamp":   u.now(),
		})
	})
}

func (u *usecase) emit(ctx context.Context, aggregateID, eventType string, payload map[string]any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal %s event: %w", eventType, err)
	}
	return u.outboxRepo.Create(ctx, &audit.Outbox{
		AggregateType: "Credential",
		AggregateID:   aggregateID,
		EventType:     eventType,
		PayloadJSON:   string(body),
		Status:        "PENDING",
	})
}

// randomToken returns an unguessable step-up token. It mirrors the session
// token generator in the HTTP layer rather than importing it, since that one
// is unexported there.
func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("failed to generate step-up token: %w", err)
	}
	return "mfa_" + hex.EncodeToString(b), nil
}
