package identity

import (
	"context"
	"errors"
	"testing"
	"time"

	"zoikonex/identity-tenancy/internal/domain/user"
)

func TestCredentialUsecase_BindCredential(t *testing.T) {
	t.Run("binds credential and writes outbox event", func(t *testing.T) {
		repo := newFakeCredentialRepo()
		outbox := &fakeOutboxRepo{}
		uc := NewCredentialUsecase(repo, outbox, &fakeTxManager{})

		err := uc.BindCredential(context.Background(), "cred_1", "usr_1", "hash", "mfa_secret")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		stored, _ := repo.GetByIdentityID(context.Background(), "usr_1")
		if stored == nil {
			t.Fatalf("expected authenticator to be persisted")
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "CredentialInitialized" {
			t.Errorf("expected CredentialInitialized outbox event")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		repo := newFakeCredentialRepo()
		repo.createErr = errors.New("db unavailable")
		outbox := &fakeOutboxRepo{}
		uc := NewCredentialUsecase(repo, outbox, &fakeTxManager{})

		err := uc.BindCredential(context.Background(), "cred_1", "usr_1", "hash", "mfa_secret")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestCredentialUsecase_VerifyPassword(t *testing.T) {
	alwaysMatch := func(storedHash, rawPassword string) bool { return storedHash == rawPassword }

	t.Run("correct password verifies and resets failures", func(t *testing.T) {
		repo := newFakeCredentialRepo()
		repo.auths["usr_1"] = &user.Authenticator{ID: "cred_1", IdentityID: "usr_1", PasswordHash: "hash", FailureCount: 2}
		outbox := &fakeOutboxRepo{}
		uc := NewCredentialUsecase(repo, outbox, &fakeTxManager{})

		ok, err := uc.VerifyPassword(context.Background(), "usr_1", "hash", alwaysMatch)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !ok {
			t.Errorf("expected password to verify")
		}
		stored, _ := repo.GetByIdentityID(context.Background(), "usr_1")
		if stored.FailureCount != 0 {
			t.Errorf("expected failure count reset, got %d", stored.FailureCount)
		}
	})

	t.Run("incorrect password records failure without unlocking", func(t *testing.T) {
		repo := newFakeCredentialRepo()
		repo.auths["usr_1"] = &user.Authenticator{ID: "cred_1", IdentityID: "usr_1", PasswordHash: "hash"}
		outbox := &fakeOutboxRepo{}
		uc := NewCredentialUsecase(repo, outbox, &fakeTxManager{})

		ok, err := uc.VerifyPassword(context.Background(), "usr_1", "wrong", alwaysMatch)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ok {
			t.Errorf("expected verification to fail")
		}
		stored, _ := repo.GetByIdentityID(context.Background(), "usr_1")
		if stored.FailureCount != 1 {
			t.Errorf("expected failure count 1, got %d", stored.FailureCount)
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox event below lockout threshold")
		}
	})

	t.Run("fifth incorrect password locks the account and emits event", func(t *testing.T) {
		repo := newFakeCredentialRepo()
		repo.auths["usr_1"] = &user.Authenticator{ID: "cred_1", IdentityID: "usr_1", PasswordHash: "hash", FailureCount: 4}
		outbox := &fakeOutboxRepo{}
		uc := NewCredentialUsecase(repo, outbox, &fakeTxManager{})

		ok, err := uc.VerifyPassword(context.Background(), "usr_1", "wrong", alwaysMatch)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ok {
			t.Errorf("expected verification to fail")
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "CredentialLocked" {
			t.Errorf("expected CredentialLocked outbox event")
		}
	})

	t.Run("locked account rejects attempt without checking password", func(t *testing.T) {
		repo := newFakeCredentialRepo()
		lockedUntil := time.Now().UTC().Add(30 * time.Minute)
		repo.auths["usr_1"] = &user.Authenticator{ID: "cred_1", IdentityID: "usr_1", PasswordHash: "hash", FailureCount: 5, LockedUntil: &lockedUntil}
		outbox := &fakeOutboxRepo{}
		uc := NewCredentialUsecase(repo, outbox, &fakeTxManager{})

		_, err := uc.VerifyPassword(context.Background(), "usr_1", "hash", alwaysMatch)
		if err != user.ErrAccountLocked {
			t.Fatalf("expected ErrAccountLocked, got %v", err)
		}
	})

	t.Run("errors when authenticator does not exist", func(t *testing.T) {
		repo := newFakeCredentialRepo()
		uc := NewCredentialUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.VerifyPassword(context.Background(), "does_not_exist", "hash", alwaysMatch)
		if err == nil {
			t.Fatalf("expected error for missing authenticator")
		}
	})
}

func TestCredentialUsecase_UpdatePassword(t *testing.T) {
	t.Run("updates password and records history", func(t *testing.T) {
		repo := newFakeCredentialRepo()
		repo.auths["usr_1"] = &user.Authenticator{ID: "cred_1", IdentityID: "usr_1", PasswordHash: "old_hash", FailureCount: 3}
		outbox := &fakeOutboxRepo{}
		uc := NewCredentialUsecase(repo, outbox, &fakeTxManager{})

		err := uc.UpdatePassword(context.Background(), "usr_1", "new_hash")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		stored, _ := repo.GetByIdentityID(context.Background(), "usr_1")
		if stored.PasswordHash != "new_hash" {
			t.Errorf("expected password hash updated")
		}
		if stored.FailureCount != 0 {
			t.Errorf("expected failure count reset")
		}
		if len(repo.passwordHistory) != 1 {
			t.Fatalf("expected 1 password history entry, got %d", len(repo.passwordHistory))
		}
		if repo.passwordHistory[0].PasswordHash != "old_hash" {
			t.Errorf("history must keep the password that was replaced, got %q", repo.passwordHistory[0].PasswordHash)
		}
		if ok, _ := uc.SessionValid(context.Background(), "usr_1", time.Now().Add(-time.Minute)); ok {
			t.Errorf("a session from before the change must end")
		}
		if ok, _ := uc.SessionValid(context.Background(), "usr_1", time.Now().Add(time.Minute)); !ok {
			t.Errorf("a session from after the change must go on")
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "CredentialPasswordUpdated" {
			t.Errorf("expected CredentialPasswordUpdated outbox event")
		}
	})

	t.Run("rejects password matching history and does not persist", func(t *testing.T) {
		repo := newFakeCredentialRepo()
		repo.auths["usr_1"] = &user.Authenticator{
			ID: "cred_1", IdentityID: "usr_1", PasswordHash: "old_hash",
			PasswordHistory: []user.PasswordHistory{{PasswordHash: "reused_hash"}},
		}
		outbox := &fakeOutboxRepo{}
		uc := NewCredentialUsecase(repo, outbox, &fakeTxManager{})

		err := uc.UpdatePassword(context.Background(), "usr_1", "reused_hash")
		if err != user.ErrPasswordHistoryMatch {
			t.Fatalf("expected ErrPasswordHistoryMatch, got %v", err)
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox event on rejected update")
		}
	})

	t.Run("errors when authenticator does not exist", func(t *testing.T) {
		repo := newFakeCredentialRepo()
		uc := NewCredentialUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.UpdatePassword(context.Background(), "does_not_exist", "new_hash")
		if err == nil {
			t.Fatalf("expected error for missing authenticator")
		}
	})
}

func TestCredentialUsecase_AddWebAuthn(t *testing.T) {
	t.Run("adds a webauthn credential and writes outbox event", func(t *testing.T) {
		repo := newFakeCredentialRepo()
		repo.auths["usr_1"] = &user.Authenticator{ID: "cred_1", IdentityID: "usr_1"}
		outbox := &fakeOutboxRepo{}
		uc := NewCredentialUsecase(repo, outbox, &fakeTxManager{})

		err := uc.AddWebAuthn(context.Background(), "wa_1", "usr_1", "key_1", "pub_key")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(repo.webAuthn) != 1 {
			t.Fatalf("expected 1 webauthn credential, got %d", len(repo.webAuthn))
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "WebAuthnCredentialAdded" {
			t.Errorf("expected WebAuthnCredentialAdded outbox event")
		}
	})

	t.Run("errors when authenticator does not exist", func(t *testing.T) {
		repo := newFakeCredentialRepo()
		uc := NewCredentialUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.AddWebAuthn(context.Background(), "wa_1", "does_not_exist", "key_1", "pub_key")
		if err == nil {
			t.Fatalf("expected error for missing authenticator")
		}
	})
}
