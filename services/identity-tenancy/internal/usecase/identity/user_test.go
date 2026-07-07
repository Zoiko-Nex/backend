package identity

import (
	"context"
	"errors"
	"testing"

	"zoikonex/identity-tenancy/internal/domain/user"
)

func TestUserUsecase_RegisterUser(t *testing.T) {
	t.Run("registers user and writes outbox event", func(t *testing.T) {
		repo := newFakeUserRepo()
		outbox := &fakeOutboxRepo{}
		uc := NewUserUsecase(repo, outbox, &fakeTxManager{})

		err := uc.RegisterUser(context.Background(), "usr_1", "tn_1", "brand_1", "a@b.com", "Jane Doe")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		stored, _ := repo.GetByID(context.Background(), "usr_1")
		if stored == nil {
			t.Fatalf("expected user to be persisted")
		}
		if stored.Status != user.UserStateRegistered {
			t.Errorf("expected status %s, got %s", user.UserStateRegistered, stored.Status)
		}
		if len(outbox.messages) != 1 {
			t.Fatalf("expected 1 outbox message, got %d", len(outbox.messages))
		}
		if outbox.messages[0].EventType != "UserRegistered" {
			t.Errorf("expected UserRegistered event, got %s", outbox.messages[0].EventType)
		}
	})

	t.Run("invalid email is rejected before persistence", func(t *testing.T) {
		repo := newFakeUserRepo()
		outbox := &fakeOutboxRepo{}
		uc := NewUserUsecase(repo, outbox, &fakeTxManager{})

		err := uc.RegisterUser(context.Background(), "usr_1", "tn_1", "brand_1", "not-an-email", "Jane Doe")
		if err != user.ErrInvalidEmail {
			t.Fatalf("expected ErrInvalidEmail, got %v", err)
		}
		if len(repo.users) != 0 {
			t.Errorf("expected no user persisted on validation failure")
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox message on validation failure")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		repo := newFakeUserRepo()
		repo.createErr = errors.New("db unavailable")
		outbox := &fakeOutboxRepo{}
		uc := NewUserUsecase(repo, outbox, &fakeTxManager{})

		err := uc.RegisterUser(context.Background(), "usr_1", "tn_1", "brand_1", "a@b.com", "Jane Doe")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestUserUsecase_ActivateUser(t *testing.T) {
	t.Run("activates a registered user", func(t *testing.T) {
		repo := newFakeUserRepo()
		repo.users["usr_1"] = &user.User{ID: "usr_1", TenantID: "tn_1", Email: "a@b.com", FullName: "Jane Doe", Status: user.UserStateRegistered}
		outbox := &fakeOutboxRepo{}
		uc := NewUserUsecase(repo, outbox, &fakeTxManager{})

		err := uc.ActivateUser(context.Background(), "usr_1", "cred_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		stored, _ := repo.GetByID(context.Background(), "usr_1")
		if stored.Status != user.UserStateActive {
			t.Errorf("expected status %s, got %s", user.UserStateActive, stored.Status)
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "UserActivated" {
			t.Errorf("expected UserActivated outbox event")
		}
	})

	t.Run("errors when user does not exist", func(t *testing.T) {
		repo := newFakeUserRepo()
		outbox := &fakeOutboxRepo{}
		uc := NewUserUsecase(repo, outbox, &fakeTxManager{})

		err := uc.ActivateUser(context.Background(), "does_not_exist", "cred_1")
		if err == nil {
			t.Fatalf("expected error for missing user")
		}
	})

	t.Run("illegal state transition is rejected and not persisted", func(t *testing.T) {
		repo := newFakeUserRepo()
		repo.users["usr_1"] = &user.User{ID: "usr_1", TenantID: "tn_1", Status: user.UserStateTerminated}
		outbox := &fakeOutboxRepo{}
		uc := NewUserUsecase(repo, outbox, &fakeTxManager{})

		err := uc.ActivateUser(context.Background(), "usr_1", "cred_1")
		if err != user.ErrInvalidUserState {
			t.Fatalf("expected ErrInvalidUserState, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})
}

func TestUserUsecase_SuspendUser(t *testing.T) {
	t.Run("suspends an active user", func(t *testing.T) {
		repo := newFakeUserRepo()
		repo.users["usr_1"] = &user.User{ID: "usr_1", TenantID: "tn_1", Status: user.UserStateActive}
		outbox := &fakeOutboxRepo{}
		uc := NewUserUsecase(repo, outbox, &fakeTxManager{})

		err := uc.SuspendUser(context.Background(), "usr_1", "fraud suspected")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "usr_1")
		if stored.Status != user.UserStateSuspended {
			t.Errorf("expected status %s, got %s", user.UserStateSuspended, stored.Status)
		}
	})

	t.Run("cannot suspend a user that is not active", func(t *testing.T) {
		repo := newFakeUserRepo()
		repo.users["usr_1"] = &user.User{ID: "usr_1", TenantID: "tn_1", Status: user.UserStateRegistered}
		outbox := &fakeOutboxRepo{}
		uc := NewUserUsecase(repo, outbox, &fakeTxManager{})

		err := uc.SuspendUser(context.Background(), "usr_1", "fraud suspected")
		if err != user.ErrInvalidUserState {
			t.Fatalf("expected ErrInvalidUserState, got %v", err)
		}
	})
}

func TestUserUsecase_UnlockUser(t *testing.T) {
	t.Run("unlocks a suspended user", func(t *testing.T) {
		repo := newFakeUserRepo()
		repo.users["usr_1"] = &user.User{ID: "usr_1", TenantID: "tn_1", Status: user.UserStateSuspended}
		outbox := &fakeOutboxRepo{}
		uc := NewUserUsecase(repo, outbox, &fakeTxManager{})

		err := uc.UnlockUser(context.Background(), "usr_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "usr_1")
		if stored.Status != user.UserStateActive {
			t.Errorf("expected status %s, got %s", user.UserStateActive, stored.Status)
		}
	})

	t.Run("cannot unlock a user that is not suspended", func(t *testing.T) {
		repo := newFakeUserRepo()
		repo.users["usr_1"] = &user.User{ID: "usr_1", TenantID: "tn_1", Status: user.UserStateActive}
		uc := NewUserUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.UnlockUser(context.Background(), "usr_1")
		if err != user.ErrInvalidUserState {
			t.Fatalf("expected ErrInvalidUserState, got %v", err)
		}
	})
}

func TestUserUsecase_TerminateUser(t *testing.T) {
	t.Run("terminates user and anonymizes PII in persisted record", func(t *testing.T) {
		repo := newFakeUserRepo()
		repo.users["usr_1"] = &user.User{ID: "usr_1", TenantID: "tn_1", Email: "real@person.com", FullName: "Real Person", Status: user.UserStateActive}
		outbox := &fakeOutboxRepo{}
		uc := NewUserUsecase(repo, outbox, &fakeTxManager{})

		err := uc.TerminateUser(context.Background(), "usr_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "usr_1")
		if stored.Status != user.UserStateTerminated {
			t.Errorf("expected status %s, got %s", user.UserStateTerminated, stored.Status)
		}
		if stored.Email == "real@person.com" {
			t.Errorf("expected persisted email to be anonymized")
		}
	})

	t.Run("terminating an already terminated user fails and does not double-write", func(t *testing.T) {
		repo := newFakeUserRepo()
		repo.users["usr_1"] = &user.User{ID: "usr_1", TenantID: "tn_1", Status: user.UserStateTerminated}
		outbox := &fakeOutboxRepo{}
		uc := NewUserUsecase(repo, outbox, &fakeTxManager{})

		err := uc.TerminateUser(context.Background(), "usr_1")
		if err != user.ErrInvalidUserState {
			t.Fatalf("expected ErrInvalidUserState, got %v", err)
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox event when termination is rejected")
		}
	})
}
