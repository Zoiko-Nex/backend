package billing

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/customeraccount"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/tax"
)

type fakeAccounts struct {
	accounts map[string]*customeraccount.Account
	err      error
}

func (f *fakeAccounts) GetAccount(_ context.Context, id string) (*customeraccount.Account, error) {
	if f.err != nil {
		return nil, f.err
	}
	a, ok := f.accounts[id]
	if !ok {
		return nil, customeraccount.ErrAccountNotFound
	}
	return a, nil
}

// The invoice takes its jurisdiction and region from the account, never a
// fixed US / us-east-1, and anything it cannot establish is refused.
func TestCreateDraftInvoiceUsesAccountLocation(t *testing.T) {
	create := func(accounts customeraccount.Client, accountID, customerID string) (*billing.Invoice, error) {
		u := NewBillingUsecase(newFakeInvoiceRepository(), &fakeTxManager{}, tax.NewNoOpClient(), accounts)
		now := time.Now().UTC()
		due := now.AddDate(0, 0, 30)
		return u.CreateDraftInvoice(context.Background(), "tenant-1", "brand-1", "bc-1", accountID, customerID,
			"INV-1", "GBP", "ROUND_HALF_UP", &now, &due)
	}

	t.Run("account jurisdiction and region are used", func(t *testing.T) {
		inv, err := create(gbAccounts(), "acct-1", "cust-1")
		if err != nil {
			t.Fatal(err)
		}
		if inv.JurisdictionCode != "GB" || inv.DataResidencyRegion != "eu-west-2" {
			t.Fatalf("got %s / %s, want GB / eu-west-2", inv.JurisdictionCode, inv.DataResidencyRegion)
		}
	})

	noJurisdiction := &fakeAccounts{accounts: map[string]*customeraccount.Account{
		"acct-1": {ID: "acct-1", CustomerID: "cust-1", DataResidencyRegion: "us-east-1"},
	}}
	for name, tc := range map[string]struct {
		accounts            customeraccount.Client
		accountID, customer string
		want                error
	}{
		"customer id in upper case":    {gbAccounts(), "acct-1", "CUST-1", nil},
		"unknown account":              {gbAccounts(), "acct-404", "cust-1", billing.ErrAccountNotFound},
		"other customer's account":     {gbAccounts(), "acct-1", "cust-2", billing.ErrAccountCustomerMismatch},
		"account without jurisdiction": {noJurisdiction, "acct-1", "cust-1", billing.ErrAccountJurisdictionMissing},
		"customer-account down":        {&fakeAccounts{err: customeraccount.ErrLookupUnavailable}, "acct-1", "cust-1", billing.ErrAccountLookupUnavailable},
		"no client configured":         {nil, "acct-1", "cust-1", billing.ErrAccountLookupUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			var accounts customeraccount.Client
			if tc.accounts != nil {
				accounts = tc.accounts
			}
			if _, err := create(accounts, tc.accountID, tc.customer); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}
