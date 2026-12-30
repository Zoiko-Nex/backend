package session

import (
	"context"
	"time"
)

type Session struct {
	ID                string    `json:"id"`
	UserID            string    `json:"user_id"`
	RefreshTokenHash  string    `json:"refresh_token_hash"`
	DeviceFingerprint string    `json:"device_fingerprint"`
	ExpiresAt         time.Time `json:"expires_at"`
	// SignedInAt is when the person proved who they are; a refresh keeps it.
	SignedInAt time.Time `json:"signed_in_at"`
}

type SessionRepository interface {
	Create(ctx context.Context, session *Session) error
	GetByID(ctx context.Context, id string) (*Session, error)
	GetByRefreshToken(ctx context.Context, hash string) (*Session, error)
	Delete(ctx context.Context, id string) error
	DeleteByUserID(ctx context.Context, userID string) error
	// ListByUserID returns every non-expired session currently active for
	// this user, so GET /v1/sessions can show a caller their real sessions
	// (needed to notice and revoke one they don't recognize — e.g. after a
	// suspected stolen refresh token) instead of a fabricated placeholder row.
	ListByUserID(ctx context.Context, userID string) ([]*Session, error)
	// ConsumeByRefreshToken atomically looks up AND invalidates the session
	// bound to this refresh token hash in one step, so two concurrent
	// requests presenting the same (e.g. stolen) refresh token cannot both
	// succeed — only the first to reach this call gets the session back; any
	// other caller gets (nil, nil) as if the token were unknown. Returns the
	// session that was consumed (nil if the token was invalid/already used),
	// leaving the caller to create its replacement.
	ConsumeByRefreshToken(ctx context.Context, hash string) (*Session, error)
}
