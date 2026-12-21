package simimport

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"

	actdom "zoikonex/order-management-provisioning/internal/domain/activation"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	dom "zoikonex/order-management-provisioning/internal/domain/simimport"
	ucactivation "zoikonex/order-management-provisioning/internal/usecase/activation"
)

const tenant, brand = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"

type fakeRepo struct {
	batches map[string]*dom.Batch
	rows    map[string][]dom.Row
}

func newRepo() *fakeRepo {
	return &fakeRepo{batches: map[string]*dom.Batch{}, rows: map[string][]dom.Row{}}
}

func (f *fakeRepo) Create(_ context.Context, b *dom.Batch, rows []dom.Row) error {
	for _, x := range f.batches {
		if x.TenantID == b.TenantID && x.BrandID == b.BrandID && x.BatchReference == b.BatchReference {
			return dom.ErrReferenceConflict
		}
	}
	b.BatchID, b.Status, b.Version = fmt.Sprintf("b%d", len(f.batches)+1), dom.StatusStaged, 1
	c := *b
	f.batches[b.BatchID], f.rows[b.BatchID] = &c, rows
	return nil
}

// get finds a batch only within its own tenant and brand, as the database does.
func (f *fakeRepo) get(tenantID, brandID, id string) (*dom.Batch, bool) {
	b, ok := f.batches[id]
	if !ok || b.TenantID != tenantID || b.BrandID != brandID {
		return nil, false
	}
	return b, true
}
func (f *fakeRepo) GetByID(_ context.Context, tenantID, brandID, id string) (*dom.Batch, error) {
	if b, ok := f.get(tenantID, brandID, id); ok {
		c := *b
		return &c, nil
	}
	return nil, nil
}
func (f *fakeRepo) GetByReference(_ context.Context, tenantID, brandID, ref string) (*dom.Batch, error) {
	for _, b := range f.batches {
		if b.TenantID == tenantID && b.BrandID == brandID && b.BatchReference == ref {
			c := *b
			return &c, nil
		}
	}
	return nil, nil
}
func (f *fakeRepo) List(context.Context, string, string, int) ([]dom.Batch, error) { return nil, nil }
func (f *fakeRepo) Rows(_ context.Context, tenantID, brandID, id, outcome string, limit, offset int) ([]dom.Row, error) {
	if _, ok := f.get(tenantID, brandID, id); !ok {
		return nil, nil
	}
	var out []dom.Row
	for _, r := range f.rows[id] {
		if outcome == "" || r.Outcome == outcome {
			out = append(out, r)
		}
	}
	if offset >= len(out) {
		return nil, nil
	}
	out = out[offset:]
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
func (f *fakeRepo) AcceptedAfter(_ context.Context, tenantID, brandID, id, after string, limit int) ([]dom.Row, error) {
	if _, ok := f.get(tenantID, brandID, id); !ok {
		return nil, nil
	}
	var out []dom.Row
	for _, r := range f.rows[id] {
		if r.Outcome == dom.OutcomeAccepted && r.ICCID > after {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ICCID < out[j].ICCID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
func (f *fakeRepo) Decide(_ context.Context, b *dom.Batch) error {
	cur, ok := f.get(b.TenantID, b.BrandID, b.BatchID)
	if !ok || cur.Version != b.Version || cur.Status != dom.StatusStaged {
		return dom.ErrVersionConflict
	}
	b.Version++
	c := *b
	f.batches[b.BatchID] = &c
	return nil
}

type fakePublisher struct {
	calls [][]actdom.InventorySIM
	err   error
}

func (p *fakePublisher) ImportSIMs(_ context.Context, _, _, _, _ string, sims []actdom.InventorySIM) (*ucactivation.ImportResult, error) {
	if p.err != nil {
		return nil, p.err
	}
	p.calls = append(p.calls, sims)
	return &ucactivation.ImportResult{Added: len(sims) - 1, AlreadyHeld: []string{sims[0].ICCID}}, nil
}

type fakeOwnership struct{ other, otherBrand []string }

func (o fakeOwnership) HeldElsewhere(context.Context, string, string, []string) ([]string, []string, error) {
	return o.other, o.otherBrand, nil
}

type fakeOutbox struct{ events []string }

func (o *fakeOutbox) Create(_ context.Context, m *outbox.Outbox) error {
	o.events = append(o.events, m.EventType)
	return nil
}

type fakeTx struct{}

func (fakeTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

const hash = "a3f10000000000000000000000000000000000000000000000000000000000ab"

func input(rows ...dom.SourceRow) StageInput {
	return StageInput{TenantID: tenant, BrandID: brand, BatchReference: "mvnoc-2026-12-19", SourceAccount: "ZM USA",
		SourceFileName: "sims.csv", SourceFileSHA256: hash, SnapshotAt: time.Now(), Rows: rows, Actor: "ops@x"}
}

func TestUnitStageApprovePublishesOnlyAcceptedRows(t *testing.T) {
	repo, pub, ob := newRepo(), &fakePublisher{}, &fakeOutbox{}
	u := New(Deps{Repo: repo, Publisher: pub, Ownership: fakeOwnership{other: []string{"89012401871155566666"}}, Outbox: ob, Tx: fakeTx{}})
	b, replay, err := u.Stage(context.Background(), input(
		dom.SourceRow{ICCID: "89012401871155566664", SIMType: "ESIM"},
		dom.SourceRow{ICCID: "89012401871155566665", SIMType: "PHYSICAL"},
		dom.SourceRow{ICCID: "89012401871155566666", SIMType: "ESIM"},
		dom.SourceRow{ICCID: "89012401871155566664", SIMType: "ESIM"},
	))
	if err != nil || replay || b.TotalRows != 4 || b.AcceptedRows != 2 || b.QuarantinedRows != 1 || b.DuplicateRows != 1 {
		t.Fatalf("%+v %v %v", b, replay, err)
	}
	if len(pub.calls) != 0 {
		t.Fatal("staging must not publish")
	}
	if _, err := u.Approve(context.Background(), tenant, brand, "b1", 1, " ", "lead@x"); !errors.Is(err, dom.ErrNoteRequired) {
		t.Fatal(err)
	}
	if _, err := u.Approve(context.Background(), tenant, brand, "b1", 7, "ok", "lead@x"); !errors.Is(err, dom.ErrVersionConflict) {
		t.Fatal(err)
	}
	got, err := u.Approve(context.Background(), tenant, brand, "b1", 1, "counts match the MVNO-C portal", "lead@x")
	if err != nil {
		t.Fatal(err)
	}
	if len(pub.calls) != 1 || len(pub.calls[0]) != 2 || pub.calls[0][0].ICCID != "89012401871155566664" || pub.calls[0][1].SIMType != "PHYSICAL" {
		t.Fatalf("published %+v", pub.calls)
	}
	if got.Status != dom.StatusApproved || *got.PublishedRows != 1 || *got.AlreadyHeldRows != 1 || *got.RefusedOtherTenant != 0 || got.DecidedAt == nil {
		t.Fatalf("%+v", got)
	}
	if _, err := u.Approve(context.Background(), tenant, brand, "b1", got.Version, "again", "lead@x"); !errors.Is(err, dom.ErrNotStaged) {
		t.Fatalf("approve twice: %v", err)
	}
	if len(ob.events) != 2 || ob.events[0] != EventStaged || ob.events[1] != EventApproved {
		t.Fatalf("events %v", ob.events)
	}
}

func TestUnitRejectPublishesNothing(t *testing.T) {
	repo, pub := newRepo(), &fakePublisher{}
	u := New(Deps{Repo: repo, Publisher: pub, Ownership: fakeOwnership{}, Outbox: &fakeOutbox{}, Tx: fakeTx{}})
	if _, _, err := u.Stage(context.Background(), input(dom.SourceRow{ICCID: "89012401871155566664", SIMType: "ESIM"})); err != nil {
		t.Fatal(err)
	}
	got, err := u.Reject(context.Background(), tenant, brand, "b1", 1, "wrong account's file", "lead@x")
	if err != nil || got.Status != dom.StatusRejected || got.PublishedRows != nil || len(pub.calls) != 0 {
		t.Fatalf("%+v %v %d", got, err, len(pub.calls))
	}
}

func TestUnitRestagingTheSameFileIsAReplayAnotherFileIsRefused(t *testing.T) {
	u := New(Deps{Repo: newRepo(), Publisher: &fakePublisher{}, Ownership: fakeOwnership{}, Outbox: &fakeOutbox{}, Tx: fakeTx{}})
	row := dom.SourceRow{ICCID: "89012401871155566664", SIMType: "ESIM"}
	if _, _, err := u.Stage(context.Background(), input(row)); err != nil {
		t.Fatal(err)
	}
	if _, replay, err := u.Stage(context.Background(), input(row)); err != nil || !replay {
		t.Fatalf("same file: %v %v", replay, err)
	}
	other := input(row)
	other.SourceFileSHA256 = "b" + hash[1:]
	if _, _, err := u.Stage(context.Background(), other); !errors.Is(err, dom.ErrReferenceConflict) {
		t.Fatalf("other file: %v", err)
	}
	noBrand := input(row)
	noBrand.BrandID = ""
	if _, _, err := u.Stage(context.Background(), noBrand); !errors.Is(err, dom.ErrBrandRequired) {
		t.Fatal(err)
	}
}

func TestUnitAFailedPublicationLeavesTheBatchStaged(t *testing.T) {
	repo := newRepo()
	u := New(Deps{Repo: repo, Publisher: &fakePublisher{err: errors.New("db down")}, Ownership: fakeOwnership{}, Outbox: &fakeOutbox{}, Tx: fakeTx{}})
	if _, _, err := u.Stage(context.Background(), input(dom.SourceRow{ICCID: "89012401871155566664", SIMType: "ESIM"})); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Approve(context.Background(), tenant, brand, "b1", 1, "ok", "lead@x"); err == nil {
		t.Fatal("want error")
	}
	if repo.batches["b1"].Status != dom.StatusStaged {
		t.Fatal("a failed publication must not mark the batch approved")
	}
}

const otherBrand = "33333333-3333-3333-3333-333333333333"

// A brand never reads, lists the rows of, approves or rejects another brand's
// batch, even of the same tenant: it is simply not found.
func TestUnitAnotherBrandsBatchIsNotFound(t *testing.T) {
	repo, pub := newRepo(), &fakePublisher{}
	u := New(Deps{Repo: repo, Publisher: pub, Ownership: fakeOwnership{}, Outbox: &fakeOutbox{}, Tx: fakeTx{}})
	b, _, err := u.Stage(context.Background(), input(dom.SourceRow{ICCID: "89012401871155566664", SIMType: "ESIM"}))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := u.Get(ctx, tenant, otherBrand, b.BatchID); !errors.Is(err, dom.ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	if rows, err := u.Rows(ctx, tenant, otherBrand, b.BatchID, "", 10, 0); !errors.Is(err, dom.ErrNotFound) || rows != nil {
		t.Fatalf("rows: %v %v", rows, err)
	}
	if _, err := u.Approve(ctx, tenant, otherBrand, b.BatchID, 1, "ok", "lead@x"); !errors.Is(err, dom.ErrNotFound) {
		t.Fatalf("approve: %v", err)
	}
	if _, err := u.Reject(ctx, tenant, otherBrand, b.BatchID, 1, "no", "lead@x"); !errors.Is(err, dom.ErrNotFound) {
		t.Fatalf("reject: %v", err)
	}
	if _, err := u.Get(ctx, tenant, "", b.BatchID); !errors.Is(err, dom.ErrBrandRequired) {
		t.Fatalf("no brand: %v", err)
	}
	if _, err := u.Approve(ctx, tenant, zeroBrand, b.BatchID, 1, "ok", "lead@x"); !errors.Is(err, dom.ErrBrandRequired) {
		t.Fatalf("zero brand: %v", err)
	}
	if got := repo.batches[b.BatchID]; got.Status != dom.StatusStaged || len(pub.calls) != 0 {
		t.Fatalf("another brand changed the batch: %+v", got)
	}
	// The other brand may use the same reference for its own batch.
	other := input(dom.SourceRow{ICCID: "89012401871155566665", SIMType: "ESIM"})
	other.BrandID = otherBrand
	if _, replay, err := u.Stage(ctx, other); err != nil || replay {
		t.Fatalf("same reference, other brand: %v %v", replay, err)
	}
}

// A sibling brand's ICCID is quarantined at staging, never accepted.
func TestUnitAnICCIDHeldByAnotherBrandIsQuarantined(t *testing.T) {
	u := New(Deps{Repo: newRepo(), Publisher: &fakePublisher{}, Outbox: &fakeOutbox{}, Tx: fakeTx{},
		Ownership: fakeOwnership{otherBrand: []string{"89012401871155566665"}}})
	b, _, err := u.Stage(context.Background(), input(
		dom.SourceRow{ICCID: "89012401871155566664", SIMType: "ESIM"},
		dom.SourceRow{ICCID: "89012401871155566665", SIMType: "ESIM"}))
	if err != nil || b.AcceptedRows != 1 || b.QuarantinedRows != 1 {
		t.Fatalf("%+v %v", b, err)
	}
	q, _ := u.Rows(context.Background(), tenant, brand, b.BatchID, dom.OutcomeQuarantined, 10, 0)
	if len(q) != 1 || q[0].Reason != dom.ReasonOtherBrand {
		t.Fatalf("quarantined %+v", q)
	}
}

// Publication writes ICCIDs in ascending order across chunks, so concurrent
// publications of overlapping ICCIDs cannot wait on each other in a cycle.
func TestUnitPublicationIsInAscendingICCIDOrderAcrossChunks(t *testing.T) {
	pub := &fakePublisher{}
	u := New(Deps{Repo: newRepo(), Publisher: pub, Ownership: fakeOwnership{}, Outbox: &fakeOutbox{}, Tx: fakeTx{}})
	var rows []dom.SourceRow
	for i := publishChunk*2 + 7; i > 0; i-- { // descending in the file
		rows = append(rows, dom.SourceRow{ICCID: fmt.Sprintf("8999000000%010d", i), SIMType: "ESIM"})
	}
	b, _, err := u.Stage(context.Background(), input(rows...))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Approve(context.Background(), tenant, brand, b.BatchID, b.Version, "ok", "lead@x"); err != nil {
		t.Fatal(err)
	}
	if len(pub.calls) != 3 {
		t.Fatalf("%d publication calls, want 3", len(pub.calls))
	}
	last, n := "", 0
	for _, call := range pub.calls {
		if len(call) > publishChunk {
			t.Fatalf("a call of %d SIMs exceeds the import limit", len(call))
		}
		for _, s := range call {
			if s.ICCID <= last {
				t.Fatal("ICCIDs were not published in ascending order")
			}
			last = s.ICCID
			n++
		}
	}
	if n != len(rows) {
		t.Fatalf("published %d of %d", n, len(rows))
	}
}
