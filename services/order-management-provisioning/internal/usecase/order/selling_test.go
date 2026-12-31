package order

import (
	"context"
	"errors"
	"testing"

	"zoikonex/order-management-provisioning/internal/brandselling"
	"zoikonex/order-management-provisioning/internal/domain/order"
)

type refuseSelling struct{ err error }

func (r refuseSelling) CheckSelling(context.Context, string, string) error { return r.err }

func TestABrandThatWaitsForItsSetupOnlyStopsNewSales(t *testing.T) {
	for orderType, stopped := range map[string]bool{
		order.TypeNewService: true, order.TypeAddOn: true, order.TypeUpgrade: true, order.TypePortIn: true, order.TypeESIMActivation: true,
		order.TypeDowngrade: false, order.TypeCancellation: false, order.TypePortOut: false, order.TypeSIMReplacement: false, order.TypeRenewal: false,
	} {
		for _, refusal := range []error{brandselling.ErrSetupIncomplete, brandselling.ErrUnavailable, nil} {
			repo, events := newFakeOrderRepo(), &fakeOutboxRepo{}
			uc := WithSellingCheck(NewOrderUsecase(repo, newFakeOrderItemRepo(), events, &fakeTxManager{}, validOwnership()), refuseSelling{refusal})
			_, err := uc.CreateOrder(context.Background(), "ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
				orderType, "cat_v1", "pol_v1", "US", "US", "USD", "cor_1", "trace_1")
			if stopped && refusal != nil {
				if !errors.Is(err, refusal) || len(repo.orders) != 0 || len(events.messages) != 0 {
					t.Errorf("%s was not refused cleanly: %v", orderType, err)
				}
			} else if err != nil {
				t.Errorf("%s was refused: %v", orderType, err)
			}
		}
	}
}
