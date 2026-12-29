package provisioning

import (
	"context"
	"errors"
	"testing"

	"zoikonex/order-management-provisioning/internal/catalogue"
)

// Issue #226: a provisioning record naming a product is created only when the
// catalogue says the product is sellable. Synthetic identifiers only.

type fakeCatalogue struct {
	sellable, unsellable map[string]bool // tenant|product
	down                 bool
	asked                int
}

func (f *fakeCatalogue) CheckSellable(_ context.Context, tenantID, productID string) error {
	f.asked++
	switch {
	case f.down:
		return catalogue.ErrSellabilityUnavailable
	case f.sellable[tenantID+"|"+productID]:
		return nil
	case f.unsellable[tenantID+"|"+productID]:
		return catalogue.ErrNotSellable
	}
	return catalogue.ErrNotInCatalogue
}

func TestCreateProvisioningRecordSellabilityGate(t *testing.T) {
	cat := &fakeCatalogue{
		sellable:   map[string]bool{"tn_1|prod_ok": true},
		unsellable: map[string]bool{"tn_1|prod_voice_boost": true},
	}
	cases := []struct {
		name    string
		checker catalogue.SellabilityChecker
		tenant  string
		product string
		want    error
	}{
		{"sellable product", cat, "tn_1", "prod_ok", nil},
		{"unmapped product", cat, "tn_1", "prod_voice_boost", catalogue.ErrNotSellable},
		{"manual DXT0001", cat, "tn_1", "DXT0001", catalogue.ErrNotInCatalogue},
		{"manual dxt0002", cat, "tn_1", "dxt0002", catalogue.ErrNotInCatalogue},
		{"another tenant's product", cat, "tn_2", "prod_ok", catalogue.ErrNotInCatalogue},
		{"catalogue down", &fakeCatalogue{down: true}, "tn_1", "prod_ok", catalogue.ErrSellabilityUnavailable},
		{"no checker configured", nil, "tn_1", "prod_ok", catalogue.ErrSellabilityUnavailable},
		{"no product named", nil, "tn_1", "", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, ob := newFakeProvisioningRepo(), &fakeOutboxRepo{}
			uc := NewProvisioningUsecase(repo, newFakeSIMRepo(), ob, &fakeTxManager{},
				ordersOwnedBy(c.tenant, "ord_1"), &fakeSubscriberOwnershipLookup{})
			if c.checker != nil {
				uc = WithSellability(uc, c.checker)
			}
			_, err := uc.CreateProvisioningRecord(context.Background(), "prov_1", "ord_1", c.tenant, "brand_1",
				"cust_1", "acc_1", "sub", c.product, "", "MOBILE_VOICE", "GB", "cor", "trace")
			if c.want == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if len(repo.records) != 1 {
					t.Fatal("record not written")
				}
				return
			}
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if len(repo.records) != 0 || len(ob.messages) != 0 {
				t.Fatal("a refused record must write nothing")
			}
		})
	}
}

// The route-selecting entry point used by POST /v1/provisioning is gated too.
func TestCreateProvisioningRecordWithRouteIsGated(t *testing.T) {
	cat := &fakeCatalogue{unsellable: map[string]bool{"tn_1|prod_voice_boost": true}}
	repo := newFakeProvisioningRepo()
	uc := WithSellability(NewProvisioningUsecase(repo, newFakeSIMRepo(), &fakeOutboxRepo{}, &fakeTxManager{},
		ordersOwnedBy("tn_1", "ord_1"), &fakeSubscriberOwnershipLookup{}), cat)
	_, err := uc.CreateProvisioningRecordWithRoute(context.Background(), "API", "SYN-SUPPLIER",
		"prov_1", "ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub", "prod_voice_boost", "", "MOBILE_VOICE", "GB", "", "")
	if !errors.Is(err, catalogue.ErrNotSellable) || len(repo.records) != 0 || cat.asked != 1 {
		t.Fatalf("err=%v records=%d asked=%d", err, len(repo.records), cat.asked)
	}
}
