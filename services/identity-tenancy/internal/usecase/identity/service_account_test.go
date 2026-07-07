package identity

import (
	"context"
	"testing"
	"time"

	"zoikonex/identity-tenancy/internal/domain/user"
)

func TestServiceAccountUsecase_CreateServiceAccount(t *testing.T) {
	t.Run("creates a service account and writes outbox event", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		outbox := &fakeOutboxRepo{}
		uc := NewServiceAccountUsecase(repo, outbox, &fakeTxManager{})

		err := uc.CreateServiceAccount(context.Background(), "sa_1", "tn_1", "brand_1", "billing-worker", "desc")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		stored, _ := repo.GetByID(context.Background(), "sa_1")
		if stored == nil {
			t.Fatalf("expected service account to be persisted")
		}
		if stored.Status != user.SAStateActive {
			t.Errorf("expected status %s, got %s", user.SAStateActive, stored.Status)
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "ServiceAccountCreated" {
			t.Errorf("expected ServiceAccountCreated outbox event")
		}
	})

	t.Run("invalid technical name is rejected before persistence", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		outbox := &fakeOutboxRepo{}
		uc := NewServiceAccountUsecase(repo, outbox, &fakeTxManager{})

		err := uc.CreateServiceAccount(context.Background(), "sa_1", "tn_1", "brand_1", "Invalid Name!", "desc")
		if err != user.ErrInvalidSAName {
			t.Fatalf("expected ErrInvalidSAName, got %v", err)
		}
		if len(repo.accounts) != 0 {
			t.Errorf("expected no service account persisted on validation failure")
		}
	})
}

func TestServiceAccountUsecase_SuspendAndReactivate(t *testing.T) {
	t.Run("suspends an active service account", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		repo.accounts["sa_1"] = &user.ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: user.SAStateActive}
		outbox := &fakeOutboxRepo{}
		uc := NewServiceAccountUsecase(repo, outbox, &fakeTxManager{})

		err := uc.SuspendServiceAccount(context.Background(), "sa_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "sa_1")
		if stored.Status != user.SAStateSuspended {
			t.Errorf("expected status %s, got %s", user.SAStateSuspended, stored.Status)
		}
	})

	t.Run("errors when service account does not exist", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		uc := NewServiceAccountUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.SuspendServiceAccount(context.Background(), "does_not_exist")
		if err == nil {
			t.Fatalf("expected error for missing service account")
		}
	})

	t.Run("reactivates a suspended service account", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		repo.accounts["sa_1"] = &user.ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: user.SAStateSuspended}
		outbox := &fakeOutboxRepo{}
		uc := NewServiceAccountUsecase(repo, outbox, &fakeTxManager{})

		err := uc.ReactivateServiceAccount(context.Background(), "sa_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "sa_1")
		if stored.Status != user.SAStateActive {
			t.Errorf("expected status %s, got %s", user.SAStateActive, stored.Status)
		}
	})

	t.Run("cannot suspend a terminated service account", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		repo.accounts["sa_1"] = &user.ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: user.SAStateTerminated}
		uc := NewServiceAccountUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.SuspendServiceAccount(context.Background(), "sa_1")
		if err != user.ErrInvalidSAState {
			t.Fatalf("expected ErrInvalidSAState, got %v", err)
		}
	})
}

func TestServiceAccountUsecase_TerminateServiceAccount(t *testing.T) {
	t.Run("terminates a service account", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		repo.accounts["sa_1"] = &user.ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: user.SAStateActive}
		outbox := &fakeOutboxRepo{}
		uc := NewServiceAccountUsecase(repo, outbox, &fakeTxManager{})

		err := uc.TerminateServiceAccount(context.Background(), "sa_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "sa_1")
		if stored.Status != user.SAStateTerminated {
			t.Errorf("expected status %s, got %s", user.SAStateTerminated, stored.Status)
		}
	})

	t.Run("double terminate fails", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		repo.accounts["sa_1"] = &user.ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: user.SAStateTerminated}
		outbox := &fakeOutboxRepo{}
		uc := NewServiceAccountUsecase(repo, outbox, &fakeTxManager{})

		err := uc.TerminateServiceAccount(context.Background(), "sa_1")
		if err != user.ErrInvalidSAState {
			t.Fatalf("expected ErrInvalidSAState, got %v", err)
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox event on rejected termination")
		}
	})
}

func TestServiceAccountUsecase_IssueAPIKey(t *testing.T) {
	t.Run("issues an api key and writes outbox event", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		repo.accounts["sa_1"] = &user.ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: user.SAStateActive}
		outbox := &fakeOutboxRepo{}
		uc := NewServiceAccountUsecase(repo, outbox, &fakeTxManager{})

		err := uc.IssueAPIKey(context.Background(), "key_1", "sa_1", "abcd1234", "hash", time.Now().AddDate(0, 6, 0))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetKeyByHash(context.Background(), "hash")
		if stored == nil {
			t.Fatalf("expected api key to be persisted")
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "APIKeyIssued" {
			t.Errorf("expected APIKeyIssued outbox event")
		}
	})

	t.Run("errors when service account does not exist", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		uc := NewServiceAccountUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.IssueAPIKey(context.Background(), "key_1", "does_not_exist", "abcd1234", "hash", time.Now().AddDate(0, 6, 0))
		if err == nil {
			t.Fatalf("expected error for missing service account")
		}
	})

	t.Run("invalid key parameters are rejected before persistence", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		repo.accounts["sa_1"] = &user.ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: user.SAStateActive}
		outbox := &fakeOutboxRepo{}
		uc := NewServiceAccountUsecase(repo, outbox, &fakeTxManager{})

		err := uc.IssueAPIKey(context.Background(), "key_1", "sa_1", "short", "hash", time.Now().AddDate(0, 6, 0))
		if err == nil {
			t.Fatalf("expected error for invalid prefix length")
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox event on rejected key issuance")
		}
	})
}

func TestServiceAccountUsecase_RevokeAPIKey(t *testing.T) {
	t.Run("revokes an active api key", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		repo.keysByHash["hash_1"] = &user.APIKey{ID: "key_1", ServiceAccountID: "sa_1", TokenHash: "hash_1", Status: user.APIKeyStateActive}
		outbox := &fakeOutboxRepo{}
		uc := NewServiceAccountUsecase(repo, outbox, &fakeTxManager{})

		err := uc.RevokeAPIKey(context.Background(), "hash_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetKeyByHash(context.Background(), "hash_1")
		if stored.Status != user.APIKeyStateRevoked {
			t.Errorf("expected status %s, got %s", user.APIKeyStateRevoked, stored.Status)
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "APIKeyRevoked" {
			t.Errorf("expected APIKeyRevoked outbox event")
		}
	})

	t.Run("errors when api key does not exist", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		uc := NewServiceAccountUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.RevokeAPIKey(context.Background(), "does_not_exist")
		if err == nil {
			t.Fatalf("expected error for missing api key")
		}
	})

	t.Run("revoking an already revoked key fails", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		repo.keysByHash["hash_1"] = &user.APIKey{ID: "key_1", ServiceAccountID: "sa_1", TokenHash: "hash_1", Status: user.APIKeyStateRevoked}
		outbox := &fakeOutboxRepo{}
		uc := NewServiceAccountUsecase(repo, outbox, &fakeTxManager{})

		err := uc.RevokeAPIKey(context.Background(), "hash_1")
		if err != user.ErrAPIKeyRevoked {
			t.Fatalf("expected ErrAPIKeyRevoked, got %v", err)
		}
	})
}

func TestServiceAccountUsecase_RegisterClientAndRotateSecret(t *testing.T) {
	t.Run("registers an oauth client", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		repo.accounts["sa_1"] = &user.ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: user.SAStateActive}
		outbox := &fakeOutboxRepo{}
		uc := NewServiceAccountUsecase(repo, outbox, &fakeTxManager{})

		err := uc.RegisterClient(context.Background(), "client_row_1", "sa_1", "client_1", "secret_hash", []string{"https://example.com/callback"}, []string{"read"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetClientByID(context.Background(), "client_1")
		if stored == nil {
			t.Fatalf("expected oauth client to be persisted")
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "OAuthClientRegistered" {
			t.Errorf("expected OAuthClientRegistered outbox event")
		}
	})

	t.Run("errors registering client when service account does not exist", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		uc := NewServiceAccountUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.RegisterClient(context.Background(), "client_row_1", "does_not_exist", "client_1", "secret_hash", nil, nil)
		if err == nil {
			t.Fatalf("expected error for missing service account")
		}
	})

	t.Run("rotates an oauth client secret", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		repo.clientsByID["client_1"] = &user.ClientCredential{ID: "client_row_1", ServiceAccountID: "sa_1", ClientID: "client_1", ClientSecretHash: "old_hash"}
		outbox := &fakeOutboxRepo{}
		uc := NewServiceAccountUsecase(repo, outbox, &fakeTxManager{})

		err := uc.RotateClientSecret(context.Background(), "client_1", "new_hash")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetClientByID(context.Background(), "client_1")
		if stored.ClientSecretHash != "new_hash" {
			t.Errorf("expected secret hash updated")
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "OAuthClientSecretRotated" {
			t.Errorf("expected OAuthClientSecretRotated outbox event")
		}
	})

	t.Run("errors rotating secret when client does not exist", func(t *testing.T) {
		repo := newFakeServiceAccountRepo()
		uc := NewServiceAccountUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.RotateClientSecret(context.Background(), "does_not_exist", "new_hash")
		if err == nil {
			t.Fatalf("expected error for missing oauth client")
		}
	})
}
