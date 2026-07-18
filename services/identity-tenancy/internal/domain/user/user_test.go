package user

import (
	"strings"
	"testing"
	"time"
)

func TestUser_Register(t *testing.T) {
	tests := []struct {
		name     string
		id       string
		tenantID string
		brandID  string
		email    string
		fullName string
		wantErr  error
	}{
		{"valid registration", "usr_1", "tn_1", "brand_1", "a@b.com", "Jane Doe", nil},
		{"invalid email", "usr_1", "tn_1", "brand_1", "not-an-email", "Jane Doe", ErrInvalidEmail},
		{"name too short", "usr_1", "tn_1", "brand_1", "a@b.com", "J", ErrInvalidNameLength},
		{"name too long", "usr_1", "tn_1", "brand_1", "a@b.com", strings.Repeat("x", 101), ErrInvalidNameLength},
		{"missing tenant id", "usr_1", "", "brand_1", "a@b.com", "Jane Doe", nil}, // Validate returns generic error, checked separately below
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := &User{}
			event, err := u.Register(tt.id, tt.tenantID, tt.brandID, tt.email, tt.fullName)

			if tt.name == "missing tenant id" {
				if err == nil {
					t.Fatalf("expected error for missing tenant id, got nil")
				}
				return
			}

			if tt.wantErr != nil {
				if err != tt.wantErr {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if u.Status != UserStateRegistered {
				t.Errorf("expected status %s, got %s", UserStateRegistered, u.Status)
			}
			if u.Version != 1 {
				t.Errorf("expected version 1, got %d", u.Version)
			}
			if event.EventType != "UserRegistered" {
				t.Errorf("expected event type UserRegistered, got %s", event.EventType)
			}
			if event.Email != tt.email {
				t.Errorf("expected event email %s, got %s", tt.email, event.Email)
			}
		})
	}
}

func TestUser_Activate(t *testing.T) {
	tests := []struct {
		name         string
		initialState string
		credentialID string
		wantErr      error
	}{
		{"from registered succeeds", UserStateRegistered, "cred_1", nil},
		{"from suspended succeeds", UserStateSuspended, "cred_1", nil},
		{"from active fails", UserStateActive, "cred_1", ErrInvalidUserState},
		{"from terminated fails", UserStateTerminated, "cred_1", ErrInvalidUserState},
		{"missing credential id fails", UserStateRegistered, "", ErrMissingCredentialID},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := &User{
				ID:       "usr_1",
				TenantID: "tn_1",
				Email:    "a@b.com",
				FullName: "Jane Doe",
				Status:   tt.initialState,
			}
			event, err := u.Activate(tt.credentialID)

			if tt.wantErr != nil {
				if err != tt.wantErr {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if u.Status != UserStateActive {
				t.Errorf("expected status %s, got %s", UserStateActive, u.Status)
			}
			if u.CredentialID != tt.credentialID {
				t.Errorf("expected credential id %s, got %s", tt.credentialID, u.CredentialID)
			}
			if event.EventType != "UserActivated" {
				t.Errorf("expected event type UserActivated, got %s", event.EventType)
			}
		})
	}
}

func TestUser_Suspend(t *testing.T) {
	tests := []struct {
		name         string
		initialState string
		wantErr      error
	}{
		{"from active succeeds", UserStateActive, nil},
		{"from registered fails", UserStateRegistered, ErrInvalidUserState},
		{"from suspended fails", UserStateSuspended, ErrInvalidUserState},
		{"from terminated fails", UserStateTerminated, ErrInvalidUserState},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := &User{ID: "usr_1", TenantID: "tn_1", Status: tt.initialState}
			event, err := u.Suspend("policy violation")

			if tt.wantErr != nil {
				if err != tt.wantErr {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if u.Status != UserStateSuspended {
				t.Errorf("expected status %s, got %s", UserStateSuspended, u.Status)
			}
			if event.Reason != "policy violation" {
				t.Errorf("expected reason to be preserved, got %s", event.Reason)
			}
		})
	}
}

func TestUser_Unlock(t *testing.T) {
	tests := []struct {
		name         string
		initialState string
		wantErr      error
	}{
		{"from suspended succeeds", UserStateSuspended, nil},
		{"from active fails", UserStateActive, ErrInvalidUserState},
		{"from registered fails", UserStateRegistered, ErrInvalidUserState},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := &User{ID: "usr_1", TenantID: "tn_1", Status: tt.initialState}
			_, err := u.Unlock()

			if tt.wantErr != nil {
				if err != tt.wantErr {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if u.Status != UserStateActive {
				t.Errorf("expected status %s, got %s", UserStateActive, u.Status)
			}
		})
	}
}

func TestUser_Terminate(t *testing.T) {
	t.Run("terminates and anonymizes PII", func(t *testing.T) {
		u := &User{
			ID:           "usr_1",
			TenantID:     "tn_1",
			Email:        "real@person.com",
			FullName:     "Real Person",
			CredentialID: "cred_1",
			Status:       UserStateActive,
		}
		event, err := u.Terminate()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if u.Status != UserStateTerminated {
			t.Errorf("expected status %s, got %s", UserStateTerminated, u.Status)
		}
		if u.Email == "real@person.com" {
			t.Errorf("expected email to be anonymized, got %s", u.Email)
		}
		if u.FullName == "Real Person" {
			t.Errorf("expected full name to be anonymized, got %s", u.FullName)
		}
		if u.CredentialID != "" {
			t.Errorf("expected credential id to be cleared, got %s", u.CredentialID)
		}
		if event.EventType != "UserTerminated" {
			t.Errorf("expected event type UserTerminated, got %s", event.EventType)
		}
	})

	t.Run("double terminate fails", func(t *testing.T) {
		u := &User{ID: "usr_1", TenantID: "tn_1", Status: UserStateTerminated}
		_, err := u.Terminate()
		if err != ErrInvalidUserState {
			t.Fatalf("expected ErrInvalidUserState, got %v", err)
		}
	})
}

func TestServiceAccount_Lifecycle(t *testing.T) {
	t.Run("create with valid technical name", func(t *testing.T) {
		sa := &ServiceAccount{}
		event, err := sa.Create("sa_1", "tn_1", "brand_1", "billing-worker", "desc")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if sa.Status != SAStateActive {
			t.Errorf("expected status %s, got %s", SAStateActive, sa.Status)
		}
		if event.EventType != "ServiceAccountCreated" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("create with invalid technical name fails", func(t *testing.T) {
		sa := &ServiceAccount{}
		_, err := sa.Create("sa_1", "tn_1", "brand_1", "Invalid Name!", "desc")
		if err != ErrInvalidSAName {
			t.Fatalf("expected ErrInvalidSAName, got %v", err)
		}
	})

	t.Run("suspend and reactivate round trip", func(t *testing.T) {
		sa := &ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: SAStateActive}
		if _, err := sa.Suspend(); err != nil {
			t.Fatalf("unexpected error suspending: %v", err)
		}
		if sa.Status != SAStateSuspended {
			t.Errorf("expected suspended, got %s", sa.Status)
		}
		if _, err := sa.Reactivate(); err != nil {
			t.Fatalf("unexpected error reactivating: %v", err)
		}
		if sa.Status != SAStateActive {
			t.Errorf("expected active, got %s", sa.Status)
		}
	})

	t.Run("suspend when not active fails", func(t *testing.T) {
		sa := &ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: SAStateTerminated}
		if _, err := sa.Suspend(); err != ErrInvalidSAState {
			t.Fatalf("expected ErrInvalidSAState, got %v", err)
		}
	})

	t.Run("double terminate fails", func(t *testing.T) {
		sa := &ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: SAStateTerminated}
		if _, err := sa.Terminate(); err != ErrInvalidSAState {
			t.Fatalf("expected ErrInvalidSAState, got %v", err)
		}
	})
}

func TestAPIKey_Issue(t *testing.T) {
	tests := []struct {
		name      string
		saID      string
		prefix    string
		hash      string
		expiresAt time.Time
		wantErr   bool
	}{
		{"valid key", "sa_1", "abcd1234", "hash", time.Now().AddDate(0, 6, 0), false},
		{"missing service account id", "", "abcd1234", "hash", time.Now().AddDate(0, 6, 0), true},
		{"wrong prefix length", "sa_1", "short", "hash", time.Now().AddDate(0, 6, 0), true},
		{"missing hash", "sa_1", "abcd1234", "", time.Now().AddDate(0, 6, 0), true},
		{"expiry exceeds max duration", "sa_1", "abcd1234", "hash", time.Now().AddDate(2, 0, 0), true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key := &APIKey{}
			err := key.Issue(tt.saID, tt.prefix, tt.hash, tt.expiresAt)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if key.Status != APIKeyStateActive {
				t.Errorf("expected status %s, got %s", APIKeyStateActive, key.Status)
			}
		})
	}
}

func TestAPIKey_RevokeAndExpiry(t *testing.T) {
	t.Run("revoke active key succeeds", func(t *testing.T) {
		key := &APIKey{Status: APIKeyStateActive}
		if err := key.Revoke(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if key.Status != APIKeyStateRevoked {
			t.Errorf("expected revoked, got %s", key.Status)
		}
	})

	t.Run("revoke already revoked key fails", func(t *testing.T) {
		key := &APIKey{Status: APIKeyStateRevoked}
		if err := key.Revoke(); err != ErrAPIKeyRevoked {
			t.Fatalf("expected ErrAPIKeyRevoked, got %v", err)
		}
	})

	t.Run("CheckExpired transitions active key past expiry", func(t *testing.T) {
		key := &APIKey{Status: APIKeyStateActive, ExpiresAt: time.Now().Add(-time.Hour)}
		if !key.CheckExpired() {
			t.Errorf("expected key to be reported expired")
		}
		if key.Status != APIKeyStateExpired {
			t.Errorf("expected status to transition to expired, got %s", key.Status)
		}
	})

	t.Run("CheckExpired leaves unexpired active key alone", func(t *testing.T) {
		key := &APIKey{Status: APIKeyStateActive, ExpiresAt: time.Now().Add(time.Hour)}
		if key.CheckExpired() {
			t.Errorf("expected key not to be reported expired")
		}
		if key.Status != APIKeyStateActive {
			t.Errorf("expected status to remain active, got %s", key.Status)
		}
	})
}

func TestAuthenticator_RecordFailureAndLockout(t *testing.T) {
	t.Run("locks out after 5 consecutive failures", func(t *testing.T) {
		auth := &Authenticator{ID: "cred_1", IdentityID: "usr_1"}
		var lastEvent *IdentityEvent
		for i := 0; i < 5; i++ {
			event, err := auth.RecordFailure()
			if err != nil {
				t.Fatalf("unexpected error on failure %d: %v", i+1, err)
			}
			lastEvent = event
		}
		if auth.FailureCount != 5 {
			t.Errorf("expected failure count 5, got %d", auth.FailureCount)
		}
		if auth.LockedUntil == nil {
			t.Fatalf("expected account to be locked")
		}
		if lastEvent == nil || lastEvent.EventType != "CredentialLocked" {
			t.Errorf("expected CredentialLocked event on 5th failure")
		}
	})

	t.Run("further attempts while locked are rejected", func(t *testing.T) {
		lockedUntil := time.Now().UTC().Add(30 * time.Minute)
		auth := &Authenticator{ID: "cred_1", IdentityID: "usr_1", FailureCount: 5, LockedUntil: &lockedUntil}
		_, err := auth.RecordFailure()
		if err != ErrAccountLocked {
			t.Fatalf("expected ErrAccountLocked, got %v", err)
		}
	})

	t.Run("failures below threshold do not lock", func(t *testing.T) {
		auth := &Authenticator{ID: "cred_1", IdentityID: "usr_1"}
		event, err := auth.RecordFailure()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if event != nil {
			t.Errorf("expected no event before lockout threshold, got %v", event)
		}
		if auth.LockedUntil != nil {
			t.Errorf("expected no lockout yet")
		}
	})

	t.Run("ResetFailure clears count and lock", func(t *testing.T) {
		lockedUntil := time.Now().UTC().Add(30 * time.Minute)
		auth := &Authenticator{FailureCount: 5, LockedUntil: &lockedUntil}
		auth.ResetFailure()
		if auth.FailureCount != 0 || auth.LockedUntil != nil {
			t.Errorf("expected failure count and lock cleared")
		}
	})
}

func TestAuthenticator_UpdatePassword(t *testing.T) {
	t.Run("rejects password reused from history", func(t *testing.T) {
		auth := &Authenticator{
			PasswordHistory: []PasswordHistory{
				{PasswordHash: "old_hash_1"},
				{PasswordHash: "old_hash_2"},
			},
		}
		err := auth.UpdatePassword("old_hash_2")
		if err != ErrPasswordHistoryMatch {
			t.Fatalf("expected ErrPasswordHistoryMatch, got %v", err)
		}
	})

	t.Run("accepts new password and resets failures", func(t *testing.T) {
		auth := &Authenticator{FailureCount: 3, PasswordHash: "old_hash"}
		err := auth.UpdatePassword("new_hash")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if auth.PasswordHash != "new_hash" {
			t.Errorf("expected password hash updated")
		}
		if auth.FailureCount != 0 {
			t.Errorf("expected failure count reset, got %d", auth.FailureCount)
		}
	})
}
