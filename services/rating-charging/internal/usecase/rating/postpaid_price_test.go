package rating

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/repository/catalogue"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/repository/customeraccount"
)

type fakeCatalogue struct {
	products map[string]*catalogue.Product
	rules    []catalogue.PriceRule
	err      error
}

func (f *fakeCatalogue) GetProduct(_ context.Context, id string) (*catalogue.Product, error) {
	if f.err != nil {
		return nil, f.err
	}
	if p, ok := f.products[id]; ok {
		return p, nil
	}
	if f.products == nil {
		return &catalogue.Product{ID: id, TaxCategory: "TELECOM_DATA"}, nil
	}
	return nil, catalogue.ErrProductNotFound
}

func (f *fakeCatalogue) ListPriceRules(_ context.Context, _ string) ([]catalogue.PriceRule, error) {
	return f.rules, f.err
}

// unitCatalogue prices UNITS at 1 minor unit each in USD, any jurisdiction.
func unitCatalogue() *fakeCatalogue {
	return &fakeCatalogue{rules: []catalogue.PriceRule{{
		ID: "rule-units", ChargeStructure: "USAGE_BASED", CurrencyCode: "USD", AmountMinorUnits: 1,
		UsageUnit: "UNITS", UsageUnitSize: 1, EffectiveFrom: time.Now().Add(-24 * time.Hour),
	}}}
}

// usAccounts reports every account as a US account stored in us-east-1.
type usAccounts struct{}

func (usAccounts) GetAccount(_ context.Context, id string) (*customeraccount.Account, error) {
	return &customeraccount.Account{ID: id, JurisdictionCode: "US", DataResidencyRegion: "us-east-1"}, nil
}

type stubAccounts struct {
	account *customeraccount.Account
	err     error
}

func (s stubAccounts) GetAccount(_ context.Context, _ string) (*customeraccount.Account, error) {
	return s.account, s.err
}

func postpaidInput() *RatePostpaidInput {
	return &RatePostpaidInput{
		TenantID: uuid.NewString(), BrandID: nilUUID, NormalisedUsageID: uuid.NewString(), RawRecordID: uuid.NewString(),
		SubscriberID: uuid.NewString(), AccountID: "acct-1", CustomerID: "cust-1", ProductID: "prod-1",
		CatalogVersionID: "cat_v1", CurrencyCode: "GBP", UsageType: "DATA",
		Quantity: "104857600", QuantityUnit: "BYTES", UsageOccurredAt: time.Now().UTC(),
		BillCycleID: uuid.NewString(), EvidenceID: "ev-1", CausationID: "c", CorrelationID: "c", TraceID: "t",
	}
}

// The charge is computed from the catalogue rule, taxed by the product's tax
// category, and recorded in the account's jurisdiction and region.
func TestRatePostpaidUsagePricesFromCatalogue(t *testing.T) {
	cat := &fakeCatalogue{
		products: map[string]*catalogue.Product{"prod-1": {ID: "prod-1", TaxCategory: "TELECOM_DATA"}},
		rules: []catalogue.PriceRule{{
			ID: "rule-gb", ChargeStructure: "USAGE_BASED", CurrencyCode: "GBP", JurisdictionCode: "GB",
			AmountMinorUnits: 250, UsageUnit: "BYTES", UsageUnitSize: 1048576, EffectiveFrom: time.Now().Add(-time.Hour),
		}},
	}
	gb := stubAccounts{account: &customeraccount.Account{ID: "acct-1", CustomerID: "cust-1", JurisdictionCode: "gb", DataResidencyRegion: "eu-west-2"}}
	repo := newFakeRatingRepository()
	u := &ratingUsecase{repo: repo, txManager: &fakeTxManager{repo: repo}, catalogue: cat, accounts: gb}

	rc, err := u.RatePostpaidUsage(context.Background(), postpaidInput())
	if err != nil {
		t.Fatal(err)
	}
	if rc.AmountMinorUnits != 25000 {
		t.Errorf("amount = %d, want 25000 (100 MiB at 250/MiB)", rc.AmountMinorUnits)
	}
	if rc.JurisdictionCode != "GB" || rc.DataResidencyRegion != "eu-west-2" {
		t.Errorf("location = %s / %s, want GB / eu-west-2", rc.JurisdictionCode, rc.DataResidencyRegion)
	}
	if rc.TaxCategory != "TELECOM_DATA" || rc.RatingRuleVersionID != "rule-gb" {
		t.Errorf("tax category %q, rule %q", rc.TaxCategory, rc.RatingRuleVersionID)
	}

	// Ids are UUIDs; a caller sending the customer id in upper case owns the
	// same account.
	in := postpaidInput()
	in.CustomerID = "CUST-1"
	if _, err := u.RatePostpaidUsage(context.Background(), in); err != nil {
		t.Fatalf("upper-case customer id refused: %v", err)
	}
}

func TestRatePostpaidUsageRefusals(t *testing.T) {
	gbRule := catalogue.PriceRule{ID: "r", ChargeStructure: "USAGE_BASED", CurrencyCode: "GBP", AmountMinorUnits: 250,
		UsageUnit: "BYTES", UsageUnitSize: 1048576, EffectiveFrom: time.Now().Add(-time.Hour)}
	okAccount := stubAccounts{account: &customeraccount.Account{ID: "acct-1", CustomerID: "cust-1", JurisdictionCode: "GB", DataResidencyRegion: "eu-west-2"}}
	for name, tc := range map[string]struct {
		cat      *fakeCatalogue
		accounts customeraccount.Client
		mutate   func(*RatePostpaidInput)
		want     error
	}{
		"no rule for currency":   {&fakeCatalogue{rules: []catalogue.PriceRule{gbRule}}, okAccount, func(in *RatePostpaidInput) { in.CurrencyCode = "EUR" }, ErrNoPriceRule},
		"unit mismatch":          {&fakeCatalogue{rules: []catalogue.PriceRule{gbRule}}, okAccount, func(in *RatePostpaidInput) { in.QuantityUnit = "SECONDS" }, ErrUnitMismatch},
		"product without tax":    {&fakeCatalogue{products: map[string]*catalogue.Product{"prod-1": {ID: "prod-1"}}, rules: []catalogue.PriceRule{gbRule}}, okAccount, nil, ErrUnpriceable},
		"unknown product":        {&fakeCatalogue{products: map[string]*catalogue.Product{}}, okAccount, nil, ErrNotFound},
		"catalogue down":         {&fakeCatalogue{err: catalogue.ErrLookupUnavailable}, okAccount, nil, ErrLookupUnavailable},
		"account without region": {&fakeCatalogue{rules: []catalogue.PriceRule{gbRule}}, stubAccounts{account: &customeraccount.Account{ID: "acct-1", JurisdictionCode: "GB"}}, nil, ErrUnpriceable},
		"other customer account": {&fakeCatalogue{rules: []catalogue.PriceRule{gbRule}}, stubAccounts{account: &customeraccount.Account{ID: "acct-1", CustomerID: "cust-9", JurisdictionCode: "GB", DataResidencyRegion: "eu-west-2"}}, nil, ErrNotFound},
		"unknown account":        {&fakeCatalogue{rules: []catalogue.PriceRule{gbRule}}, stubAccounts{err: customeraccount.ErrAccountNotFound}, nil, ErrNotFound},
		"no usage time":          {&fakeCatalogue{rules: []catalogue.PriceRule{gbRule}}, okAccount, func(in *RatePostpaidInput) { in.UsageOccurredAt = time.Time{} }, ErrMissingUsageTime},
		"account not readable":   {&fakeCatalogue{rules: []catalogue.PriceRule{gbRule}}, stubAccounts{err: customeraccount.ErrLookupForbidden}, nil, ErrLookupForbidden},
		"catalogue not readable": {&fakeCatalogue{err: catalogue.ErrLookupForbidden}, okAccount, nil, ErrLookupForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			repo := newFakeRatingRepository()
			u := &ratingUsecase{repo: repo, txManager: &fakeTxManager{repo: repo}, catalogue: tc.cat, accounts: tc.accounts}
			in := postpaidInput()
			if tc.mutate != nil {
				tc.mutate(in)
			}
			if _, err := u.RatePostpaidUsage(context.Background(), in); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}
