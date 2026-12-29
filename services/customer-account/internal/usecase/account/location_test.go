package account

import (
	"context"
	"errors"
	"testing"

	"zoikonex/customer-account/internal/domain/customer"
	"zoikonex/customer-account/internal/domain/party"
)

type stubCustomers map[string]*customer.Customer

func (s stubCustomers) GetByID(_ context.Context, tenantID, id string) (*customer.Customer, error) {
	c := s[id]
	if c == nil || c.TenantID != tenantID {
		return nil, nil
	}
	return c, nil
}

type stubParties map[string]*party.Party

func (s stubParties) GetByID(_ context.Context, tenantID, id string) (*party.Party, error) {
	p := s[id]
	if p == nil || p.TenantID != tenantID {
		return nil, nil
	}
	return p, nil
}

func TestCreateAccountInheritsHolderLocation(t *testing.T) {
	customers := stubCustomers{
		"cust_1": {CustomerID: "cust_1", TenantID: "tn_1", PartyID: "pty_gb", DataResidencyRegion: "us-east-1"},
		"cust_2": {CustomerID: "cust_2", TenantID: "tn_1", PartyID: "pty_none", DataResidencyRegion: "us-east-1"},
		"cust_3": {CustomerID: "cust_3", TenantID: "tn_1", PartyID: "pty_none", JurisdictionCode: "us-ca", DataResidencyRegion: "us-east-1"},
	}
	parties := stubParties{
		"pty_gb":   {PartyID: "pty_gb", TenantID: "tn_1", JurisdictionCode: "GB", DataResidencyRegion: "eu-west-2"},
		"pty_none": {PartyID: "pty_none", TenantID: "tn_1"},
	}
	create := func(customerID, jurisdiction, region string) (string, string, error) {
		in := validCreateInput()
		in.CustomerID, in.JurisdictionCode, in.DataResidencyRegion = customerID, jurisdiction, region
		uc := NewAccountUsecase(newFakeAccountRepo(), &fakeOutboxRepo{}, &fakeTxManager{}, customers, parties, fakeLocks(false))
		a, err := uc.CreateAccount(context.Background(), in)
		if err != nil {
			return "", "", err
		}
		return a.JurisdictionCode, a.DataResidencyRegion, nil
	}

	t.Run("party jurisdiction and region are inherited", func(t *testing.T) {
		j, r, err := create("cust_1", "", "")
		if err != nil || j != "GB" || r != "eu-west-2" {
			t.Fatalf("got %q %q %v, want GB eu-west-2", j, r, err)
		}
	})
	t.Run("explicit values win", func(t *testing.T) {
		j, r, err := create("cust_1", " fr ", "eu-west-3")
		if err != nil || j != "FR" || r != "eu-west-3" {
			t.Fatalf("got %q %q %v, want FR eu-west-3", j, r, err)
		}
	})
	t.Run("customer jurisdiction is used when the party has none", func(t *testing.T) {
		j, _, err := create("cust_3", "", "")
		if err != nil || j != "US-CA" {
			t.Fatalf("got %q %v, want US-CA", j, err)
		}
	})
	t.Run("no jurisdiction anywhere is refused", func(t *testing.T) {
		if _, _, err := create("cust_2", "", ""); !errors.Is(err, ErrJurisdictionRequired) {
			t.Fatalf("err = %v, want ErrJurisdictionRequired", err)
		}
	})
	t.Run("unknown customer is refused", func(t *testing.T) {
		if _, _, err := create("cust_missing", "", ""); !errors.Is(err, ErrCustomerNotFound) {
			t.Fatalf("err = %v, want ErrCustomerNotFound", err)
		}
	})
}
