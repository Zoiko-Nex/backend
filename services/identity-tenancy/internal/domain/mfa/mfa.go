package mfa

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Domain errors.
var (
	ErrNoCredential       = errors.New("this account has no password credential to attach a second factor to")
	ErrNoPendingEnrolment = errors.New("no enrolment is in progress — start one before confirming a code")
	ErrAlreadyEnrolled    = errors.New("multi-factor authentication is already active for this account")
	ErrNotEnrolled        = errors.New("multi-factor authentication is not active for this account")
	ErrInvalidCode        = errors.New("that code is not valid")
	ErrChallengeNotFound  = errors.New("this sign-in attempt has expired — start again")
	ErrTooManyAttempts    = errors.New("too many incorrect codes for this sign-in attempt — start again")
)

const (
	// ChallengeTTL is how long a step-up challenge stays usable. Long enough
	// to find a phone and open an app, short enough that a token captured
	// from a log is useless by the time anyone reads it.
	ChallengeTTL = 5 * time.Minute
	// SetupTTL is how long a person has to set up an authenticator at sign-in.
	// Longer than ChallengeTTL: they may first have to install the app.
	SetupTTL = 15 * time.Minute
	// MaxChallengeAttempts caps guesses against one challenge. Six digits is
	// a millionth chance per try; the cap is what keeps that from being
	// ground down inside the five-minute window.
	MaxChallengeAttempts = 5
	// RecoveryCodeCount is how many single-use codes are issued at activation.
	RecoveryCodeCount = 10
	// PendingEnrolmentTTL bounds how long an unconfirmed secret stays
	// offerable, so an abandoned enrolment does not linger indefinitely.
	PendingEnrolmentTTL = 30 * time.Minute
)

// Enrolment is one identity's second-factor state.
//
// Secret and PendingSecret are deliberately separate: PendingSecret has been
// shown as a QR code but never proved, Secret has. Collapsing them is what
// locks a user out when they scan a code and then close the tab.
type Enrolment struct {
	AuthenticatorID  string     `json:"authenticator_id"`
	IdentityID       string     `json:"identity_id"`
	Secret           string     `json:"-"`
	PendingSecret    string     `json:"-"`
	PendingStartedAt *time.Time `json:"pending_started_at,omitempty"`
	EnrolledAt       *time.Time `json:"enrolled_at,omitempty"`
}

// Active reports whether this identity must present a second factor to sign
// in. Both halves are required: either alone is a half-written enrolment.
func (e *Enrolment) Active() bool {
	return e != nil && e.Secret != "" && e.EnrolledAt != nil
}

// PendingFresh reports whether an unconfirmed enrolment is still within its
// window.
func (e *Enrolment) PendingFresh(now time.Time) bool {
	if e == nil || e.PendingSecret == "" || e.PendingStartedAt == nil {
		return false
	}
	return now.Sub(*e.PendingStartedAt) < PendingEnrolmentTTL
}

// Challenge binds a verified password to the second factor still owed for it.
type Challenge struct {
	ID         string     `json:"id"`
	TokenHash  string     `json:"-"`
	IdentityID string     `json:"identity_id"`
	TenantID   string     `json:"tenant_id"`
	Attempts   int        `json:"attempts"`
	ExpiresAt  time.Time  `json:"expires_at"`
	ConsumedAt *time.Time `json:"consumed_at,omitempty"`
}

// Repository is the persistence port for enrolments, recovery codes and
// step-up challenges.
type Repository interface {
	// GetEnrolment returns (nil, nil) when the identity has no credential row.
	GetEnrolment(ctx context.Context, identityID string) (*Enrolment, error)
	SetPendingSecret(ctx context.Context, identityID, secret string, startedAt time.Time) error
	// ActivateEnrolment promotes the pending secret to the live one. It must
	// no-op (reporting false) if the pending secret changed underneath.
	ActivateEnrolment(ctx context.Context, identityID, pendingSecret string, at time.Time) (bool, error)
	DisableEnrolment(ctx context.Context, identityID string) error

	ReplaceRecoveryCodes(ctx context.Context, authenticatorID string, codeHashes []string) error
	// ConsumeRecoveryCode marks one unused code used, returning false when the
	// hash matches nothing unused. It must be atomic: two concurrent requests
	// presenting the same code may not both succeed.
	ConsumeRecoveryCode(ctx context.Context, authenticatorID, codeHash string) (bool, error)
	CountUnusedRecoveryCodes(ctx context.Context, authenticatorID string) (int, error)

	CreateChallenge(ctx context.Context, c *Challenge) error
	GetChallenge(ctx context.Context, tokenHash string) (*Challenge, error)
	IncrementChallengeAttempts(ctx context.Context, id string) (int, error)
	// ConsumeChallenge marks the challenge used, returning false if it was
	// already consumed — the single-use guarantee, enforced in one statement
	// so two concurrent requests cannot both mint a session.
	ConsumeChallenge(ctx context.Context, id string, at time.Time) (bool, error)
	// LockFailures counts a person's wrong codes since a moment, and makes their
	// other tries wait until the transaction ends.
	LockFailures(ctx context.Context, identityID string, since time.Time) (int, error)
	// CancelChallenges ends the person's open challenges. They stay counted.
	CancelChallenges(ctx context.Context, identityID string, at time.Time) error
	DeleteExpiredChallenges(ctx context.Context, before time.Time) (int64, error)
}

// TenantPolicyRepository stores the tenant-wide "everyone needs a second
// factor" setting.
type TenantPolicyRepository interface {
	RequireMFA(ctx context.Context, tenantID string) (bool, error)
	SetRequireMFA(ctx context.Context, tenantID string, required bool, updatedBy string) error
}

// HashToken returns the hex SHA-256 of a bearer token or recovery code. Only
// hashes are ever stored: the table must not be enough to complete someone
// else's sign-in.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// recoveryAlphabet excludes the characters people reliably mistranscribe from
// a printed page: 0/O, 1/I/L, and the digit 5 against S. A recovery code is
// typed by hand, once, under stress.
const recoveryAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

// GenerateRecoveryCodes returns RecoveryCodeCount plaintext codes and their
// hashes, in matching order. Plaintext is shown to the user exactly once and
// never persisted.
func GenerateRecoveryCodes() (plain []string, hashes []string, err error) {
	plain = make([]string, 0, RecoveryCodeCount)
	hashes = make([]string, 0, RecoveryCodeCount)

	for i := 0; i < RecoveryCodeCount; i++ {
		code, err := randomRecoveryCode()
		if err != nil {
			return nil, nil, err
		}
		plain = append(plain, code)
		hashes = append(hashes, HashToken(NormaliseRecoveryCode(code)))
	}
	return plain, hashes, nil
}

// randomRecoveryCode builds a 10-character code grouped as XXXXX-XXXXX.
func randomRecoveryCode() (string, error) {
	const length = 10
	buf := make([]byte, length)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("failed to generate recovery code: %w", err)
	}

	out := make([]byte, 0, length+1)
	for i, b := range buf {
		if i == length/2 {
			out = append(out, '-')
		}
		// Modulo bias across a 31-character alphabet from a 256-value byte is
		// under half a percent per character — immaterial next to the 49 bits
		// of entropy the ten characters carry.
		out = append(out, recoveryAlphabet[int(b)%len(recoveryAlphabet)])
	}
	return string(out), nil
}

// NormaliseRecoveryCode makes a hand-typed code comparable: users retype them
// lowercase, without the hyphen, or with stray spaces.
func NormaliseRecoveryCode(code string) string {
	s := strings.ToUpper(strings.TrimSpace(code))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}
