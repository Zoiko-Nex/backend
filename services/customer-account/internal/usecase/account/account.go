package account

import (
	"context"
	"encoding/json"
	"errors"

	"zoikonex/customer-account/internal/domain/account"
	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/repository/postgres"
)

type AccountUsecase interface {
	CreateAccount(ctx context.Context, id, customerID, tenantID, brandID, accountNumber, accountType, currencyCode, parentAccountID string, creditLimit *float64, traceID, correlationID string) (*account.Account, error)
	GetAccount(ctx context.Context, tenantID, accountID string) (*account.Account, error)
	ListByCustomer(ctx context.Context, tenantID, customerID string) ([]account.Account, error)
	ActivateAccount(ctx context.Context, tenantID, accountID string) error
	SuspendAccount(ctx context.Context, tenantID, accountID, reason string) error
	CloseAccount(ctx context.Context, tenantID, accountID, reason string) error
}

type accountUsecase struct {
	repo       account.AccountRepository
	outboxRepo outbox.OutboxRepository
	txManager  postgres.TxManager
}

func NewAccountUsecase(repo account.AccountRepository, outboxRepo outbox.OutboxRepository, txManager postgres.TxManager) AccountUsecase {
	return &accountUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

func (u *accountUsecase) CreateAccount(ctx context.Context, id, customerID, tenantID, brandID, accountNumber, accountType, currencyCode, parentAccountID string, creditLimit *float64, traceID, correlationID string) (*account.Account, error) {
	var created *account.Account
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		a := &account.Account{}
		event, err := a.Open(id, customerID, tenantID, brandID, accountNumber, accountType, currencyCode, parentAccountID, creditLimit, traceID, correlationID)
		if err != nil {
			return err
		}

		if err := u.repo.Create(ctx, a); err != nil {
			return err
		}

		payload, _ := json.Marshal(event)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Account",
			AggregateID:   a.AccountID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}); err != nil {
			return err
		}

		created = a
		return nil
	})
	return created, err
}

func (u *accountUsecase) GetAccount(ctx context.Context, tenantID, accountID string) (*account.Account, error) {
	a, err := u.repo.GetByID(ctx, tenantID, accountID)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, errors.New("account not found")
	}
	return a, nil
}

func (u *accountUsecase) ListByCustomer(ctx context.Context, tenantID, customerID string) ([]account.Account, error) {
	return u.repo.ListByCustomer(ctx, tenantID, customerID)
}

func (u *accountUsecase) ActivateAccount(ctx context.Context, tenantID, accountID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		a, err := u.repo.GetByID(ctx, tenantID, accountID)
		if err != nil {
			return err
		}
		if a == nil {
			return errors.New("account not found")
		}
		event, err := a.Activate()
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, a); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{AggregateType: "Account", AggregateID: a.AccountID, EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING"})
	})
}

func (u *accountUsecase) SuspendAccount(ctx context.Context, tenantID, accountID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		a, err := u.repo.GetByID(ctx, tenantID, accountID)
		if err != nil {
			return err
		}
		if a == nil {
			return errors.New("account not found")
		}
		event, err := a.Suspend(reason)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, a); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{AggregateType: "Account", AggregateID: a.AccountID, EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING"})
	})
}

func (u *accountUsecase) CloseAccount(ctx context.Context, tenantID, accountID, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		a, err := u.repo.GetByID(ctx, tenantID, accountID)
		if err != nil {
			return err
		}
		if a == nil {
			return errors.New("account not found")
		}
		event, err := a.Close(reason)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, a); err != nil {
			return err
		}
		payload, _ := json.Marshal(event)
		return u.outboxRepo.Create(ctx, &outbox.Outbox{AggregateType: "Account", AggregateID: a.AccountID, EventType: event.EventType, PayloadJSON: string(payload), Status: "PENDING"})
	})
}
