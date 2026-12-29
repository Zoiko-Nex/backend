package account

import (
	"context"
	"errors"
	"testing"

	"zoikonex/customer-account/internal/domain/account"
)

func validCreateInput() CreateAccountInput {
	return CreateAccountInput{
		ID:                  "acc_1",
		CustomerID:          "cust_1",
		TenantID:            "tn_1",
		BrandID:             "brand_1",
		AccountNumber:       "ACC-0001",
		AccountType:         account.TypeRetail,
		CurrencyCode:        "USD",
		DataResidencyRegion: "us-east",
		JurisdictionCode:    "US",
		CausationID:         "cau_1",
		CorrelationID:       "cor_1",
		TraceID:             "trace_1",
		SourceSystem:        "customer-account",
		CreatedBy:           "user_1",
	}
}

func TestAccountUsecase_CreateAccount(t *testing.T) {
	t.Run("creates account and writes outbox event", func(t *testing.T) {
		repo := newFakeAccountRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		created, err := uc.CreateAccount(context.Background(), validCreateInput())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if created.AccountStatus != account.StatusCreated {
			t.Errorf("expected status %s, got %s", account.StatusCreated, created.AccountStatus)
		}

		stored, _ := repo.GetByID(context.Background(), "tn_1", "acc_1")
		if stored == nil {
			t.Fatalf("expected account to be persisted")
		}
		if len(outboxRepo.messages) != 1 {
			t.Fatalf("expected 1 outbox message, got %d", len(outboxRepo.messages))
		}
		if outboxRepo.messages[0].EventType != "customer.account.opened.v1" {
			t.Errorf("unexpected event type %s", outboxRepo.messages[0].EventType)
		}
	})

	t.Run("invalid account type is rejected before persistence", func(t *testing.T) {
		repo := newFakeAccountRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		in := validCreateInput()
		in.AccountType = "NOT_A_TYPE"

		_, err := uc.CreateAccount(context.Background(), in)
		if !errors.Is(err, account.ErrInvalidAccountType) {
			t.Fatalf("expected ErrInvalidAccountType, got %v", err)
		}
		if len(repo.accounts) != 0 {
			t.Errorf("expected no account persisted on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message on validation failure")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		repo := newFakeAccountRepo()
		repo.createErr = errors.New("db unavailable")
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		_, err := uc.CreateAccount(context.Background(), validCreateInput())
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestAccountUsecase_ActivateAccount(t *testing.T) {
	t.Run("activates a created account", func(t *testing.T) {
		repo := newFakeAccountRepo()
		repo.accounts["acc_1"] = &account.Account{AccountID: "acc_1", TenantID: "tn_1", AccountStatus: account.StatusCreated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		err := uc.ActivateAccount(context.Background(), "tn_1", "acc_1", "cau_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "acc_1")
		if stored.AccountStatus != account.StatusActive {
			t.Errorf("expected status %s, got %s", account.StatusActive, stored.AccountStatus)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "customer.account.activated.v1" {
			t.Errorf("expected customer.account.activated.v1 outbox event")
		}
	})

	t.Run("errors when account does not exist", func(t *testing.T) {
		repo := newFakeAccountRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		err := uc.ActivateAccount(context.Background(), "tn_1", "does_not_exist", "cau_1", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing account")
		}
	})

	t.Run("illegal state transition is rejected and not persisted", func(t *testing.T) {
		repo := newFakeAccountRepo()
		repo.accounts["acc_1"] = &account.Account{AccountID: "acc_1", TenantID: "tn_1", AccountStatus: account.StatusClosed, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		err := uc.ActivateAccount(context.Background(), "tn_1", "acc_1", "cau_1", "user_1")
		if !errors.Is(err, account.ErrInvalidAccountTransition) {
			t.Fatalf("expected ErrInvalidAccountTransition, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})
}

func TestAccountUsecase_SuspendAccount(t *testing.T) {
	t.Run("suspends an active account", func(t *testing.T) {
		repo := newFakeAccountRepo()
		repo.accounts["acc_1"] = &account.Account{AccountID: "acc_1", TenantID: "tn_1", AccountStatus: account.StatusActive, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		err := uc.SuspendAccount(context.Background(), "tn_1", "acc_1", "fraud suspected", "cau_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "acc_1")
		if stored.AccountStatus != account.StatusSuspended {
			t.Errorf("expected status %s, got %s", account.StatusSuspended, stored.AccountStatus)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "customer.account.suspended.v1" {
			t.Errorf("expected customer.account.suspended.v1 outbox event")
		}
	})

	t.Run("cannot suspend an account that is not active", func(t *testing.T) {
		repo := newFakeAccountRepo()
		repo.accounts["acc_1"] = &account.Account{AccountID: "acc_1", TenantID: "tn_1", AccountStatus: account.StatusCreated, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		err := uc.SuspendAccount(context.Background(), "tn_1", "acc_1", "fraud suspected", "cau_1", "user_1")
		if !errors.Is(err, account.ErrInvalidAccountTransition) {
			t.Fatalf("expected ErrInvalidAccountTransition, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})

	t.Run("errors when account does not exist", func(t *testing.T) {
		repo := newFakeAccountRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		err := uc.SuspendAccount(context.Background(), "tn_1", "does_not_exist", "reason", "cau_1", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing account")
		}
	})
}

func TestAccountUsecase_CloseAccount(t *testing.T) {
	t.Run("closes an active account", func(t *testing.T) {
		repo := newFakeAccountRepo()
		repo.accounts["acc_1"] = &account.Account{AccountID: "acc_1", TenantID: "tn_1", AccountStatus: account.StatusActive, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		err := uc.CloseAccount(context.Background(), "tn_1", "acc_1", "customer request", "ev_1", "cau_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "acc_1")
		if stored.AccountStatus != account.StatusClosed {
			t.Errorf("expected status %s, got %s", account.StatusClosed, stored.AccountStatus)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "customer.account.closed.v1" {
			t.Errorf("expected customer.account.closed.v1 outbox event")
		}
	})

	t.Run("cannot close an already closed account", func(t *testing.T) {
		repo := newFakeAccountRepo()
		repo.accounts["acc_1"] = &account.Account{AccountID: "acc_1", TenantID: "tn_1", AccountStatus: account.StatusClosed, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		err := uc.CloseAccount(context.Background(), "tn_1", "acc_1", "customer request", "ev_1", "cau_1", "user_1")
		if !errors.Is(err, account.ErrInvalidAccountTransition) {
			t.Fatalf("expected ErrInvalidAccountTransition, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})

	t.Run("errors when account does not exist", func(t *testing.T) {
		repo := newFakeAccountRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		err := uc.CloseAccount(context.Background(), "tn_1", "does_not_exist", "reason", "ev_1", "cau_1", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing account")
		}
	})
}

func TestAccountUsecase_SetCreditLimit(t *testing.T) {
	t.Run("sets credit limit on an active account", func(t *testing.T) {
		repo := newFakeAccountRepo()
		repo.accounts["acc_1"] = &account.Account{AccountID: "acc_1", TenantID: "tn_1", AccountStatus: account.StatusActive, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		err := uc.SetCreditLimit(context.Background(), "tn_1", "acc_1", 500000, "USD", "cau_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "acc_1")
		if stored.CreditLimitMinorUnits != 500000 {
			t.Errorf("expected 500000 minor units, got %d", stored.CreditLimitMinorUnits)
		}
		if !stored.HasCreditLimit {
			t.Errorf("expected HasCreditLimit true")
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "customer.account.credit_limit_updated.v1" {
			t.Errorf("expected customer.account.credit_limit_updated.v1 outbox event")
		}
	})

	t.Run("missing currency code is rejected and not persisted", func(t *testing.T) {
		repo := newFakeAccountRepo()
		repo.accounts["acc_1"] = &account.Account{AccountID: "acc_1", TenantID: "tn_1", AccountStatus: account.StatusActive, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		err := uc.SetCreditLimit(context.Background(), "tn_1", "acc_1", 500000, "", "cau_1", "user_1")
		if !errors.Is(err, account.ErrMissingCurrencyCode) {
			t.Fatalf("expected ErrMissingCurrencyCode, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on validation failure")
		}
	})

	t.Run("errors when account does not exist", func(t *testing.T) {
		repo := newFakeAccountRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAccountUsecase(repo, outboxRepo, &fakeTxManager{}, nil, nil, fakeLocks(false))

		err := uc.SetCreditLimit(context.Background(), "tn_1", "does_not_exist", 500000, "USD", "cau_1", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing account")
		}
	})
}

func TestAccountUsecase_GetAccount(t *testing.T) {
	t.Run("returns persisted account", func(t *testing.T) {
		repo := newFakeAccountRepo()
		repo.accounts["acc_1"] = &account.Account{AccountID: "acc_1", TenantID: "tn_1", AccountStatus: account.StatusActive}
		uc := NewAccountUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, nil, nil, fakeLocks(false))

		got, err := uc.GetAccount(context.Background(), "tn_1", "acc_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.AccountID != "acc_1" {
			t.Errorf("expected acc_1, got %s", got.AccountID)
		}
	})

	t.Run("errors when account does not exist", func(t *testing.T) {
		repo := newFakeAccountRepo()
		uc := NewAccountUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, nil, nil, fakeLocks(false))

		_, err := uc.GetAccount(context.Background(), "tn_1", "does_not_exist")
		if err == nil {
			t.Fatalf("expected error for missing account")
		}
	})
}

func TestAccountUsecase_ListByCustomer(t *testing.T) {
	t.Run("lists accounts for customer", func(t *testing.T) {
		repo := newFakeAccountRepo()
		repo.accounts["acc_1"] = &account.Account{AccountID: "acc_1", TenantID: "tn_1", CustomerID: "cust_1"}
		repo.accounts["acc_2"] = &account.Account{AccountID: "acc_2", TenantID: "tn_1", CustomerID: "cust_2"}
		uc := NewAccountUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, nil, nil, fakeLocks(false))

		got, err := uc.ListByCustomer(context.Background(), "tn_1", "cust_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 account, got %d", len(got))
		}
	})

	t.Run("repository failure propagates", func(t *testing.T) {
		repo := newFakeAccountRepo()
		repo.listErr = errors.New("db unavailable")
		uc := NewAccountUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, nil, nil, fakeLocks(false))

		_, err := uc.ListByCustomer(context.Background(), "tn_1", "cust_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
	})
}

// 47 CFR 64.6402(k): closing an account cancels its lines, so a locked account
// stays open, and so does one whose lock cannot be read.
func TestUnitALockedAccountIsNotClosed(t *testing.T) {
	for name, c := range map[string]struct {
		locks AccountLocks
		want  error
	}{"locked": {fakeLocks(true), ErrAccountLocked}, "lock unreadable": {brokenLocks{}, nil}} {
		repo, ob := newFakeAccountRepo(), &fakeOutboxRepo{}
		repo.accounts["acc_1"] = &account.Account{AccountID: "acc_1", TenantID: "tn_1", AccountStatus: account.StatusActive}
		uc := NewAccountUsecase(repo, ob, &fakeTxManager{}, nil, nil, c.locks)
		err := uc.CloseAccount(context.Background(), "tn_1", "acc_1", "customer request", "", "cau_1", "user_1")
		if err == nil || (c.want != nil && !errors.Is(err, c.want)) {
			t.Errorf("%s: %v", name, err)
		}
		if repo.updateCalls != 0 || len(ob.messages) != 0 || repo.accounts["acc_1"].AccountStatus != account.StatusActive {
			t.Errorf("%s: the account was changed", name)
		}
		if err := uc.SuspendAccount(context.Background(), "tn_1", "acc_1", "non-payment", "cau_1", "user_1"); err != nil {
			t.Errorf("%s: the lock covers cancellation only: %v", name, err)
		}
	}
}
