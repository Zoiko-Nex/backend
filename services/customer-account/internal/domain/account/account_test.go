package account

import (
	"errors"
	"testing"
)

func validOpenArgs() (id, customerID, tenantID, brandID, accountNumber, accountType, currencyCode, parentAccountID, region, jurisdiction, causationID, correlationID, traceID, sourceSystem, createdBy string, creditLimitMinorUnits int64, creditLimitCurrencyCode string, hasCredit bool) {
	return "acc_1", "cust_1", "tn_1", "brand_1", "ACC-0001", TypeRetail, "USD", "",
		"us-east", "US", "cau_1", "cor_1", "trace_1", "customer-account", "user_1",
		0, "", false
}

func TestAccount_Open(t *testing.T) {
	t.Run("opens a valid account in CREATED state", func(t *testing.T) {
		a := &Account{}
		event, err := a.Open(validOpenArgs())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if a.AccountStatus != StatusCreated {
			t.Errorf("expected status %s, got %s", StatusCreated, a.AccountStatus)
		}
		if a.Version != 1 {
			t.Errorf("expected version 1, got %d", a.Version)
		}
		if event.EventType != "customer.account.opened.v1" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("rejects missing account number", func(t *testing.T) {
		a := &Account{}
		_, err := a.Open("acc_1", "cust_1", "tn_1", "brand_1", "", TypeRetail, "USD", "",
			"us-east", "US", "cau_1", "cor_1", "trace_1", "customer-account", "user_1",
			0, "", false)
		if !errors.Is(err, ErrMissingAccountNumber) {
			t.Fatalf("expected ErrMissingAccountNumber, got %v", err)
		}
	})

	t.Run("rejects invalid account type", func(t *testing.T) {
		a := &Account{}
		_, err := a.Open("acc_1", "cust_1", "tn_1", "brand_1", "ACC-0001", "NOT_A_TYPE", "USD", "",
			"us-east", "US", "cau_1", "cor_1", "trace_1", "customer-account", "user_1",
			0, "", false)
		if !errors.Is(err, ErrInvalidAccountType) {
			t.Fatalf("expected ErrInvalidAccountType, got %v", err)
		}
	})

	t.Run("rejects credit limit without currency code", func(t *testing.T) {
		a := &Account{}
		_, err := a.Open("acc_1", "cust_1", "tn_1", "brand_1", "ACC-0001", TypeRetail, "USD", "",
			"us-east", "US", "cau_1", "cor_1", "trace_1", "customer-account", "user_1",
			100000, "", true)
		if !errors.Is(err, ErrMissingCurrencyCode) {
			t.Fatalf("expected ErrMissingCurrencyCode, got %v", err)
		}
	})
}

func TestAccount_StateTransitions(t *testing.T) {
	tests := []struct {
		name    string
		from    string
		action  func(a *Account) (*AccountEvent, error)
		wantTo  string
		wantErr bool
	}{
		{"activate from created", StatusCreated, func(a *Account) (*AccountEvent, error) { return a.Activate("c", "u") }, StatusActive, false},
		{"activate from suspended succeeds (same target as reactivate)", StatusSuspended, func(a *Account) (*AccountEvent, error) { return a.Activate("c", "u") }, StatusActive, false},
		{"activate from closed fails (terminal)", StatusClosed, func(a *Account) (*AccountEvent, error) { return a.Activate("c", "u") }, "", true},
		{"suspend from active", StatusActive, func(a *Account) (*AccountEvent, error) { return a.Suspend("reason", "c", "u") }, StatusSuspended, false},
		{"suspend from created fails", StatusCreated, func(a *Account) (*AccountEvent, error) { return a.Suspend("reason", "c", "u") }, "", true},
		{"reactivate from suspended", StatusSuspended, func(a *Account) (*AccountEvent, error) { return a.Reactivate("c", "u") }, StatusActive, false},
		{"reactivate from active fails", StatusActive, func(a *Account) (*AccountEvent, error) { return a.Reactivate("c", "u") }, "", true},
		{"close from active", StatusActive, func(a *Account) (*AccountEvent, error) { return a.Close("reason", "c", "ev_1", "u") }, StatusClosed, false},
		{"close from closed fails (terminal)", StatusClosed, func(a *Account) (*AccountEvent, error) { return a.Close("reason", "c", "ev_1", "u") }, "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &Account{AccountStatus: tt.from, Version: 1}
			event, err := tt.action(a)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if !errors.Is(err, ErrInvalidAccountTransition) {
					t.Errorf("expected ErrInvalidAccountTransition, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if a.AccountStatus != tt.wantTo {
				t.Errorf("expected status %s, got %s", tt.wantTo, a.AccountStatus)
			}
			if event == nil {
				t.Errorf("expected non-nil event")
			}
		})
	}
}

func TestAccount_SetCreditLimit(t *testing.T) {
	t.Run("sets credit limit with currency", func(t *testing.T) {
		a := &Account{AccountStatus: StatusActive, Version: 1}
		event, err := a.SetCreditLimit(500000, "USD", "c", "u")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if a.CreditLimitMinorUnits != 500000 {
			t.Errorf("expected 500000 minor units, got %d", a.CreditLimitMinorUnits)
		}
		if !a.HasCreditLimit {
			t.Errorf("expected HasCreditLimit true")
		}
		if event.EventType != "customer.account.credit_limit_updated.v1" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("rejects missing currency code", func(t *testing.T) {
		a := &Account{AccountStatus: StatusActive, Version: 1}
		_, err := a.SetCreditLimit(500000, "", "c", "u")
		if !errors.Is(err, ErrMissingCurrencyCode) {
			t.Fatalf("expected ErrMissingCurrencyCode, got %v", err)
		}
	})

	t.Run("zero minor units clears HasCreditLimit", func(t *testing.T) {
		a := &Account{AccountStatus: StatusActive, Version: 1, HasCreditLimit: true, CreditLimitMinorUnits: 1000}
		_, err := a.SetCreditLimit(0, "USD", "c", "u")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if a.HasCreditLimit {
			t.Errorf("expected HasCreditLimit false when minor units is 0")
		}
	})
}
