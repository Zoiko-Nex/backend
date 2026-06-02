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
}

type SessionRepository interface {
	Create(ctx context.Context, session *Session) error
	GetByID(ctx context.Context, id string) (*Session, error)
	GetByRefreshToken(ctx context.Context, hash string) (*Session, error)
	Delete(ctx context.Context, id string) error
	DeleteByUserID(ctx context.Context, userID string) error
}
