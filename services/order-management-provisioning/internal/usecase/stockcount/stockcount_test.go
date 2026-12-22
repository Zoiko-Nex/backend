package stockcount

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/order-management-provisioning/internal/domain/outbox"
	dom "zoikonex/order-management-provisioning/internal/domain/stockcount"
)

// fakeRepo keeps counts in memory, scoped by tenant and brand.
type fakeRepo struct {
	counts    []*dom.Count
	calls     int
	raceWith  *dom.Count // stored "by another request" when Reconcile runs
	reconcile func(c *dom.Count, lines []dom.Line) error
}

func (f *fakeRepo) find(tenant, brand string, match func(*dom.Count) bool) *dom.Count {
	for _, c := range f.counts {
		if c.TenantID == tenant && c.BrandID == brand && match(c) {
			cp := *c
			return &cp
		}
	}
	return nil
}

func (f *fakeRepo) Reconcile(_ context.Context, c *dom.Count, lines []dom.Line) error {
	f.calls++
	if f.raceWith != nil {
		f.counts = append(f.counts, f.raceWith)
		return dom.ErrReferenceConflict
	}
	if f.reconcile != nil {
		if err := f.reconcile(c, lines); err != nil {
			return err
		}
	}
	c.CountID = uuid.NewString()
	f.counts = append(f.counts, c)
	return nil
}
func (f *fakeRepo) GetByID(_ context.Context, t, b, id string) (*dom.Count, error) {
	f.calls++
	return f.find(t, b, func(c *dom.Count) bool { return c.CountID == id }), nil
}
func (f *fakeRepo) GetByReference(_ context.Context, t, b, ref string) (*dom.Count, error) {
	f.calls++
	return f.find(t, b, func(c *dom.Count) bool { return c.CountReference == ref }), nil
}
func (f *fakeRepo) List(context.Context, string, string, string, int, int) ([]dom.Count, error) {
	f.calls++
	return nil, nil
}
func (f *fakeRepo) Lines(context.Context, string, string, string, string, int, int) ([]dom.Line, error) {
	f.calls++
	return nil, nil
}
func (f *fakeRepo) Findings(context.Context, string, string, string, string, string, int, int) ([]dom.Finding, error) {
	f.calls++
	return nil, nil
}

type fakeTx struct{}

func (fakeTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type fakeOutbox struct{ msgs []*outbox.Outbox }

func (o *fakeOutbox) Create(_ context.Context, m *outbox.Outbox) error {
	o.msgs = append(o.msgs, m)
	return nil
}

const (
	tenant = "11111111-1111-4111-8111-111111111111"
	brand  = "22222222-2222-4222-8222-222222222222"
	iccidA = "89012401980000000001" // synthetic
	iccidB = "89012401980000000002"
)

var fixedNow = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

func newTestUC() (*Usecase, *fakeRepo, *fakeOutbox) {
	r, o := &fakeRepo{}, &fakeOutbox{}
	return New(Deps{Repo: r, Outbox: o, Tx: fakeTx{}, Now: func() time.Time { return fixedNow }}), r, o
}

func sub(ids ...string) dom.Submission {
	return dom.Submission{CountReference: "count-1", LocationCode: "wh-a", CountedBy: "counter",
		CountedAt: fixedNow.Add(-time.Hour), DeclaredTotal: len(ids), ICCIDs: ids}
}

// Without a brand nothing is read or written, on every operation.
func TestStockCountNeedsABrand(t *testing.T) {
	u, r, o := newTestUC()
	ctx := context.Background()
	id := uuid.NewString()
	for _, b := range []string{"", "00000000-0000-0000-0000-000000000000", "brand-a"} {
		if _, _, err := u.Submit(ctx, tenant, b, "ops", sub(iccidA)); !errors.Is(err, dom.ErrBrandRequired) {
			t.Errorf("Submit %q: %v", b, err)
		}
		if _, err := u.Get(ctx, tenant, b, id); !errors.Is(err, dom.ErrBrandRequired) {
			t.Errorf("Get %q: %v", b, err)
		}
		if _, err := u.List(ctx, tenant, b, "", 0, 0); !errors.Is(err, dom.ErrBrandRequired) {
			t.Errorf("List %q: %v", b, err)
		}
		if _, err := u.Lines(ctx, tenant, b, id, "", 0, 0); !errors.Is(err, dom.ErrBrandRequired) {
			t.Errorf("Lines %q: %v", b, err)
		}
		if _, err := u.Findings(ctx, tenant, b, id, "", "", 0, 0); !errors.Is(err, dom.ErrBrandRequired) {
			t.Errorf("Findings %q: %v", b, err)
		}
		if _, err := u.Lines(ctx, tenant, b, id, "BOGUS", 0, 0); !errors.Is(err, dom.ErrBrandRequired) {
			t.Errorf("Lines with a bad filter %q: %v", b, err)
		}
	}
	if r.calls != 0 || len(o.msgs) != 0 {
		t.Fatalf("%d repository calls, %d events without a brand", r.calls, len(o.msgs))
	}
}

func TestStockCountSubmitClassifiesAndPublishes(t *testing.T) {
	u, r, o := newTestUC()
	var got []dom.Line
	r.reconcile = func(c *dom.Count, lines []dom.Line) error {
		got = lines
		if c.LocationCode != "WH-A" || c.ReconciledAt != fixedNow || c.PayloadSHA256 == "" || c.CreatedBy != "ops" {
			t.Errorf("count %+v", c)
		}
		return nil
	}
	c, replay, err := u.Submit(context.Background(), tenant, brand, "ops", sub(iccidA, "8901 2401 9800 0000 0001", "bad"))
	if err != nil || replay {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Outcome != dom.LineValid || got[1].Outcome != dom.LineDuplicate || got[2].Outcome != dom.LineInvalid {
		t.Fatalf("lines %+v", got)
	}
	if len(o.msgs) != 1 || o.msgs[0].EventType != EventReconciled || o.msgs[0].AggregateID != c.CountID {
		t.Fatalf("events %+v", o.msgs)
	}
	if strings.Contains(o.msgs[0].PayloadJSON, iccidA) || strings.Contains(o.msgs[0].PayloadJSON, "8901 2401") {
		t.Fatalf("the event carries an ICCID: %s", o.msgs[0].PayloadJSON)
	}
}

func TestStockCountValidationWritesNothing(t *testing.T) {
	u, r, _ := newTestUC()
	s := sub(iccidA, iccidB)
	s.DeclaredTotal = 3
	if _, _, err := u.Submit(context.Background(), tenant, brand, "ops", s); !errors.Is(err, dom.ErrControlTotal) {
		t.Fatalf("%v", err)
	}
	s = sub(iccidA)
	s.CountedAt = fixedNow.Add(time.Minute)
	if _, _, err := u.Submit(context.Background(), tenant, brand, "ops", s); !errors.Is(err, dom.ErrInvalidCount) {
		t.Fatalf("future count: %v", err)
	}
	if r.calls != 0 {
		t.Fatalf("%d repository calls for an invalid count", r.calls)
	}
}

func TestStockCountReplayAndConflict(t *testing.T) {
	u, r, o := newTestUC()
	ctx := context.Background()
	first, _, err := u.Submit(ctx, tenant, brand, "ops", sub(iccidA, iccidB))
	if err != nil {
		t.Fatal(err)
	}
	again, replay, err := u.Submit(ctx, tenant, brand, "other-actor", sub(iccidA, iccidB))
	if err != nil || !replay || again.CountID != first.CountID {
		t.Fatalf("replay %+v %v %v", again, replay, err)
	}
	if _, _, err := u.Submit(ctx, tenant, brand, "ops", sub(iccidB, iccidA)); !errors.Is(err, dom.ErrReferenceConflict) {
		t.Fatalf("other payload: %v", err)
	}
	// The same reference in another brand is another count.
	other := "33333333-3333-4333-8333-333333333333"
	if c, replay, err := u.Submit(ctx, tenant, other, "ops", sub(iccidB, iccidA)); err != nil || replay || c.CountID == first.CountID {
		t.Fatalf("other brand %+v %v %v", c, replay, err)
	}
	if len(o.msgs) != 2 || len(r.counts) != 2 {
		t.Fatalf("%d events, %d counts", len(o.msgs), len(r.counts))
	}
}

// A concurrent request that stored the reference first: the same payload is
// a replay, another payload a conflict.
func TestStockCountLostRace(t *testing.T) {
	for name, c := range map[string]struct {
		winner dom.Submission
		want   error
	}{"same payload": {sub(iccidA), nil}, "other payload": {sub(iccidB), dom.ErrReferenceConflict}} {
		u, r, o := newTestUC()
		w := c.winner
		_ = w.Validate(fixedNow)
		r.raceWith = dom.NewCount(tenant, brand, "x", &w, fixedNow)
		r.raceWith.CountID = uuid.NewString()
		got, replay, err := u.Submit(context.Background(), tenant, brand, "ops", sub(iccidA))
		if !errors.Is(err, c.want) {
			t.Fatalf("%s: %v", name, err)
		}
		if c.want == nil && (!replay || got.CountID != r.raceWith.CountID) {
			t.Fatalf("%s: %+v %v", name, got, replay)
		}
		if len(o.msgs) != 0 {
			t.Fatalf("%s: the losing request published an event", name)
		}
	}
}

func TestStockCountReadsAreNotFoundOutsideTheBrand(t *testing.T) {
	u, _, _ := newTestUC()
	ctx := context.Background()
	c, _, err := u.Submit(ctx, tenant, brand, "ops", sub(iccidA))
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range [][2]string{{tenant, "33333333-3333-4333-8333-333333333333"}, {"44444444-4444-4444-8444-444444444444", brand}} {
		if _, err := u.Get(ctx, scope[0], scope[1], c.CountID); !errors.Is(err, dom.ErrNotFound) {
			t.Errorf("Get %v: %v", scope, err)
		}
		if _, err := u.Lines(ctx, scope[0], scope[1], c.CountID, "", 0, 0); !errors.Is(err, dom.ErrNotFound) {
			t.Errorf("Lines %v: %v", scope, err)
		}
		if _, err := u.Findings(ctx, scope[0], scope[1], c.CountID, "", "", 0, 0); !errors.Is(err, dom.ErrNotFound) {
			t.Errorf("Findings %v: %v", scope, err)
		}
	}
	if _, err := u.Get(ctx, tenant, brand, "not-a-uuid"); !errors.Is(err, dom.ErrNotFound) {
		t.Errorf("malformed id: %v", err)
	}
	if _, err := u.Findings(ctx, tenant, brand, c.CountID, "SOLD", "", 0, 0); !errors.Is(err, dom.ErrInvalidFilter) {
		t.Errorf("unknown category: %v", err)
	}
	if _, err := u.List(ctx, tenant, brand, "LAGER-Ö", 0, 0); !errors.Is(err, dom.ErrInvalidFilter) {
		t.Errorf("bad location filter: %v", err)
	}
}
