package invite

import (
	"context"
	"errors"
	"testing"
	"time"

	"zoikonex/identity-tenancy/internal/domain/invite"
)

func TestInviteUsecase_CreateInvite(t *testing.T) {
	t.Run("creates a pending invite and returns a usable raw token", func(t *testing.T) {
		repo := newFakeInviteRepo()
		outbox := &fakeOutboxRepo{}
		uc := NewInviteUsecase(repo, outbox, &fakeTxManager{})

		rawToken, inv, err := uc.CreateInvite(context.Background(), "tn_1", "brand_1", "a@b.com", "Jane Doe", "admin_1", time.Hour)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rawToken == "" {
			t.Fatalf("expected a non-empty raw token")
		}
		if inv.Status != invite.StatusPending {
			t.Errorf("expected status %s, got %s", invite.StatusPending, inv.Status)
		}
		if inv.TokenHash == "" || inv.TokenHash == rawToken {
			t.Errorf("expected token hash to be stored instead of the raw token")
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "identity.user.invited.v1" {
			t.Errorf("expected identity.user.invited.v1 outbox event")
		}

		// The returned raw token must validate against the stored hash.
		validated, err := uc.ValidateToken(context.Background(), rawToken)
		if err != nil {
			t.Fatalf("expected raw token to validate, got error: %v", err)
		}
		if validated.Email != "a@b.com" {
			t.Errorf("expected validated invite to match, got %s", validated.Email)
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		repo := newFakeInviteRepo()
		repo.createErr = errors.New("db unavailable")
		outbox := &fakeOutboxRepo{}
		uc := NewInviteUsecase(repo, outbox, &fakeTxManager{})

		_, _, err := uc.CreateInvite(context.Background(), "tn_1", "brand_1", "a@b.com", "Jane Doe", "admin_1", time.Hour)
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestInviteUsecase_ValidateToken(t *testing.T) {
	t.Run("rejects an unknown token", func(t *testing.T) {
		repo := newFakeInviteRepo()
		uc := NewInviteUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.ValidateToken(context.Background(), "unknown-token")
		if err != ErrInvalidToken {
			t.Fatalf("expected ErrInvalidToken, got %v", err)
		}
	})

	t.Run("rejects a token for an already-accepted invite", func(t *testing.T) {
		repo := newFakeInviteRepo()
		repo.byTokenHash[hashToken("used-token")] = &invite.Invite{
			ID: "inv_1", TenantID: "tn_1", Email: "a@b.com", TokenHash: hashToken("used-token"),
			Status: invite.StatusAccepted, ExpiresAt: time.Now().Add(time.Hour),
		}
		uc := NewInviteUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.ValidateToken(context.Background(), "used-token")
		if err != ErrInvalidToken {
			t.Fatalf("expected ErrInvalidToken, got %v", err)
		}
	})

	t.Run("marks and rejects an expired invite", func(t *testing.T) {
		repo := newFakeInviteRepo()
		repo.byTokenHash[hashToken("expired-token")] = &invite.Invite{
			ID: "inv_1", TenantID: "tn_1", Email: "a@b.com", TokenHash: hashToken("expired-token"),
			Status: invite.StatusPending, ExpiresAt: time.Now().Add(-time.Hour),
		}
		uc := NewInviteUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.ValidateToken(context.Background(), "expired-token")
		if err != ErrExpired {
			t.Fatalf("expected ErrExpired, got %v", err)
		}
		stored, _ := repo.GetByTokenHash(context.Background(), hashToken("expired-token"))
		if stored.Status != invite.StatusExpired {
			t.Errorf("expected invite to be marked expired, got %s", stored.Status)
		}
	})
}

func TestInviteUsecase_MarkAccepted(t *testing.T) {
	t.Run("transitions invite to accepted and writes outbox event", func(t *testing.T) {
		repo := newFakeInviteRepo()
		inv := &invite.Invite{ID: "inv_1", TenantID: "tn_1", Email: "a@b.com", TokenHash: hashToken("raw-token"), Status: invite.StatusPending}
		repo.byTokenHash[inv.TokenHash] = inv
		outbox := &fakeOutboxRepo{}
		uc := NewInviteUsecase(repo, outbox, &fakeTxManager{})

		err := uc.MarkAccepted(context.Background(), inv)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if inv.Status != invite.StatusAccepted {
			t.Errorf("expected status %s, got %s", invite.StatusAccepted, inv.Status)
		}
		if inv.AcceptedAt == nil {
			t.Errorf("expected AcceptedAt to be set")
		}
		stored, _ := repo.GetByTokenHash(context.Background(), inv.TokenHash)
		if stored.Status != invite.StatusAccepted {
			t.Errorf("expected persisted status to be accepted")
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "identity.user.invite_accepted.v1" {
			t.Errorf("expected identity.user.invite_accepted.v1 outbox event")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		repo := newFakeInviteRepo()
		inv := &invite.Invite{ID: "inv_1", TenantID: "tn_1", TokenHash: hashToken("raw-token"), Status: invite.StatusPending}
		repo.byTokenHash[inv.TokenHash] = inv
		repo.updateErr = errors.New("db unavailable")
		outbox := &fakeOutboxRepo{}
		uc := NewInviteUsecase(repo, outbox, &fakeTxManager{})

		err := uc.MarkAccepted(context.Background(), inv)
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestInviteUsecase_PendingByEmail(t *testing.T) {
	t.Run("finds an existing pending invite", func(t *testing.T) {
		repo := newFakeInviteRepo()
		repo.byTokenHash[hashToken("raw-token")] = &invite.Invite{
			ID: "inv_1", TenantID: "tn_1", Email: "a@b.com", TokenHash: hashToken("raw-token"), Status: invite.StatusPending,
		}
		uc := NewInviteUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		found, err := uc.PendingByEmail(context.Background(), "tn_1", "a@b.com")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if found == nil || found.ID != "inv_1" {
			t.Fatalf("expected to find inv_1, got %v", found)
		}
	})

	t.Run("returns nil when no pending invite exists", func(t *testing.T) {
		repo := newFakeInviteRepo()
		uc := NewInviteUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		found, err := uc.PendingByEmail(context.Background(), "tn_1", "nobody@b.com")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if found != nil {
			t.Errorf("expected nil for missing invite")
		}
	})
}
