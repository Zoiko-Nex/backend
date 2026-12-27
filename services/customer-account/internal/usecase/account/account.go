package account

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"zoikonex/customer-account/internal/domain/account"
	"zoikonex/customer-account/internal/domain/customer"
	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/domain/party"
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

var (
	// ErrJurisdictionRequired: no jurisdiction was given and none is recorded
	// on the customer or its party. Billing taxes an account by its
	// jurisdiction, so an account is never opened without one.
	ErrJurisdictionRequired = errors.New("jurisdiction_code is required: it was not given and the customer's party has none")
	// ErrCustomerNotFound: the customer does not exist in this tenant.
	ErrCustomerNotFound = errors.New("customer not found")
	// ErrAccountLocked: the account cannot be closed for now. The message is
	// neutral on purpose: whoever reads it must not learn of a line separation
	// request from it (47 CFR 64.6402(h), (i)).
	ErrAccountLocked = errors.New("the account is locked for now and cannot be closed")
)

// CustomerReader and PartyReader are the lookups CreateAccount uses to
// inherit the jurisdiction and residency region of the account holder.
type CustomerReader interface {
	GetByID(ctx context.Context, tenantID, customerID string) (*customer.Customer, error)
}

type PartyReader interface {
	GetByID(ctx context.Context, tenantID, partyID string) (*party.Party, error)
}

// AccountLocks says whether an account is locked against cancellation (47 CFR
// 64.6402(k)). The line-protection repository implements it.
type AccountLocks interface {
	AccountLocked(ctx context.Context, tenantID, accountID string) (bool, error)
}

type accountUsecase struct {
	repo       account.AccountRepository
	outboxRepo outbox.OutboxRepository
	txManager  postgres.TxManager
	customers  CustomerReader
	parties    PartyReader
	locks      AccountLocks
}

func NewAccountUsecase(repo account.AccountRepository, outboxRepo outbox.OutboxRepository, txManager postgres.TxManager, customers CustomerReader, parties PartyReader, locks AccountLocks) AccountUsecase {
	return &accountUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager, customers: customers, parties: parties, locks: locks}
}

// DefaultResidencyRegion is used only when neither the request, the customer
// nor its party records a region (the column's own default).
const DefaultResidencyRegion = "us-east-1"

// resolveLocation fills the account's jurisdiction and residency region. An
// explicit value wins. Otherwise they are inherited from the account holder:
// the customer's party first (it is where they are captured), then the
// customer record. A missing jurisdiction is refused, never guessed.
func (u *accountUsecase) resolveLocation(ctx context.Context, in *CreateAccountInput) error {
	if in.JurisdictionCode == "" || in.DataResidencyRegion == "" {
		jurisdiction, region, err := u.holderLocation(ctx, in.TenantID, in.CustomerID)
		if err != nil {
			return err
		}
		if in.JurisdictionCode == "" {
			in.JurisdictionCode = jurisdiction
		}
		if in.DataResidencyRegion == "" {
			in.DataResidencyRegion = region
		}
	}
	if in.JurisdictionCode == "" {
		return ErrJurisdictionRequired
	}
	if in.DataResidencyRegion == "" {
		in.DataResidencyRegion = DefaultResidencyRegion
	}
	return nil
}

func (u *accountUsecase) holderLocation(ctx context.Context, tenantID, customerID string) (jurisdiction, region string, err error) {
	if u.customers == nil {
		return "", "", nil
	}
	c, err := u.customers.GetByID(ctx, tenantID, customerID)
	if err != nil {
		return "", "", err
	}
	if c == nil {
		return "", "", ErrCustomerNotFound
	}
	if u.parties != nil && c.PartyID != "" {
		p, err := u.parties.GetByID(ctx, tenantID, c.PartyID)
		if err != nil {
			return "", "", err
		}
		if p != nil {
			jurisdiction, region = p.JurisdictionCode, p.DataResidencyRegion
		}
	}
	if jurisdiction == "" {
		jurisdiction = c.JurisdictionCode
	}
	if region == "" {
		region = c.DataResidencyRegion
	}
	return strings.ToUpper(strings.TrimSpace(jurisdiction)), strings.TrimSpace(region), nil
}

func (u *accountUsecase) CreateAccount(ctx context.Context, in CreateAccountInput) (*account.Account, error) {
	in.JurisdictionCode = strings.ToUpper(strings.TrimSpace(in.JurisdictionCode))
	if err := u.resolveLocation(ctx, &in); err != nil {
		return nil, err
	}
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
	return u.mutate(ctx, tenantID, accountID, func(_ context.Context, a *account.Account) (*account.AccountEvent, error) {
		return a.Activate(causationID, updatedBy)
	})
}

func (u *accountUsecase) SuspendAccount(ctx context.Context, tenantID, accountID, reason, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, accountID, func(_ context.Context, a *account.Account) (*account.AccountEvent, error) {
		return a.Suspend(reason, causationID, updatedBy)
	})
}

func (u *accountUsecase) CloseAccount(ctx context.Context, tenantID, accountID, reason, evidenceID, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, accountID, func(ctx context.Context, a *account.Account) (*account.AccountEvent, error) {
		// Closing an account cancels its lines, so the lock covers it too.
		locked, err := u.locks.AccountLocked(ctx, tenantID, accountID)
		if err != nil {
			return nil, err
		}
		if locked {
			return nil, ErrAccountLocked
		}
		return a.Close(reason, causationID, evidenceID, updatedBy)
	})
}

func (u *accountUsecase) SetCreditLimit(ctx context.Context, tenantID, accountID string, minorUnits int64, currencyCode, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, accountID, func(_ context.Context, a *account.Account) (*account.AccountEvent, error) {
		return a.SetCreditLimit(minorUnits, currencyCode, causationID, updatedBy)
	})
}

// mutate loads the account, applies a domain transition, persists it with the
// optimistic-lock repo, and writes the event to the outbox — one transaction.
func (u *accountUsecase) mutate(ctx context.Context, tenantID, accountID string, apply func(context.Context, *account.Account) (*account.AccountEvent, error)) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		a, err := u.repo.GetByID(ctx, tenantID, accountID)
		if err != nil {
			return err
		}
		if a == nil {
			return errors.New("account not found")
		}
		event, err := apply(ctx, a)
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
