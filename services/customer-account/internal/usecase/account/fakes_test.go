package account

import (
	"context"
	"errors"

	"zoikonex/customer-account/internal/domain/account"
	"zoikonex/customer-account/internal/domain/outbox"
)

// fakeAccountRepo is an in-memory stand-in for account.AccountRepository.
type fakeAccountRepo struct {
	accounts    map[string]*account.Account
	createErr   error
	getErr      error
	updateErr   error
	listErr     error
	updateCalls int
}

func newFakeAccountRepo() *fakeAccountRepo {
	return &fakeAccountRepo{accounts: map[string]*account.Account{}}
}

func (f *fakeAccountRepo) Create(ctx context.Context, a *account.Account) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *a
	f.accounts[a.AccountID] = &cp
	return nil
}

func (f *fakeAccountRepo) GetByID(ctx context.Context, tenantID, accountID string) (*account.Account, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	a, ok := f.accounts[accountID]
	if !ok || a.TenantID != tenantID {
		return nil, nil
	}
	cp := *a
	return &cp, nil
}

func (f *fakeAccountRepo) Update(ctx context.Context, a *account.Account) error {
	f.updateCalls++
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.accounts[a.AccountID]; !ok {
		return errors.New("not found")
	}
	cp := *a
	f.accounts[a.AccountID] = &cp
	return nil
}

func (f *fakeAccountRepo) ListByCustomer(ctx context.Context, tenantID, customerID string) ([]account.Account, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []account.Account
	for _, a := range f.accounts {
		if a.TenantID == tenantID && a.CustomerID == customerID {
			out = append(out, *a)
		}
	}
	return out, nil
}

// fakeOutboxRepo is an in-memory stand-in for outbox.OutboxRepository.
type fakeOutboxRepo struct {
	messages  []*outbox.Outbox
	createErr error
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *outbox.Outbox) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.messages = append(f.messages, msg)
	return nil
}

func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]outbox.Outbox, error) {
	return nil, nil
}

func (f *fakeOutboxRepo) MarkProcessed(ctx context.Context, id string) error {
	return nil
}

// fakeTxManager runs the given function inline, with no real transaction semantics.
type fakeTxManager struct{}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

// fakeLocks answers whether the account is locked.
type fakeLocks bool

func (f fakeLocks) AccountLocked(context.Context, string, string) (bool, error) { return bool(f), nil }

// brokenLocks cannot answer.
type brokenLocks struct{}

func (brokenLocks) AccountLocked(context.Context, string, string) (bool, error) {
	return false, errors.New("db unavailable")
}
