// Package passwordreset is the emailed link with which a staff member chooses
// their own password. No password is ever put in an email.
package passwordreset

import (
	"context"
	"errors"
	"time"
)

const (
	// KindReset is a forgotten password; KindSetup is a new account's first one.
	KindReset = "RESET"
	KindSetup = "SETUP"

	StatusPending   = "Pending"
	StatusUsed      = "Used"
	StatusCancelled = "Cancelled"
	StatusFailed    = "Failed" // the email was not delivered

	// TTL is how long a reset link works. MaxLinks are sent to one person in
	// that same time, so whoever is refused another still holds one that works.
	TTL      = 30 * time.Minute
	MaxLinks = 3
)

var (
	ErrLinkInvalid = errors.New("this link has expired or was already used")
	ErrTooMany     = errors.New("too many links were sent to this person; the last one still works")
	ErrNoAccount   = errors.New("no active account to send a link to")
	ErrNotReady    = errors.New("email is not set up on this server")
	ErrNotSent     = errors.New("the email could not be delivered")
	ErrCodeNeeded  = errors.New("a code from the authenticator app is needed")
)

// Reset is one link.
type Reset struct {
	ID, TenantID, BrandID, UserID string
	Kind, TokenHash, Status       string
	ExpiresAt                     time.Time
	CreatedBy                     string
	CreatedAt                     time.Time
}

// Usable reports whether the link can still set a password.
func (r *Reset) Usable(now time.Time) bool {
	return r != nil && r.Status == StatusPending && now.Before(r.ExpiresAt)
}

type Repository interface {
	// CountSince locks the person until the transaction ends, then counts the
	// links delivered to them since a moment.
	CountSince(ctx context.Context, userID string, since time.Time) (int, error)
	Create(ctx context.Context, r *Reset) error
	MarkFailed(ctx context.Context, id string) error
	// GetByTokenHash returns nil when there is none.
	GetByTokenHash(ctx context.Context, hash string) (*Reset, error)
	// Use takes the link, once, and cancels the person's others. False: it was
	// taken or ran out first.
	Use(ctx context.Context, r *Reset, at time.Time) (bool, error)
}
