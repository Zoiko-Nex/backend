package session

import (
	"testing"
	"time"
)

func TestSession_Start(t *testing.T) {
	tests := []struct {
		name        string
		id          string
		userID      string
		tokenHash   string
		fingerprint string
		expiresAt   time.Time
		wantErr     bool
	}{
		{"valid session", "sess_1", "usr_1", "hash", "fp_1", time.Now().Add(time.Hour), false},
		{"missing session id", "", "usr_1", "hash", "fp_1", time.Now().Add(time.Hour), true},
		{"missing user id", "sess_1", "", "hash", "fp_1", time.Now().Add(time.Hour), true},
		{"missing token hash", "sess_1", "usr_1", "", "fp_1", time.Now().Add(time.Hour), true},
		{"exceeds max ttl", "sess_1", "usr_1", "hash", "fp_1", time.Now().Add(25 * time.Hour), true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &Session{}
			event, err := s.Start(tt.id, tt.userID, tt.tokenHash, tt.fingerprint, tt.expiresAt)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if s.ID != tt.id {
				t.Errorf("expected session id %s, got %s", tt.id, s.ID)
			}
			if s.RefreshTokenHash != tt.tokenHash {
				t.Errorf("expected token hash %s, got %s", tt.tokenHash, s.RefreshTokenHash)
			}
			if event.EventType != "SessionStarted" {
				t.Errorf("expected event type SessionStarted, got %s", event.EventType)
			}
		})
	}
}

func TestSession_CheckExpired(t *testing.T) {
	t.Run("expired session reports true", func(t *testing.T) {
		s := &Session{ExpiresAt: time.Now().Add(-time.Hour)}
		if !s.CheckExpired() {
			t.Errorf("expected session to be reported expired")
		}
	})

	t.Run("unexpired session reports false", func(t *testing.T) {
		s := &Session{ExpiresAt: time.Now().Add(time.Hour)}
		if s.CheckExpired() {
			t.Errorf("expected session not to be reported expired")
		}
	})
}
