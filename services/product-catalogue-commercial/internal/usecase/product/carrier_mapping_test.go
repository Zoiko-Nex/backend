package product

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"zoikonex/product-catalogue-commercial/internal/domain/outbox"
	"zoikonex/product-catalogue-commercial/internal/domain/product"
)

// Issue #226 usecase tests: tenant scoping, one transaction per change, the
// outbox event, and a database refusal leaving nothing behind. Synthetic data.

type fakeRepo struct {
	rows       map[string]*product.Product // tenant|id
	updateErr  error
	locked     []string
	updates    int
	storedFlag *bool // what the "database" computes for sellable; nil = agree with domain
}

func key(t, id string) string { return t + "|" + id }

func (f *fakeRepo) Create(context.Context, *product.Product) error { return nil }
func (f *fakeRepo) GetByID(_ context.Context, t, id string) (*product.Product, error) {
	return f.rows[key(t, id)], nil
}
func (f *fakeRepo) Update(context.Context, *product.Product) error { return nil }
func (f *fakeRepo) List(context.Context, string, string, string, int, int) ([]*product.Product, error) {
	return nil, nil
}
func (f *fakeRepo) GetByIDForUpdate(_ context.Context, t, id string) (*product.Product, error) {
	f.locked = append(f.locked, key(t, id))
	p := f.rows[key(t, id)]
	if p == nil {
		return nil, nil
	}
	cp := *p
	return &cp, nil
}
func (f *fakeRepo) UpdateCarrierMapping(_ context.Context, p *product.Product) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	f.updates++
	s := p.Mapping.Sellable()
	if f.storedFlag != nil {
		s = *f.storedFlag
	}
	p.Mapping.StoredSellable = &s
	cp := *p
	f.rows[key(p.TenantID, p.ProductID)] = &cp
	return nil
}

type fakeOutbox struct{ msgs []*outbox.Outbox }

func (f *fakeOutbox) Create(_ context.Context, m *outbox.Outbox) error {
	f.msgs = append(f.msgs, m)
	return nil
}
func (f *fakeOutbox) GetPending(context.Context, int) ([]outbox.Outbox, error) { return nil, nil }
func (f *fakeOutbox) MarkProcessed(context.Context, string) error              { return nil }

type fakeTx struct{ calls int }

func (f *fakeTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	f.calls++
	return fn(ctx)
}

func setup(t *testing.T) (CarrierMappingUsecase, *fakeRepo, *fakeOutbox, *fakeTx) {
	t.Helper()
	p := &product.Product{}
	if _, err := p.Create("prod-a", "tenant-a", "brand-a", "GB", "GB-ENG", "Synthetic add-on", "ADDON",
		"RECURRING", "FLAT", "GBP", "STANDARD", "cv", "pv", "", "", testNow); err != nil {
		t.Fatal(err)
	}
	repo := &fakeRepo{rows: map[string]*product.Product{key("tenant-a", "prod-a"): p}}
	ob, tx := &fakeOutbox{}, &fakeTx{}
	uc, ok := AsCarrierMappingUsecase(NewProductUsecase(repo, ob, tx))
	if !ok {
		t.Fatal("AsCarrierMappingUsecase failed")
	}
	return uc, repo, ob, tx
}

func TestUsecaseFullApprovalMakesSellable(t *testing.T) {
	uc, repo, ob, tx := setup(t)
	ctx := context.Background()
	steps := []func() (*product.Product, error){
		func() (*product.Product, error) {
			return uc.RecordCarrierMapping(ctx, "tenant-a", "prod-a", "DXT0002", "SYN-C-1", "SYN-B-1")
		},
		func() (*product.Product, error) {
			return uc.RecordCarrierProof(ctx, "tenant-a", "prod-a", "u1", "proof-1")
		},
		func() (*product.Product, error) { return uc.VerifyCarrierMapping(ctx, "tenant-a", "prod-a", "u1") },
		func() (*product.Product, error) {
			return uc.RecordEndToEndTest(ctx, "tenant-a", "prod-a", "u1", "PASSED", "e2e-1")
		},
	}
	for i, s := range steps {
		p, err := s()
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if p.Mapping.Sellable() {
			t.Fatalf("step %d: sellable before commercial approval", i)
		}
	}
	p, err := uc.RecordCommercialApproval(ctx, "tenant-a", "prod-a", "u1", "appr-1")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Mapping.Sellable() {
		t.Fatalf("must be sellable, missing %v", p.Mapping.MissingConditions())
	}
	if tx.calls != 5 || repo.updates != 5 || len(ob.msgs) != 5 {
		t.Fatalf("tx=%d updates=%d outbox=%d, want 5 each", tx.calls, repo.updates, len(ob.msgs))
	}
	var ev product.ProductEvent
	if err := json.Unmarshal([]byte(ob.msgs[4].PayloadJSON), &ev); err != nil {
		t.Fatal(err)
	}
	if ev.EventType != "ProductCommercialApprovalRecorded" || ev.Sellable == nil || !*ev.Sellable || ev.CarrierMappingState != product.MappingVerified {
		t.Fatalf("event = %+v", ev)
	}
}

func TestUsecaseCrossTenantIsNotFound(t *testing.T) {
	uc, repo, ob, _ := setup(t)
	ctx := context.Background()
	calls := []func() (*product.Product, error){
		func() (*product.Product, error) {
			return uc.RecordCarrierMapping(ctx, "tenant-b", "prod-a", "", "SYN-C-1", "SYN-B-1")
		},
		func() (*product.Product, error) {
			return uc.RecordCarrierProof(ctx, "tenant-b", "prod-a", "u1", "proof")
		},
		func() (*product.Product, error) { return uc.VerifyCarrierMapping(ctx, "tenant-b", "prod-a", "u1") },
		func() (*product.Product, error) {
			return uc.RecordEndToEndTest(ctx, "tenant-b", "prod-a", "u1", "PASSED", "e2e")
		},
		func() (*product.Product, error) {
			return uc.RecordCommercialApproval(ctx, "tenant-b", "prod-a", "u1", "a")
		},
		func() (*product.Product, error) {
			return uc.RecordCarrierMapping(ctx, "", "prod-a", "", "SYN-C-1", "SYN-B-1")
		},
	}
	for i, c := range calls {
		if _, err := c(); !errors.Is(err, ErrProductNotFound) {
			t.Errorf("call %d: err = %v, want ErrProductNotFound", i, err)
		}
	}
	for _, k := range repo.locked {
		if k != key("tenant-b", "prod-a") {
			t.Errorf("looked up %q: the caller's tenant must be used", k)
		}
	}
	if repo.updates != 0 || len(ob.msgs) != 0 {
		t.Fatal("a cross-tenant call must change nothing")
	}
}

func TestUsecaseDomainRefusalWritesNothing(t *testing.T) {
	uc, repo, ob, _ := setup(t)
	if _, err := uc.RecordCarrierMapping(context.Background(), "tenant-a", "prod-a", "", "DXT0001", "SYN-B-1"); !errors.Is(err, product.ErrBlockedManualReference) {
		t.Fatalf("err = %v", err)
	}
	if repo.updates != 0 || len(ob.msgs) != 0 {
		t.Fatal("a refused change must write nothing")
	}
}

func TestUsecaseDatabaseRefusalWritesNoEvent(t *testing.T) {
	uc, repo, ob, _ := setup(t)
	repo.updateErr = product.ErrMappingRejected
	if _, err := uc.RecordCarrierMapping(context.Background(), "tenant-a", "prod-a", "", "SYN-C-1", "SYN-B-1"); !errors.Is(err, product.ErrMappingRejected) {
		t.Fatalf("err = %v", err)
	}
	if len(ob.msgs) != 0 {
		t.Fatal("no event may be written when the database refuses the change")
	}
}

func TestUsecaseEventReportsDatabaseSellability(t *testing.T) {
	uc, repo, ob, _ := setup(t)
	ctx := context.Background()
	f := false
	repo.storedFlag = &f
	_, _ = uc.RecordCarrierMapping(ctx, "tenant-a", "prod-a", "", "SYN-C-1", "SYN-B-1")
	_, _ = uc.RecordCarrierProof(ctx, "tenant-a", "prod-a", "u1", "proof")
	_, _ = uc.VerifyCarrierMapping(ctx, "tenant-a", "prod-a", "u1")
	_, _ = uc.RecordEndToEndTest(ctx, "tenant-a", "prod-a", "u1", "PASSED", "e2e")
	p, err := uc.RecordCommercialApproval(ctx, "tenant-a", "prod-a", "u1", "a")
	if err != nil {
		t.Fatal(err)
	}
	if p.Mapping.Sellable() {
		t.Fatal("the database's sellable=false must win")
	}
	var ev product.ProductEvent
	_ = json.Unmarshal([]byte(ob.msgs[len(ob.msgs)-1].PayloadJSON), &ev)
	if ev.Sellable == nil || *ev.Sellable {
		t.Fatal("the event must report the database's sellable value")
	}
}

var testNow = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
