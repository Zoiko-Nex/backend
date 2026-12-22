package custody

import (
	"context"
	"errors"
	"testing"

	dom "zoikonex/order-management-provisioning/internal/domain/custody"
)

type repoSpy struct{ calls int }

func (r *repoSpy) GetForUpdate(context.Context, string, string, string) (*dom.SIM, error) {
	r.calls++
	return nil, nil
}
func (r *repoSpy) Apply(context.Context, string, *dom.SIM, *dom.Event) error { r.calls++; return nil }
func (r *repoSpy) History(context.Context, string, string, string) ([]dom.Event, error) {
	r.calls++
	return nil, nil
}

// Without a brand the usecase reads and changes nothing, whoever calls it.
func TestCustodyNeedsABrand(t *testing.T) {
	spy := &repoSpy{}
	u := New(spy, nil, nil)
	for _, brand := range []string{"", "00000000-0000-0000-0000-000000000000", "brand-a"} {
		if _, err := u.History(context.Background(), "11111111-1111-4111-8111-111111111111", brand, "8901240197000000001"); !errors.Is(err, dom.ErrBrandRequired) {
			t.Errorf("History brand %q: %v; want ErrBrandRequired", brand, err)
		}
		if _, err := u.Record(context.Background(), "11111111-1111-4111-8111-111111111111", brand, "count-1", "ops",
			[]Change{{ICCID: "8901240197000000001", CustodyState: "LOST", Reason: "x"}}); !errors.Is(err, dom.ErrBrandRequired) {
			t.Errorf("Record brand %q: %v; want ErrBrandRequired", brand, err)
		}
	}
	if spy.calls != 0 {
		t.Fatalf("repository called %d times without a brand", spy.calls)
	}
}
