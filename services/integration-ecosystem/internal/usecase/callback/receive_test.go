package callback_test

// Receiver behaviour that runs in CI (no database). The SQL itself is covered
// by receive_db_test.go / delivery_db_test.go when INTEGRATION_TEST_DSN is set;
// these tests pin the usecase's decisions against an in-memory repository that
// follows the domcb.Repository contract:
//
//   X01 tenant isolation — a notification is bound to the tenant and connector
//       of the endpoint it arrived on, never to anything in its body;
//   X04 duplicate / out-of-order callbacks — a redelivery is acknowledged and
//       not published again; a callback before its invocation waits and is
//       applied when the invocation is written; a late callback never
//       overwrites a final outcome;
//   X05 callback forgery — wrong token, wrong source, unknown endpoint are
//       refused before anything is parsed, stored or published.
//
// Notification bodies are the shapes from MVNOC's async spec v1.6 already used
// by the database tests, parsed by the real Nexus parser.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"zoikonex/integration-ecosystem/internal/adapter/nexus"
	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
	"zoikonex/integration-ecosystem/internal/domain/linealert"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	callbackUC "zoikonex/integration-ecosystem/internal/usecase/callback"
)

// ── In-memory repository following the domcb.Repository contract ──────────

type invKey struct{ tenant, connector, txn string }

type memInvocation struct {
	id      string
	final   bool
	outcome string
}

type memState struct {
	received    []domcb.Received
	invocations map[invKey]*memInvocation
	events      []outbox.Outbox
}

func (s memState) clone() memState {
	c := memState{received: append([]domcb.Received(nil), s.received...),
		invocations: map[invKey]*memInvocation{}, events: append([]outbox.Outbox(nil), s.events...)}
	for k, v := range s.invocations {
		cp := *v
		c.invocations[k] = &cp
	}
	return c
}

type memStore struct {
	mu        sync.Mutex
	endpoints map[string]*domcb.Endpoint
	state     memState
	now       time.Time

	// failures, to exercise the paths where storing does not happen.
	failRecord  error
	failOutbox  error
	tenantsSeen []string // tenant in context on every Complete / Unmatched

	refusals    map[string]int64 // endpoint|source|reason -> count
	failRefusal error
}

func newStore() *memStore {
	return &memStore{endpoints: map[string]*domcb.Endpoint{},
		state: memState{invocations: map[invKey]*memInvocation{}}, now: time.Unix(1_796_000_000, 0)}
}

// memTx rolls the state back when fn fails, as the database would.
type memTx struct{ s *memStore }

func (t memTx) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	t.s.mu.Lock()
	saved := t.s.state.clone()
	t.s.mu.Unlock()
	if err := fn(ctx); err != nil {
		t.s.mu.Lock()
		t.s.state = saved
		t.s.mu.Unlock()
		return err
	}
	return nil
}

type memOutbox struct{ s *memStore }

func (o memOutbox) Create(_ context.Context, msg *outbox.Outbox) error {
	o.s.mu.Lock()
	defer o.s.mu.Unlock()
	if o.s.failOutbox != nil {
		return o.s.failOutbox
	}
	o.s.state.events = append(o.s.state.events, *msg)
	return nil
}
func (memOutbox) GetPending(context.Context, int) ([]outbox.Outbox, error) { return nil, nil }
func (memOutbox) MarkProcessed(context.Context, string) error              { return nil }

type memRepo struct{ s *memStore }

func (r memRepo) EndpointByID(_ context.Context, id string) (*domcb.Endpoint, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if ep, ok := r.s.endpoints[id]; ok {
		cp := *ep
		return &cp, nil
	}
	return nil, domcb.ErrEndpointNotFound
}

func (memRepo) CreateEndpoint(context.Context, string, string, string, domcb.Settings, bool) (*domcb.Endpoint, error) {
	return nil, errors.New("not used")
}
func (memRepo) UpdateEndpoint(context.Context, string, string, string, domcb.Settings) (*domcb.Endpoint, error) {
	return nil, errors.New("not used")
}
func (memRepo) ActiveEndpoint(context.Context, string) (*domcb.Endpoint, error) {
	return nil, errors.New("not used")
}

func (r memRepo) Record(_ context.Context, rec *domcb.Received, d domcb.Dedup) (*domcb.Received, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.s.failRecord != nil {
		return nil, r.s.failRecord
	}
	if !d.Never {
		for i := len(r.s.state.received) - 1; i >= 0; i-- {
			p := &r.s.state.received[i]
			if p.TenantID != rec.TenantID || p.ConnectorID != rec.ConnectorID || p.PayloadDigest != rec.PayloadDigest {
				continue
			}
			if d.Within != 0 && !p.ReceivedAt.After(r.s.now.Add(-d.Within)) {
				continue
			}
			p.DeliveryCount++
			cp := *p
			return &cp, nil
		}
	}
	rec.ReceivedAt, rec.DeliveryCount = r.s.now, 1
	r.s.state.received = append(r.s.state.received, *rec)
	return nil, nil
}

func (memRepo) LockTransaction(context.Context, string, string) error { return nil }

func (r memRepo) Complete(ctx context.Context, c domcb.Completion) (domcb.Completed, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	tenant := postgres.GetTenantID(ctx)
	r.s.tenantsSeen = append(r.s.tenantsSeen, tenant)
	inv, ok := r.s.state.invocations[invKey{tenant, c.ConnectorID, c.ProviderTransactionID}]
	if !ok {
		return domcb.Completed{}, nil
	}
	if inv.final {
		return domcb.Completed{InvocationID: inv.id}, nil
	}
	inv.outcome, inv.final = c.Outcome, c.Final
	return domcb.Completed{InvocationID: inv.id, Applied: true}, nil
}

func (r memRepo) Unmatched(ctx context.Context, connectorID, txn string) ([]domcb.Received, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	tenant := postgres.GetTenantID(ctx)
	r.s.tenantsSeen = append(r.s.tenantsSeen, tenant)
	var out []domcb.Received
	for _, p := range r.s.state.received {
		if p.TenantID == tenant && p.ConnectorID == connectorID && p.ProviderTransactionID == txn &&
			p.Status == domcb.StatusUnmatched {
			out = append(out, p)
		}
	}
	return out, nil
}

func (r memRepo) Resolve(_ context.Context, callbackID, status, invID string) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	for i := range r.s.state.received {
		if r.s.state.received[i].CallbackID == callbackID {
			r.s.state.received[i].Status, r.s.state.received[i].MatchedInvocationID = status, invID
			return nil
		}
	}
	return errors.New("callback not found")
}

func (memRepo) ListReceived(context.Context, string, int) ([]domcb.Received, error) { return nil, nil }

func (r memRepo) RecordRefusal(_ context.Context, ep domcb.Endpoint, source, reason string) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if r.s.failRefusal != nil {
		return r.s.failRefusal
	}
	if r.s.refusals == nil {
		r.s.refusals = map[string]int64{}
	}
	r.s.refusals[ep.CallbackEndpointID+"|"+source+"|"+reason]++
	return nil
}

func (memRepo) ListRefusals(context.Context, string) ([]domcb.Refusal, error) { return nil, nil }

type memCodes map[string][]resultcode.Entry

func (memCodes) List(context.Context, string) ([]resultcode.Entry, error) { return nil, nil }
func (m memCodes) ForCode(_ context.Context, _ string, code string) ([]resultcode.Entry, error) {
	return m[code], nil
}
func (memCodes) Import(context.Context, string, string, []resultcode.Entry) (resultcode.ImportResult, error) {
	return resultcode.ImportResult{}, nil
}

var registry = memCodes{
	"100": {{Code: "100", CodeFamily: "NEXUS", Severity: resultcode.SeverityInfo, Class: resultcode.ClassSuccess,
		Message: "Success", IsActive: true}},
	"GENS-0047": {{Code: "GENS-0047", CodeFamily: "CARRIER", Severity: resultcode.SeverityError,
		Class: resultcode.ClassBusinessRejection, Message: "Resolution Required", IsActive: true}},
}

// ── Harness ────────────────────────────────────────────────────────────────

const unitToken = "unit-test-callback-token"

type unitHarness struct {
	store  *memStore
	uc     *callbackUC.Usecase
	alerts *fakePortOutAlerts
}

// fakePortOutAlerts records the port-out alerts queued.
type fakePortOutAlerts struct {
	got []string
	err error
}

func (f *fakePortOutAlerts) AlertPortOut(_ context.Context, tenantID, connectorID, callbackID, decision, msisdn, iccid string) error {
	if f.err != nil {
		return f.err
	}
	f.got = append(f.got, tenantID+"|"+connectorID+"|"+decision+"|"+msisdn+"|"+iccid)
	return nil
}

// endpoint is one tenant's Nexus connector and the URL MVNOC calls it on.
type endpoint struct{ id, tenant, connector string }

func newUnit(t *testing.T, validator domcb.PortOutValidator) *unitHarness {
	t.Helper()
	s := newStore()
	uc := callbackUC.New(memRepo{s}, registry, nexus.CallbackParser{}, validator, memOutbox{s}, memTx{s},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	alerts := &fakePortOutAlerts{}
	uc.WithPortOutAlerts(alerts)
	return &unitHarness{store: s, uc: uc, alerts: alerts}
}

func (h *unitHarness) addEndpoint(token string) endpoint {
	e := endpoint{id: uuid.NewString(), tenant: uuid.NewString(), connector: uuid.NewString()}
	ep := &domcb.Endpoint{CallbackEndpointID: e.id, TenantID: e.tenant, ConnectorID: e.connector,
		AllowedSourceCIDRs: []string{"203.0.113.0/24"}, EnforceSourceAllowlist: true,
		PortOutUnavailableCode: domcb.DefaultPortOutUnavailableCode, RedeliveryWindow: domcb.DefaultRedeliveryWindow}
	ep.WithTokenHash(domcb.HashToken(token))
	h.store.endpoints[e.id] = ep
	return e
}

func (h *unitHarness) pending(e endpoint, txn string) string {
	id := uuid.NewString()
	h.store.state.invocations[invKey{e.tenant, e.connector, txn}] = &memInvocation{id: id}
	return id
}

func (h *unitHarness) send(e endpoint, body string) callbackUC.Reply {
	return h.uc.Receive(context.Background(), callbackUC.Inbound{EndpointID: e.id, Token: unitToken, Source: mvnoc, Body: []byte(body)})
}

func (h *unitHarness) invocation(e endpoint, txn string) memInvocation {
	return *h.store.state.invocations[invKey{e.tenant, e.connector, txn}]
}

func activation(txn, code, status string) string {
	return `{"subscriber":{"msisdn":"2065550100","result":[{"result":"` + code + `","status":"` + status + `"}]},
	         "requestType":"ActivateSubscriber","partner-transaction-id":"` + txn + `"}`
}

const roaming = `{"msisdn":"4156200068","roamingCountry":"CN","requestType":"RoamingNotification"}`

// ── X05: forgery ───────────────────────────────────────────────────────────

func TestUnitForgedCallbacksAreRefusedBeforeAnythingIsStored(t *testing.T) {
	h := newUnit(t, nil)
	e := h.addEndpoint(unitToken)
	h.pending(e, "ZNTESTTXN0101")
	body := activation("ZNTESTTXN0101", "100", "SUCCESS")

	cases := map[string]struct {
		in   callbackUC.Inbound
		want int
	}{
		"wrong token":             {callbackUC.Inbound{EndpointID: e.id, Token: "guess", Source: mvnoc}, http.StatusUnauthorized},
		"no token":                {callbackUC.Inbound{EndpointID: e.id, Source: mvnoc}, http.StatusUnauthorized},
		"right token, foreign":    {callbackUC.Inbound{EndpointID: e.id, Token: unitToken, Source: netip.MustParseAddr("198.51.100.7")}, http.StatusForbidden},
		"unknown endpoint":        {callbackUC.Inbound{EndpointID: uuid.NewString(), Token: unitToken, Source: mvnoc}, http.StatusNotFound},
		"malformed endpoint id":   {callbackUC.Inbound{EndpointID: "../" + e.id, Token: unitToken, Source: mvnoc}, http.StatusNotFound},
		"endpoint id of the hash": {callbackUC.Inbound{EndpointID: domcb.HashToken(unitToken), Token: unitToken, Source: mvnoc}, http.StatusNotFound},
	}
	for name, c := range cases {
		c.in.Body = []byte(body)
		r := h.uc.Receive(context.Background(), c.in)
		if r.Status != c.want {
			t.Errorf("%s: status %d, want %d", name, r.Status, c.want)
		}
		// The refusal names no check, so a prober learns nothing beyond the status.
		if strings.Contains(strings.ToLower(string(r.Body)), "token") ||
			strings.Contains(strings.ToLower(string(r.Body)), "allowlist") {
			t.Errorf("%s: refusal explains itself: %s", name, r.Body)
		}
	}
	if n := len(h.store.state.received); n != 0 {
		t.Fatalf("%d forged notification(s) were stored", n)
	}
	if n := len(h.store.state.events); n != 0 {
		t.Fatalf("%d forged notification(s) were published", n)
	}
	if inv := h.invocation(e, "ZNTESTTXN0101"); inv.outcome != "" {
		t.Fatalf("a forged callback completed the invocation: %+v", inv)
	}
}

// A body that is not a notification is refused, and nothing is acknowledged
// that was not stored.
func TestUnitUnparseableBodyIsABadRequest(t *testing.T) {
	h := newUnit(t, nil)
	e := h.addEndpoint(unitToken)
	if r := h.send(e, `{not json`); r.Status != http.StatusBadRequest {
		t.Fatalf("status %d", r.Status)
	}
	if len(h.store.state.received) != 0 || len(h.store.state.events) != 0 {
		t.Fatal("an unparseable body was stored or published")
	}
}

// ── X01: tenant isolation ──────────────────────────────────────────────────

// ZM USA and DriverX each have their own connector and endpoint. A notification
// arriving on DriverX's endpoint that carries a transaction id ZM USA sent must
// not complete ZM USA's invocation — the endpoint decides the tenant, not the
// body.
func TestUnitACallbackOnOneTenantsEndpointNeverCompletesAnothersInvocation(t *testing.T) {
	h := newUnit(t, nil)
	zmUSA := h.addEndpoint(unitToken)
	driverX := h.addEndpoint(unitToken)
	h.pending(zmUSA, "ZNTESTTXN0201")

	if r := h.send(driverX, activation("ZNTESTTXN0201", "100", "SUCCESS")); r.Status != http.StatusOK {
		t.Fatalf("status %d", r.Status)
	}
	if inv := h.invocation(zmUSA, "ZNTESTTXN0201"); inv.outcome != "" {
		t.Fatalf("DriverX's endpoint completed ZM USA's invocation: %+v", inv)
	}
	got := h.store.state.received
	if len(got) != 1 || got[0].TenantID != driverX.tenant || got[0].ConnectorID != driverX.connector {
		t.Fatalf("stored under the wrong tenant/connector: %+v", got)
	}
	if got[0].Status != domcb.StatusUnmatched {
		t.Fatalf("it should wait unmatched under DriverX, got %s", got[0].Status)
	}
	for _, tenant := range h.store.tenantsSeen {
		if tenant != driverX.tenant {
			t.Fatalf("a lookup ran under tenant %s, not the endpoint's %s", tenant, driverX.tenant)
		}
	}
	for _, ev := range h.store.state.events {
		if ev.AggregateID != driverX.connector {
			t.Fatalf("published against connector %s", ev.AggregateID)
		}
	}
}

// The same body on two tenants' endpoints is two notifications, not a
// redelivery of one.
func TestUnitDedupDoesNotCrossTenants(t *testing.T) {
	h := newUnit(t, nil)
	a, b := h.addEndpoint(unitToken), h.addEndpoint(unitToken)
	h.send(a, roaming)
	h.send(b, roaming)
	if n := len(h.store.state.received); n != 2 {
		t.Fatalf("expected one stored notification per tenant, got %d", n)
	}
	if n := len(h.store.state.events); n != 2 {
		t.Fatalf("expected one event per tenant, got %d", n)
	}
}

// ── X04: duplicate and out-of-order callbacks ──────────────────────────────

func TestUnitARedeliveryIsAcknowledgedButNotAppliedOrPublishedAgain(t *testing.T) {
	h := newUnit(t, nil)
	e := h.addEndpoint(unitToken)
	h.pending(e, "ZNTESTTXN0301")
	body := activation("ZNTESTTXN0301", "100", "SUCCESS")

	for i := 0; i < 3; i++ {
		r := h.send(e, body)
		if r.Status != http.StatusOK || !strings.Contains(string(r.Body), `"message":"success"`) {
			t.Fatalf("delivery %d: %d %s", i+1, r.Status, r.Body)
		}
	}
	if inv := h.invocation(e, "ZNTESTTXN0301"); inv.outcome != "SUCCESS" || !inv.final {
		t.Fatalf("not completed: %+v", inv)
	}
	if n := len(h.store.state.received); n != 1 {
		t.Fatalf("redeliveries were stored as new notifications: %d rows", n)
	}
	if c := h.store.state.received[0].DeliveryCount; c != 3 {
		t.Fatalf("delivery count %d, want 3", c)
	}
	if n := len(h.store.state.events); n != 1 {
		t.Fatalf("redeliveries were published again: %d events", n)
	}
}

// A fast provider can call back before our ledger row exists. The callback
// waits; writing the row (MatchPending) applies it.
func TestUnitACallbackBeforeItsInvocationIsAppliedWhenTheInvocationIsWritten(t *testing.T) {
	h := newUnit(t, nil)
	e := h.addEndpoint(unitToken)

	if r := h.send(e, activation("ZNTESTTXN0401", "100", "SUCCESS")); r.Status != http.StatusOK {
		t.Fatalf("an early callback must still be acknowledged once stored: %d", r.Status)
	}
	if s := h.store.state.received[0].Status; s != domcb.StatusUnmatched {
		t.Fatalf("status %s, want UNMATCHED", s)
	}

	invID := h.pending(e, "ZNTESTTXN0401")
	if err := h.uc.MatchPending(context.Background(), e.tenant, e.connector, "ZNTESTTXN0401"); err != nil {
		t.Fatal(err)
	}
	if inv := h.invocation(e, "ZNTESTTXN0401"); inv.outcome != "SUCCESS" {
		t.Fatalf("the waiting callback was not applied: %+v", inv)
	}
	got := h.store.state.received[0]
	if got.Status != domcb.StatusApplied || got.MatchedInvocationID != invID {
		t.Fatalf("callback not resolved to its invocation: %+v", got)
	}
	last := h.store.state.events[len(h.store.state.events)-1]
	if last.EventType != "ProviderCallbackMatched" {
		t.Fatalf("the late match was not published: %s", last.EventType)
	}
}

// MatchPending for another tenant finds nothing, even with the same
// connector id and transaction id.
func TestUnitMatchPendingIsScopedToItsTenant(t *testing.T) {
	h := newUnit(t, nil)
	e := h.addEndpoint(unitToken)
	h.send(e, activation("ZNTESTTXN0402", "100", "SUCCESS"))
	if err := h.uc.MatchPending(context.Background(), uuid.NewString(), e.connector, "ZNTESTTXN0402"); err != nil {
		t.Fatal(err)
	}
	if s := h.store.state.received[0].Status; s != domcb.StatusUnmatched {
		t.Fatalf("another tenant's MatchPending resolved it: %s", s)
	}
}

// Out of order: a final success, then a late in-progress for the same request.
// The late one is recorded as superseded and does not move the invocation back.
func TestUnitALateCallbackNeverOverwritesAFinalOutcome(t *testing.T) {
	h := newUnit(t, nil)
	e := h.addEndpoint(unitToken)
	h.pending(e, "ZNTESTTXN0501")

	h.send(e, activation("ZNTESTTXN0501", "100", "SUCCESS"))
	h.send(e, activation("ZNTESTTXN0501", "GENS-0047", "FAILED"))

	if inv := h.invocation(e, "ZNTESTTXN0501"); inv.outcome != "SUCCESS" || !inv.final {
		t.Fatalf("a late refusal overwrote the final success: %+v", inv)
	}
	if s := h.store.state.received[1].Status; s != domcb.StatusSuperseded {
		t.Fatalf("late callback status %s, want SUPERSEDED", s)
	}
}

// A port held for resolution is not final: the next notification for the same
// request replaces it.
func TestUnitAHeldPortCanStillComplete(t *testing.T) {
	h := newUnit(t, nil)
	e := h.addEndpoint(unitToken)
	h.pending(e, "ZNTESTTXN0601")

	h.send(e, `{"subscriber":{"msisdn":"3466289060","result":[{"result":"GENS-0047",
	   "resultMsg":"8A-ACCOUNT_NUM_REQ_OR_INCORRECT","status":"ResolutionRequired"}]},
	   "partner-transaction-id":"ZNTESTTXN0601","requestType":"PortinMsisdn"}`)
	if inv := h.invocation(e, "ZNTESTTXN0601"); inv.final {
		t.Fatalf("a hold was recorded as final: %+v", inv)
	}
	h.send(e, `{"subscriber":{"msisdn":"3466289060","result":[{"result":"100","status":"SUCCESS"}]},
	   "partner-transaction-id":"ZNTESTTXN0601","requestType":"PortinMsisdn"}`)
	if inv := h.invocation(e, "ZNTESTTXN0601"); inv.outcome != "SUCCESS" || !inv.final {
		t.Fatalf("the port did not complete after its hold: %+v", inv)
	}
}

// Unsolicited notifications repeat legitimately; only inside the endpoint's
// window is an identical one a redelivery.
func TestUnitAnUnsolicitedRepeatOutsideTheWindowIsANewNotification(t *testing.T) {
	h := newUnit(t, nil)
	e := h.addEndpoint(unitToken)
	h.send(e, roaming)
	h.send(e, roaming)
	if n := len(h.store.state.received); n != 1 {
		t.Fatalf("inside the window: %d rows, want 1", n)
	}
	h.store.now = h.store.now.Add(domcb.DefaultRedeliveryWindow + time.Second)
	h.send(e, roaming)
	if n := len(h.store.state.received); n != 2 {
		t.Fatalf("outside the window: %d rows, want 2", n)
	}
}

// Not stored means not acknowledged: MVNOC's redelivery is the retry. A
// failure to publish rolls the store back too, so the redelivery is processed
// as new rather than swallowed as a duplicate of something never published.
func TestUnitNothingIsAcknowledgedThatWasNotStoredAndPublished(t *testing.T) {
	for name, fail := range map[string]func(*memStore){
		"store fails":   func(s *memStore) { s.failRecord = errors.New("db down") },
		"publish fails": func(s *memStore) { s.failOutbox = errors.New("db down") },
	} {
		t.Run(name, func(t *testing.T) {
			h := newUnit(t, nil)
			e := h.addEndpoint(unitToken)
			h.pending(e, "ZNTESTTXN0701")
			body := activation("ZNTESTTXN0701", "100", "SUCCESS")

			fail(h.store)
			if r := h.send(e, body); r.Status != http.StatusInternalServerError {
				t.Fatalf("status %d, want 500 so MVNOC redelivers", r.Status)
			}
			if len(h.store.state.received) != 0 || h.invocation(e, "ZNTESTTXN0701").outcome != "" {
				t.Fatal("a failed delivery left state behind")
			}

			h.store.failRecord, h.store.failOutbox = nil, nil
			if r := h.send(e, body); r.Status != http.StatusOK {
				t.Fatalf("redelivery after recovery: %d", r.Status)
			}
			if inv := h.invocation(e, "ZNTESTTXN0701"); inv.outcome != "SUCCESS" {
				t.Fatalf("the redelivery was not applied: %+v", inv)
			}
			if n := len(h.store.state.events); n != 1 {
				t.Fatalf("expected exactly one event after recovery, got %d", n)
			}
		})
	}
}

// ── Port-out: a number is released only with a record of it ───────────────

const unitPortOut = `{"subscriber":{"msisdn":"9098964000","iccid":"8901240187144820000"},
  "port":{"name":"FRANK NAPI","ospAccountNumber":"1067387","ospAccountPassword":"9710",
  "ospSubscriberAddress":{"street1":"BANDERA ST","city":"MONTCLAIR","state":"CA","zip":"91763"}},
  "requestType":"PortoutValidation"}`

type approver struct{ got domcb.PortOutRequest }

func (a *approver) ValidatePortOut(_ context.Context, req domcb.PortOutRequest) (string, error) {
	a.got = req
	return domcb.PortOutApproved, nil
}

// stuckValidator ignores its context, like a caller waiting on a lock.
type stuckValidator struct{ release chan struct{} }

func (s stuckValidator) ValidatePortOut(context.Context, domcb.PortOutRequest) (string, error) {
	<-s.release
	return domcb.PortOutApproved, nil
}

func TestUnitASlowPortOutDecisionIsAnsweredInTimeWithTheFallback(t *testing.T) {
	v := stuckValidator{release: make(chan struct{})}
	defer close(v.release)
	h := newUnit(t, v)
	e := h.addEndpoint(unitToken)
	start := time.Now()
	r := h.send(e, unitPortOut)
	if took := time.Since(start); took >= 3*time.Second {
		t.Fatalf("answered after %s: MVNO-C waits 3 to 5 seconds", took)
	}
	if r.Status != http.StatusOK || !strings.Contains(string(r.Body), domcb.DefaultPortOutUnavailableCode) {
		t.Fatalf("status %d, body %s: want the fallback %s", r.Status, r.Body, domcb.DefaultPortOutUnavailableCode)
	}
	if n := len(h.store.state.received); n != 1 {
		t.Fatalf("%d validations stored, want 1", n)
	}
}

func TestUnitAnApprovalThatCannotBeRecordedIsNotGiven(t *testing.T) {
	h := newUnit(t, &approver{})
	e := h.addEndpoint(unitToken)
	h.store.failRecord = errors.New("db down")
	r := h.send(e, unitPortOut)
	if r.Status != http.StatusOK {
		t.Fatalf("status %d — a port-out validation is always answered", r.Status)
	}
	if strings.Contains(string(r.Body), `"7A"`) {
		t.Fatalf("approved without a record: %s", r.Body)
	}
	if !strings.Contains(string(r.Body), domcb.DefaultPortOutUnavailableCode) {
		t.Fatalf("expected the fallback %s: %s", domcb.DefaultPortOutUnavailableCode, r.Body)
	}
}

// The validator is asked on behalf of the endpoint's tenant, and every
// validation is stored — a repeat is a new question, not a redelivery.
func TestUnitPortOutIsValidatedForTheEndpointsTenantAndAlwaysRecorded(t *testing.T) {
	v := &approver{}
	h := newUnit(t, v)
	e := h.addEndpoint(unitToken)
	for i := 0; i < 2; i++ {
		if r := h.send(e, unitPortOut); !strings.Contains(string(r.Body), `"7A"`) {
			t.Fatalf("validator approved, answer %s", r.Body)
		}
	}
	if v.got.TenantID != e.tenant || v.got.ConnectorID != e.connector {
		t.Fatalf("validator asked for %s/%s, want %s/%s", v.got.TenantID, v.got.ConnectorID, e.tenant, e.connector)
	}
	if n := len(h.store.state.received); n != 2 {
		t.Fatalf("each validation must be recorded: %d rows", n)
	}
	for _, rec := range h.store.state.received {
		if strings.Contains(string(rec.PayloadJSON), "9710") {
			t.Fatal("the port-out password was stored")
		}
	}
	for _, ev := range h.store.state.events {
		if strings.Contains(ev.PayloadJSON, "9710") {
			t.Fatal("the port-out password was published")
		}
	}
}

// A callback with the right secret from an address not on the allowlist is
// MVNOC sending from somewhere we do not know, or a leaked secret: it is
// counted so it alerts. A wrong secret is not — anyone can send one. Neither
// stores the body, and failing to count never changes the answer.
func TestUnitRefusedSourceIsCountedAndProbesAreNot(t *testing.T) {
	h := newUnit(t, nil)
	e := h.addEndpoint(unitToken)
	foreign := netip.MustParseAddr("198.51.100.7")
	send := func(token string, from netip.Addr) int {
		return h.uc.Receive(context.Background(), callbackUC.Inbound{EndpointID: e.id, Token: token,
			Source: from, Body: []byte(roaming)}).Status
	}

	for i := 0; i < 3; i++ {
		if got := send(unitToken, foreign); got != http.StatusForbidden {
			t.Fatalf("right secret, foreign source: %d", got)
		}
	}
	if got := send("guess", foreign); got != http.StatusUnauthorized {
		t.Fatalf("wrong secret: %d", got)
	}
	if got := send(unitToken, netip.Addr{}); got != http.StatusForbidden {
		t.Fatalf("unparseable source: %d", got)
	}

	want := map[string]int64{
		e.id + "|198.51.100.7|" + domcb.RefusalSourceNotAllowed: 3,
		e.id + "|unknown|" + domcb.RefusalSourceNotAllowed:      1,
	}
	if len(h.store.refusals) != len(want) {
		t.Fatalf("refusals = %v, want %v", h.store.refusals, want)
	}
	for k, n := range want {
		if h.store.refusals[k] != n {
			t.Errorf("%s counted %d, want %d", k, h.store.refusals[k], n)
		}
	}
	if len(h.store.state.received) != 0 {
		t.Fatal("a refused callback was stored")
	}

	h.store.failRefusal = errors.New("database down")
	if got := send(unitToken, foreign); got != http.StatusForbidden {
		t.Fatalf("a failed count changed the answer: %d", got)
	}
}

// Every port-out validation queues the customer alert with its answer (D08).
func TestUnitPortOutQueuesTheCustomerAlert(t *testing.T) {
	h := newUnit(t, &approver{})
	e := h.addEndpoint(unitToken)
	if r := h.send(e, unitPortOut); !strings.Contains(string(r.Body), `"7A"`) {
		t.Fatalf("answer %s", r.Body)
	}
	want := e.tenant + "|" + e.connector + "|7A|9098964000|8901240187144820000"
	if len(h.alerts.got) != 1 || h.alerts.got[0] != want {
		t.Fatalf("alerts %v, want [%s]", h.alerts.got, want)
	}
}

// A number is not released when its customer alert cannot be stored.
func TestUnitPortOutIsNotReleasedWithoutItsAlert(t *testing.T) {
	h := newUnit(t, &approver{})
	e := h.addEndpoint(unitToken)
	h.alerts.err = errors.New("db down")
	r := h.send(e, unitPortOut)
	if strings.Contains(string(r.Body), `"7A"`) || !strings.Contains(string(r.Body), domcb.DefaultPortOutUnavailableCode) {
		t.Fatalf("released without an alert: %s", r.Body)
	}
}

// A request that does not name the line cannot be alerted on it; a lawful
// port is still released rather than held for ever.
func TestUnitPortOutWithoutALineIsStillAnswered(t *testing.T) {
	h := newUnit(t, &approver{})
	e := h.addEndpoint(unitToken)
	h.alerts.err = linealert.ErrNoLine
	if r := h.send(e, unitPortOut); !strings.Contains(string(r.Body), `"7A"`) {
		t.Fatalf("a lawful port was held: %s", r.Body)
	}
}
