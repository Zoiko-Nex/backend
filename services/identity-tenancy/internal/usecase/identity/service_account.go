package identity

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/authorization"
	"zoikonex/identity-tenancy/internal/domain/user"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

type ServiceAccountUsecase interface {
	CreateServiceAccount(ctx context.Context, id, tenantID, brandID, techName, description string) error
	SuspendServiceAccount(ctx context.Context, id string) error
	ReactivateServiceAccount(ctx context.Context, id string) error
	TerminateServiceAccount(ctx context.Context, id string) error

	IssueAPIKey(ctx context.Context, keyID, saID, prefix, hash string, expiresAt time.Time) error
	RevokeAPIKey(ctx context.Context, keyHash string) error

	RegisterClient(ctx context.Context, id, saID, clientID, secretHash string, redirectURIs, allowedScopes []string) error
	RotateClientSecret(ctx context.Context, clientID, newSecretHash string) error
}

type serviceAccountUsecase struct {
	repo       user.ServiceAccountRepository
	outboxRepo audit.OutboxRepository
	txManager  postgres.TxManager
}

func NewServiceAccountUsecase(
	repo user.ServiceAccountRepository,
	outboxRepo audit.OutboxRepository,
	txManager postgres.TxManager,
) ServiceAccountUsecase {
	return &serviceAccountUsecase{
		repo:       repo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (u *serviceAccountUsecase) CreateServiceAccount(ctx context.Context, id, tenantID, brandID, techName, description string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		sa := &user.ServiceAccount{}
		event, err := sa.Create(id, tenantID, brandID, techName, description)
		if err != nil {
			return err
		}

		err = u.repo.Create(ctx, sa)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "ServiceAccount",
			AggregateID:   sa.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *serviceAccountUsecase) SuspendServiceAccount(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		sa, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if sa == nil {
			return errors.New("service account not found")
		}

		event, err := sa.Suspend()
		if err != nil {
			return err
		}

		err = u.repo.Update(ctx, sa)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "ServiceAccount",
			AggregateID:   sa.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *serviceAccountUsecase) ReactivateServiceAccount(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		sa, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if sa == nil {
			return errors.New("service account not found")
		}

		event, err := sa.Reactivate()
		if err != nil {
			return err
		}

		err = u.repo.Update(ctx, sa)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "ServiceAccount",
			AggregateID:   sa.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *serviceAccountUsecase) TerminateServiceAccount(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		sa, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if sa == nil {
			return errors.New("service account not found")
		}

		event, err := sa.Terminate()
		if err != nil {
			return err
		}

		err = u.repo.Update(ctx, sa)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "ServiceAccount",
			AggregateID:   sa.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *serviceAccountUsecase) IssueAPIKey(ctx context.Context, keyID, saID, prefix, hash string, expiresAt time.Time) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		sa, err := u.repo.GetByID(ctx, saID)
		if err != nil {
			return err
		}
		if sa == nil {
			return errors.New("service account not found")
		}

		key := &user.APIKey{
			ID: keyID,
		}
		err = key.Issue(sa.ID, prefix, hash, expiresAt)
		if err != nil {
			return err
		}

		err = u.repo.IssueKey(ctx, key)
		if err != nil {
			return err
		}

		event := &user.IdentityEvent{
			IdentityID: sa.ID,
			EventType:  "APIKeyIssued",
			Timestamp:  time.Now().UTC(),
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "ServiceAccount",
			AggregateID:   sa.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *serviceAccountUsecase) RevokeAPIKey(ctx context.Context, keyHash string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		key, err := u.repo.GetKeyByHash(ctx, keyHash)
		if err != nil {
			return err
		}
		if key == nil {
			return errors.New("api key not found")
		}

		err = key.Revoke()
		if err != nil {
			return err
		}

		err = u.repo.UpdateKey(ctx, key)
		if err != nil {
			return err
		}

		event := &user.IdentityEvent{
			IdentityID: key.ServiceAccountID,
			EventType:  "APIKeyRevoked",
			Timestamp:  time.Now().UTC(),
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "ServiceAccount",
			AggregateID:   key.ServiceAccountID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *serviceAccountUsecase) RegisterClient(
	ctx context.Context,
	id, saID, clientID, secretHash string,
	redirectURIs, allowedScopes []string,
) error {
	// Allowed scopes become the roles claim of every token this client is
	// issued, so they must not carry a platform- or tenant-admin identifier.
	for _, scope := range allowedScopes {
		if authorization.IsReservedRoleName(scope) {
			return authorization.ErrReservedRoleName
		}
	}
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		sa, err := u.repo.GetByID(ctx, saID)
		if err != nil {
			return err
		}
		if sa == nil {
			return errors.New("service account not found")
		}

		client := &user.ClientCredential{
			ID:               id,
			ServiceAccountID: sa.ID,
			ClientID:         clientID,
			ClientSecretHash: secretHash,
			RedirectURIs:     redirectURIs,
			AllowedScopes:    allowedScopes,
			Version:          1,
			CreatedAt:        time.Now().UTC(),
		}

		err = u.repo.RegisterClient(ctx, client)
		if err != nil {
			return err
		}

		event := &user.IdentityEvent{
			IdentityID: sa.ID,
			EventType:  "OAuthClientRegistered",
			Timestamp:  time.Now().UTC(),
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "ServiceAccount",
			AggregateID:   sa.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *serviceAccountUsecase) RotateClientSecret(ctx context.Context, clientID, newSecretHash string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		client, err := u.repo.GetClientByID(ctx, clientID)
		if err != nil {
			return err
		}
		if client == nil {
			return errors.New("oauth client credential not found")
		}

		client.ClientSecretHash = newSecretHash
		err = u.repo.UpdateClient(ctx, client)
		if err != nil {
			return err
		}

		event := &user.IdentityEvent{
			IdentityID: client.ServiceAccountID,
			EventType:  "OAuthClientSecretRotated",
			Timestamp:  time.Now().UTC(),
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "ServiceAccount",
			AggregateID:   client.ServiceAccountID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}
