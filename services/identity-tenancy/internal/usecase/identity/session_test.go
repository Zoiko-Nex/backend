package identity

import (
	"context"
	"errors"
	"testing"
	"time"

	"zoikonex/identity-tenancy/internal/domain/session"
)

func TestSessionUsecase_CreateSession(t *testing.T) {
	t.Run("creates a session and writes outbox event", func(t *testing.T) {
		repo := newFakeSessionRepo()
		outbox := &fakeOutboxRepo{}
		uc := NewSessionUsecase(repo, outbox, &fakeTxManager{})

		s, err := uc.CreateSession(context.Background(), "sess_1", "usr_1", "hash", "fp_1", time.Now(), time.Now().Add(time.Hour))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if s.ID != "sess_1" {
			t.Errorf("expected session id sess_1, got %s", s.ID)
		}
		stored, _ := repo.GetByID(context.Background(), "sess_1")
		if stored == nil {
			t.Fatalf("expected session to be persisted")
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "SessionStarted" {
			t.Errorf("expected SessionStarted outbox event")
		}
	})

	t.Run("invalid session parameters are rejected before persistence", func(t *testing.T) {
		repo := newFakeSessionRepo()
		outbox := &fakeOutboxRepo{}
		uc := NewSessionUsecase(repo, outbox, &fakeTxManager{})

		_, err := uc.CreateSession(context.Background(), "", "usr_1", "hash", "fp_1", time.Now(), time.Now().Add(time.Hour))
		if err == nil {
			t.Fatalf("expected error for missing session id")
		}
		if len(repo.sessions) != 0 {
			t.Errorf("expected no session persisted on validation failure")
		}
	})

	t.Run("session ttl exceeding cap is rejected", func(t *testing.T) {
		repo := newFakeSessionRepo()
		uc := NewSessionUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.CreateSession(context.Background(), "sess_1", "usr_1", "hash", "fp_1", time.Now(), time.Now().Add(25*time.Hour))
		if err != session.ErrSessionCappedTTL {
			t.Fatalf("expected ErrSessionCappedTTL, got %v", err)
		}
	})

	t.Run("repository failure propagates before outbox write", func(t *testing.T) {
		repo := newFakeSessionRepo()
		repo.createErr = errors.New("cache unavailable")
		outbox := &fakeOutboxRepo{}
		uc := NewSessionUsecase(repo, outbox, &fakeTxManager{})

		_, err := uc.CreateSession(context.Background(), "sess_1", "usr_1", "hash", "fp_1", time.Now(), time.Now().Add(time.Hour))
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestSessionUsecase_GetSession(t *testing.T) {
	t.Run("returns an unexpired session", func(t *testing.T) {
		repo := newFakeSessionRepo()
		repo.sessions["sess_1"] = &session.Session{ID: "sess_1", UserID: "usr_1", ExpiresAt: time.Now().Add(time.Hour)}
		uc := NewSessionUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		s, err := uc.GetSession(context.Background(), "sess_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if s == nil || s.ID != "sess_1" {
			t.Fatalf("expected session sess_1 to be returned")
		}
	})

	t.Run("evicts and errors on expired session", func(t *testing.T) {
		repo := newFakeSessionRepo()
		repo.sessions["sess_1"] = &session.Session{ID: "sess_1", UserID: "usr_1", ExpiresAt: time.Now().Add(-time.Hour)}
		uc := NewSessionUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		s, err := uc.GetSession(context.Background(), "sess_1")
		if err != session.ErrSessionExpired {
			t.Fatalf("expected ErrSessionExpired, got %v", err)
		}
		if s != nil {
			t.Errorf("expected nil session on expiry")
		}
		if _, ok := repo.sessions["sess_1"]; ok {
			t.Errorf("expected expired session to be evicted from repository")
		}
	})

	t.Run("returns nil for a session that does not exist", func(t *testing.T) {
		repo := newFakeSessionRepo()
		uc := NewSessionUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		s, err := uc.GetSession(context.Background(), "does_not_exist")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if s != nil {
			t.Errorf("expected nil session for missing id")
		}
	})
}

func TestSessionUsecase_RevokeSession(t *testing.T) {
	t.Run("revokes an existing session and writes outbox event", func(t *testing.T) {
		repo := newFakeSessionRepo()
		repo.sessions["sess_1"] = &session.Session{ID: "sess_1", UserID: "usr_1", ExpiresAt: time.Now().Add(time.Hour)}
		outbox := &fakeOutboxRepo{}
		uc := NewSessionUsecase(repo, outbox, &fakeTxManager{})

		err := uc.RevokeSession(context.Background(), "sess_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := repo.sessions["sess_1"]; ok {
			t.Errorf("expected session to be deleted")
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "SessionRevoked" {
			t.Errorf("expected SessionRevoked outbox event")
		}
	})

	t.Run("revoking a non-existent session is a no-op", func(t *testing.T) {
		repo := newFakeSessionRepo()
		outbox := &fakeOutboxRepo{}
		uc := NewSessionUsecase(repo, outbox, &fakeTxManager{})

		err := uc.RevokeSession(context.Background(), "does_not_exist")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox event for missing session")
		}
	})
}

func TestSessionUsecase_RevokeAllUserSessions(t *testing.T) {
	t.Run("revokes all sessions for a user and writes outbox event", func(t *testing.T) {
		repo := newFakeSessionRepo()
		repo.sessions["sess_1"] = &session.Session{ID: "sess_1", UserID: "usr_1"}
		repo.sessions["sess_2"] = &session.Session{ID: "sess_2", UserID: "usr_1"}
		repo.sessions["sess_3"] = &session.Session{ID: "sess_3", UserID: "usr_2"}
		outbox := &fakeOutboxRepo{}
		uc := NewSessionUsecase(repo, outbox, &fakeTxManager{})

		err := uc.RevokeAllUserSessions(context.Background(), "usr_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(repo.sessions) != 1 {
			t.Errorf("expected only unrelated user's session to remain, got %d", len(repo.sessions))
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "AllUserSessionsRevoked" {
			t.Errorf("expected AllUserSessionsRevoked outbox event")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		repo := newFakeSessionRepo()
		repo.deleteByUsrErr = errors.New("cache unavailable")
		outbox := &fakeOutboxRepo{}
		uc := NewSessionUsecase(repo, outbox, &fakeTxManager{})

		err := uc.RevokeAllUserSessions(context.Background(), "usr_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox event when deletion fails")
		}
	})
}
