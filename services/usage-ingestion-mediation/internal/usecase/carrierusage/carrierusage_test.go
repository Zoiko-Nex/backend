package carrierusage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	dom "zoikonex/usage-ingestion-mediation/internal/domain/carrierusage"
	"zoikonex/usage-ingestion-mediation/internal/domain/outbox"
)

type fakeGateway struct {
	err           error
	msisdn, iccid string
}

func (g *fakeGateway) ReadUsage(_ context.Context, msisdn, iccid string) (*dom.Reading, error) {
	g.msisdn, g.iccid = msisdn, iccid
	if g.err != nil {
		return nil, g.err
	}
	return &dom.Reading{Provider: "nexus", ReadAt: time.Date(2026, 12, 19, 7, 0, 0, 0, time.UTC),
		Buckets: []dom.Bucket{{Category: "DATA", Scope: "INTERNATIONAL_ROAMING",
			Used: dom.Quantity{Amount: "511.857", Unit: "MB"}}}}, nil
}

type fakeRepo struct{ saved []dom.Snapshot }

func (r *fakeRepo) Create(_ context.Context, s *dom.Snapshot) error {
	s.SnapshotID = "s1"
	r.saved = append(r.saved, *s)
	return nil
}
func (r *fakeRepo) Latest(_ context.Context, _, msisdn string) (*dom.Snapshot, error) {
	for i := len(r.saved) - 1; i >= 0; i-- {
		if r.saved[i].MSISDN == msisdn {
			s := r.saved[i]
			return &s, nil
		}
	}
	return nil, nil
}

type fakeOutbox struct{ events []outbox.OutboxEntry }

func (o *fakeOutbox) Create(_ context.Context, e *outbox.OutboxEntry) error {
	o.events = append(o.events, *e)
	return nil
}
func (o *fakeOutbox) GetPending(context.Context, int) ([]outbox.OutboxEntry, error) { return nil, nil }
func (o *fakeOutbox) MarkProcessed(context.Context, string) error                   { return nil }

type fakeTx struct{}

func (fakeTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

func TestUnitRefreshRecordsTheReading(t *testing.T) {
	g, repo, ob := &fakeGateway{}, &fakeRepo{}, &fakeOutbox{}
	u := New(g, repo, ob, fakeTx{})
	s, err := u.Refresh(context.Background(), "t1", "", "+1 (555) 333-5555", "8901 2401 8711 5556 6664", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if g.msisdn != "5553335555" || g.iccid != "89012401871155566664" {
		t.Fatalf("gateway asked with %q %q", g.msisdn, g.iccid)
	}
	if s.ICCIDLast4 != "6664" || s.Provider != "nexus" || len(s.Buckets) != 1 || s.Buckets[0].Used.Amount != "511.857" {
		t.Fatalf("%+v", s)
	}
	if len(ob.events) != 1 || ob.events[0].EventType != "usage.carrier_usage.recorded.v1" ||
		strings.Contains(string(ob.events[0].PayloadJSON), "5553335555") {
		t.Fatalf("event %+v", ob.events)
	}
	latest, err := u.Latest(context.Background(), "t1", "5553335555")
	if err != nil || latest.SnapshotID != "s1" {
		t.Fatalf("%+v %v", latest, err)
	}
}

func TestUnitNothingIsRecordedWhenTheCarrierCannotBeRead(t *testing.T) {
	repo, ob := &fakeRepo{}, &fakeOutbox{}
	u := New(&fakeGateway{err: errors.New("down")}, repo, ob, fakeTx{})
	if _, err := u.Refresh(context.Background(), "t1", "", "5553335555", "89012401871155566664", "a"); err == nil {
		t.Fatal("want error")
	}
	if len(repo.saved) != 0 || len(ob.events) != 0 {
		t.Fatal("a failed read left a record")
	}
}

func TestUnitInputsAreChecked(t *testing.T) {
	u := New(&fakeGateway{}, &fakeRepo{}, &fakeOutbox{}, fakeTx{})
	if _, err := u.Refresh(context.Background(), "t1", "", "555", "89012401871155566664", "a"); !errors.Is(err, dom.ErrInvalidMSISDN) {
		t.Fatal(err)
	}
	if _, err := u.Refresh(context.Background(), "t1", "", "5553335555", "8901", "a"); !errors.Is(err, dom.ErrInvalidICCID) {
		t.Fatal(err)
	}
	if _, err := u.Latest(context.Background(), "t1", "5553335555"); !errors.Is(err, dom.ErrNotFound) {
		t.Fatal(err)
	}
}
