package message

import (
	"context"
	"time"
)

type Filter struct {
	BrandID, AccountID, Kind, Status string
	Limit, Offset                    int
}

type Repository interface {
	// Settings answers nil when the brand has none. lock holds the row.
	Settings(ctx context.Context, tenantID, brandID string, lock bool) (*Settings, error)
	SaveSettings(ctx context.Context, s *Settings) error
	SaveCode(ctx context.Context, s *Settings, hash string, at time.Time) error
	// UseCodeAttempt counts one try and returns the hash, or "" when there is no
	// code left to try.
	UseCodeAttempt(ctx context.Context, tenantID, brandID string, now time.Time) (string, error)
	MarkVerified(ctx context.Context, s *Settings, hash, actor, evidenceID string, at time.Time) error

	// AddTemplate gives the wording its version number.
	AddTemplate(ctx context.Context, t *Template) error
	Template(ctx context.Context, tenantID, id string, lock bool) (*Template, error)
	Templates(ctx context.Context, tenantID string, f Filter) ([]Template, error)
	// InForce answers nil when no wording is approved.
	InForce(ctx context.Context, tenantID, brandID, kind, locale string) (*Template, error)
	SaveTemplate(ctx context.Context, t *Template) error

	Target(ctx context.Context, tenantID, brandID, accountID string) (*Target, error)

	// Add answers false when the reference is already used.
	Add(ctx context.Context, m *Message) (bool, error)
	ByReference(ctx context.Context, tenantID, reference string) (*Message, error)
	Message(ctx context.Context, tenantID, id string, lock bool) (*Message, error)
	Messages(ctx context.Context, tenantID string, f Filter) ([]Message, error)
	Save(ctx context.Context, m *Message) error
	// Claim takes one message that is due, or nil.
	Claim(ctx context.Context, now time.Time) (*Message, error)
	// Interrupted takes one message left SENDING since before, or nil.
	Interrupted(ctx context.Context, before time.Time) (*Message, error)
	AddAttempt(ctx context.Context, m *Message, a Attempt) error
	Attempts(ctx context.Context, tenantID, messageID string) ([]Attempt, error)
}
