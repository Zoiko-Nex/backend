package account

import (
	"context"
	"encoding/json"
	"errors"

	"zoikonex/customer-account/internal/domain/account"
	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/repository/postgres"
)

// CreateAccountInput carries everything needed to open an Account.
//
// ZN-ADR-011: the credit limit is expressed in integer minor units paired with
// a currency code — never a float. HasCreditLimit is derived from a non-zero limit.
type CreateAccountInput struct {
	ID              string
	CustomerID      string
	TenantID        string
	BrandID         string
	AccountNumber   string
	AccountType     string
	CurrencyCode    string
	ParentAccountID string

	CreditLimitMinorUnits   int64
	CreditLimitCurrencyCode string

	DataResidencyRegion string
	JurisdictionCode    string

	CausationID   string
	CorrelationID string
	TraceID       string
	SourceSystem  string
	CreatedBy     string
}

type AccountUsecase interface {
	CreateAccount(ctx context.Context, in CreateAccountInput) (*account.Account, error)
	GetAccount(ctx context.Context, tenantID, accountID string) (*account.Account, error)
	ListByCustomer(ctx context.Context, tenantID, customerID string) ([]account.Account, error)
	ActivateAccount(ctx context.Context, tenantID, accountID, causationID, updatedBy string) error
	SuspendAccount(ctx context.Context, tenantID, accountID, reason, causationID, updatedBy string) error
	CloseAccount(ctx context.Context, tenantID, accountID, reason, evidenceID, causationID, updatedBy string) error
	SetCreditLimit(ctx context.Context, tenantID, accountID string, minorUnits int64, currencyCode, causationID, updatedBy string) error
}

type accountUsecase struct {
	repo       account.AccountRepository
	outboxRepo outbox.OutboxRepository
	txManager  postgres.TxManager
}

func NewAccountUsecase(repo account.AccountRepository, outboxRepo outbox.OutboxRepository, txManager postgres.TxManager) AccountUsecase {
	return &accountUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

func (u *accountUsecase) CreateAccount(ctx context.Context, in CreateAccountInput) (*account.Account, error) {
	var created *account.Account
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		a := &account.Account{}
		event, err := a.Open(
			in.ID, in.CustomerID, in.TenantID, in.BrandID, in.AccountNumber, in.AccountType,
			in.CurrencyCode, in.ParentAccountID,
			in.DataResidencyRegion, in.JurisdictionCode,
			in.CausationID, in.CorrelationID, in.TraceID, in.SourceSystem, in.CreatedBy,
			in.CreditLimitMinorUnits, in.CreditLimitCurrencyCode, in.CreditLimitMinorUnits > 0,
		)
		if err != nil {
			return err
		}
		if err := u.repo.Create(ctx, a); err != nil {
			return err
		}
		if err := u.publish(ctx, a.AccountID, event); err != nil {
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

func (u *accountUsecase) ActivateAccount(ctx context.Context, tenantID, accountID, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, accountID, func(a *account.Account) (*account.AccountEvent, error) {
		return a.Activate(causationID, updatedBy)
	})
}

func (u *accountUsecase) SuspendAccount(ctx context.Context, tenantID, accountID, reason, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, accountID, func(a *account.Account) (*account.AccountEvent, error) {
		return a.Suspend(reason, causationID, updatedBy)
	})
}

func (u *accountUsecase) CloseAccount(ctx context.Context, tenantID, accountID, reason, evidenceID, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, accountID, func(a *account.Account) (*account.AccountEvent, error) {
		return a.Close(reason, causationID, evidenceID, updatedBy)
	})
}

func (u *accountUsecase) SetCreditLimit(ctx context.Context, tenantID, accountID string, minorUnits int64, currencyCode, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, accountID, func(a *account.Account) (*account.AccountEvent, error) {
		return a.SetCreditLimit(minorUnits, currencyCode, causationID, updatedBy)
	})
}

// mutate loads the account, applies a domain transition, persists it with the
// optimistic-lock repo, and writes the event to the outbox — one transaction.
func (u *accountUsecase) mutate(ctx context.Context, tenantID, accountID string, apply func(*account.Account) (*account.AccountEvent, error)) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		a, err := u.repo.GetByID(ctx, tenantID, accountID)
		if err != nil {
			return err
		}
		if a == nil {
			return errors.New("account not found")
		}
		event, err := apply(a)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, a); err != nil {
			return err
		}
		return u.publish(ctx, a.AccountID, event)
	})
}

func (u *accountUsecase) publish(ctx context.Context, accountID string, event *account.AccountEvent) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return u.outboxRepo.Create(ctx, &outbox.Outbox{
		AggregateType: "Account",
		AggregateID:   accountID,
		EventType:     event.EventType,
		PayloadJSON:   string(payload),
		Status:        "PENDING",
	})
}
