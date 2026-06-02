package session

import (
	"errors"
	"time"
)

// Session Domain Errors
var (
	ErrSessionExpired   = errors.New("session has expired")
	ErrSessionRevoked   = errors.New("session has been revoked")
	ErrSessionCappedTTL = errors.New("session lifetime is strictly capped at a maximum of 24 hours")
)

// Session Domain Events
type SessionEvent struct {
	SessionID         string    `json:"session_id"`
	UserID            string    `json:"user_id"`
	DeviceFingerprint string    `json:"device_fingerprint"`
	EventType         string    `json:"event_type"`
	Reason            string    `json:"reason,omitempty"`
	Timestamp         time.Time `json:"timestamp"`
}

// Start constructs and validates a new Session
func (s *Session) Start(id, userID, tokenHash, fingerprint string, expiresAt time.Time) (*SessionEvent, error) {
	if id == "" {
		return nil, errors.New("session ID is required")
	}
	if userID == "" {
		return nil, errors.New("user ID is required")
	}
	if tokenHash == "" {
		return nil, errors.New("refresh token hash is required")
	}

	maxDuration := 24 * time.Hour
	if time.Until(expiresAt) > maxDuration {
		return nil, ErrSessionCappedTTL
	}

	s.ID = id
	s.UserID = userID
	s.RefreshTokenHash = tokenHash
	s.DeviceFingerprint = fingerprint
	s.ExpiresAt = expiresAt

	return &SessionEvent{
		SessionID:         s.ID,
		UserID:            s.UserID,
		DeviceFingerprint: s.DeviceFingerprint,
		EventType:         "SessionStarted",
		Timestamp:         time.Now().UTC(),
	}, nil
}

// CheckExpired checks if the session is expired
func (s *Session) CheckExpired() bool {
	return time.Now().UTC().After(s.ExpiresAt)
}
