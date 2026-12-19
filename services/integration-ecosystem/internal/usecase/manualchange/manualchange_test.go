package manualchange

import (
	"context"
	"errors"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	dom "zoikonex/integration-ecosystem/internal/domain/manualchange"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	providergatewayUC "zoikonex/integration-ecosystem/internal/usecase/providergateway"
)

type fakeRepo struct{ c *dom.Change }

func (f *fakeRepo) Create(_ context.Context, c *dom.Change) error {
	c.ChangeID, c.Status, c.Version = "m1", dom.StatusOpen, 1
	cp := *c
	f.c = &cp
	return nil
}
func (f *fakeRepo) Get(_ context.Context, _, id string) (*dom.Change, error) {
	if f.c == nil || f.c.ChangeID != id {
		return nil, nil
	}
	cp := *f.c
	return &cp, nil
}
func (f *fakeRepo) List(context.Context, string, string, int) ([]dom.Change, error) { return nil, nil }
func (f *fakeRepo) Reconcile(_ context.Context, c *dom.Change) error {
	if f.c.Status != dom.StatusOpen {
		return dom.ErrNotOpen
	}
	cp := *c
	cp.Status = dom.StatusReconciled
	f.c = &cp
	return nil
}
func (f *fakeRepo) OpenOnLine(context.Context, string, []guardrail.SubscriberKey) (bool, error) {
	return false, nil
}

type fakeConnectors struct{}

func (fakeConnectors) Create(context.Context, *connector.Connector) error { return nil }
func (fakeConnectors) GetByID(_ context.Context, id string) (*connector.Connector, error) {
	if id != "c1" {
		return nil, nil
	}
	return &connector.Connector{ConnectorID: "c1", TenantID: "t1", BrandID: "b1"}, nil
}
func (fakeConnectors) ListByTenant(context.Context, string, string, string) ([]connector.Connector, error) {
	return nil, nil
}
func (fakeConnectors) Update(context.Context, *connector.Connector) error { return nil }

type fakeReader struct {
	state pc.ServiceState
	asked *pc.SubscriberRef
}

func (f *fakeReader) GetSubscriber(_ context.Context, req *pc.SubscriberGetRequest) (*providergatewayUC.Result, error) {
	f.asked = &req.Subscriber
	return &providergatewayUC.Result{InvocationID: "11111111-1111-1111-1111-111111111111",
		Response: &pc.SubscriberGetResponse{State: f.state, PlanReference: "DXM0001"}}, nil
}

type fakeOutbox struct{ n int }

func (f *fakeOutbox) Create(context.Context, *outbox.Outbox) error             { f.n++; return nil }
func (f *fakeOutbox) GetPending(context.Context, int) ([]outbox.Outbox, error) { return nil, nil }
func (f *fakeOutbox) MarkProcessed(context.Context, string) error              { return nil }

type fakeTx struct{}

func (fakeTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

func hasher(t *testing.T) *guardrail.Hasher {
	h, err := guardrail.NewHasher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestUnitRecordThenReconcileByReReadingTheLine(t *testing.T) {
	repo, reader, ob := &fakeRepo{}, &fakeReader{state: pc.ServiceActive}, &fakeOutbox{}
	u := New(repo, fakeConnectors{}, hasher(t), reader, ob, fakeTx{})
	if _, err := u.Record(context.Background(), RecordInput{ConnectorID: "c1", Line: Line{MSISDN: "5553335555"},
		Operation: "suspend", IncidentReference: "INC-42", PerformedBy: "agent", PerformedAt: time.Now(), Actor: "ops"}); !errors.Is(err, dom.ErrInvalid) {
		t.Fatalf("no reason: %v", err)
	}
	c, err := u.Record(context.Background(), RecordInput{ConnectorID: "c1", Line: Line{MSISDN: "5553335555"},
		Operation: "suspend", IncidentReference: "INC-42", Reason: "carrier fraud hold", PerformedBy: "agent@mvnoc",
		PerformedAt: time.Now().Add(-time.Hour), Actor: "ops"})
	if err != nil || c.Operation != "SUSPEND" || c.MSISDNLast4 != "5555" || c.MSISDN == nil || c.MSISDN.HMAC == "" {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := u.Reconcile(context.Background(), "t1", "m1", Line{MSISDN: "5550000000"}, "ops"); !errors.Is(err, dom.ErrLineMismatch) {
		t.Fatalf("another line must not reconcile it: %v", err)
	}
	if reader.asked != nil {
		t.Fatal("the provider was asked about a line that does not match")
	}
	got, err := u.Reconcile(context.Background(), "t1", "m1", Line{MSISDN: "+1 555 333 5555"}, "ops")
	if err != nil || got.Status != dom.StatusReconciled || got.CarrierState != "ACTIVE" || got.ReconcileInvocationID == "" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := u.Reconcile(context.Background(), "t1", "m1", Line{MSISDN: "5553335555"}, "ops"); !errors.Is(err, dom.ErrNotOpen) {
		t.Fatal(err)
	}
	if ob.n != 2 {
		t.Fatalf("events %d", ob.n)
	}
}

func TestUnitAnUnknownCarrierStateKeepsTheChangeOpen(t *testing.T) {
	repo := &fakeRepo{}
	u := New(repo, fakeConnectors{}, hasher(t), &fakeReader{state: pc.ServiceUnknown}, &fakeOutbox{}, fakeTx{})
	if _, err := u.Record(context.Background(), RecordInput{ConnectorID: "c1", Line: Line{ICCID: "89012401871155566664"},
		Operation: "SIM_CHANGE", IncidentReference: "INC-1", Reason: "r", PerformedBy: "p", PerformedAt: time.Now(), Actor: "ops"}); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Reconcile(context.Background(), "t1", "m1", Line{ICCID: "89012401871155566664"}, "ops"); !errors.Is(err, dom.ErrStateUnknown) {
		t.Fatal(err)
	}
	if repo.c.Status != dom.StatusOpen {
		t.Fatal("the change must stay open")
	}
}
