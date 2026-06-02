package identity

import (
	"context"
	"encoding/json"
	"errors"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/user"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

type UserUsecase interface {
	RegisterUser(ctx context.Context, id, tenantID, brandID, email, fullName string) error
	ActivateUser(ctx context.Context, id, credentialID string) error
	SuspendUser(ctx context.Context, id, reason string) error
	UnlockUser(ctx context.Context, id string) error
	TerminateUser(ctx context.Context, id string) error
}

type userUsecase struct {
	repo       user.UserRepository
	outboxRepo audit.OutboxRepository
	txManager  postgres.TxManager
}

func NewUserUsecase(repo user.UserRepository, outboxRepo audit.OutboxRepository, txManager postgres.TxManager) UserUsecase {
	return &userUsecase{
		repo:       repo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (u *userUsecase) RegisterUser(ctx context.Context, id, tenantID, brandID, email, fullName string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		usr := &user.User{}
		event, err := usr.Register(id, tenantID, brandID, email, fullName)
		if err != nil {
			return err
		}

		err = u.repo.Create(ctx, usr)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "User",
			AggregateID:   usr.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *userUsecase) ActivateUser(ctx context.Context, id, credentialID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		usr, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if usr == nil {
			return errors.New("user not found")
		}

		event, err := usr.Activate(credentialID)
		if err != nil {
			return err
		}

		err = u.repo.Update(ctx, usr)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "User",
			AggregateID:   usr.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *userUsecase) SuspendUser(ctx context.Context, id, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		usr, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if usr == nil {
			return errors.New("user not found")
		}

		event, err := usr.Suspend(reason)
		if err != nil {
			return err
		}

		err = u.repo.Update(ctx, usr)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "User",
			AggregateID:   usr.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *userUsecase) UnlockUser(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		usr, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if usr == nil {
			return errors.New("user not found")
		}

		event, err := usr.Unlock()
		if err != nil {
			return err
		}

		err = u.repo.Update(ctx, usr)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "User",
			AggregateID:   usr.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *userUsecase) TerminateUser(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		usr, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if usr == nil {
			return errors.New("user not found")
		}

		event, err := usr.Terminate()
		if err != nil {
			return err
		}

		err = u.repo.Update(ctx, usr)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "User",
			AggregateID:   usr.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}
