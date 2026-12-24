package invocation

// D08 event traces for SIM-change requests (Closure 04 C04-01). A SIM change
// starts in ZoikoNex (agent, customer journey or automation) and goes to the
// carrier through this gateway. Each trace shows, for every outcome, that the
// customer alert is queued before anything is sent, that the lock is
// rechecked right before the send, and that a refused or doubtful request
// never reaches the carrier. Write the traces with D08_TRACE_DIR set.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/testsupport/d08trace"
)

// traceChecker stands in for customer-account's SIM-change check and recheck.
type traceChecker struct {
	check, recheck SIMChangeAnswer
	checkErr       error
	tr             *d08trace.Trace
}

func (c *traceChecker) CheckSIMChange(_ context.Context, _, _, msisdn string) (SIMChangeAnswer, error) {
	c.tr.Add("line protection asked", "customer-account checks the SIM-change lock for the line ending "+msisdn[len(msisdn)-4:])
	if c.checkErr != nil {
		c.tr.Add("line protection unavailable", c.checkErr.Error())
		return SIMChangeAnswer{}, c.checkErr
	}
	a := c.check
	if a.Allowed {
		a.RequestID = "req-1"
		c.tr.Add("line protection answered", "ALLOWED")
	} else {
		c.tr.Add("line protection answered", "DENIED "+a.Reason)
	}
	return a, nil
}

func (c *traceChecker) ConfirmSIMChange(_ context.Context, _, id string) (SIMChangeAnswer, error) {
	if c.recheck.Allowed {
		c.tr.Add("lock rechecked before the send", "ALLOWED ("+id+")")
	} else {
		c.tr.Add("lock rechecked before the send", "DENIED "+c.recheck.Reason)
	}
	return c.recheck, nil
}

// traceSIMAlerts stands in for the alert queue; one alert per request, as the
// real queue keeps it.
type traceSIMAlerts struct {
	err  error
	tr   *d08trace.Trace
	mu   sync.Mutex
	seen map[string]bool
}

func (a *traceSIMAlerts) AlertSIMChange(_ context.Context, _, _, _, sourceRef, decision, msisdn, _ string) error {
	if a.err != nil {
		a.tr.Add("customer alert not queued", a.err.Error())
		return a.err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.seen[sourceRef] {
		a.tr.Add("customer alert already queued", "same request ("+sourceRef+"), not queued twice")
		return nil
	}
	a.seen[sourceRef] = true
	a.tr.Add("customer alert queued", "SMS to the line ending "+msisdn[len(msisdn)-4:]+", request "+decision)
	return nil
}

// memKeys is an in-memory Idempotency-Key store with the real store's rules.
type memKeys struct {
	mu     sync.Mutex
	claims map[string]*invocation.KeyClaim
}

func (m *memKeys) Claim(_ context.Context, connectorID, key, fp string) (*invocation.KeyClaim, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.claims[connectorID+key]; ok {
		cp := *c
		return &cp, nil
	}
	m.claims[connectorID+key] = &invocation.KeyClaim{Fingerprint: fp, State: "IN_FLIGHT", CreatedAt: time.Now()}
	return nil, nil
}
func (m *memKeys) Complete(_ context.Context, connectorID, key, id string, res []byte, msg string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.claims[connectorID+key]
	c.State, c.InvocationID, c.ResultJSON, c.ErrorMessage = invocation.KeyCompleted, id, res, msg
	return nil
}
func (m *memKeys) Release(_ context.Context, connectorID, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.claims, connectorID+key)
	return nil
}

func simTraceHarness(t *testing.T, tr *d08trace.Trace, checker SIMChangeChecker, alerts *traceSIMAlerts, keys invocation.KeyStore) *harness {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		tr.Add("SIM change reached the carrier", "PUT /subscriber/sim_change")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	conn := activeConnector(srv.URL)
	conn.ProviderName = "simprov"
	op := certifiedOp(false)
	op.OperationName, op.HTTPMethod = "swap_sim", http.MethodPut
	opts := Options{Interpreters: map[string]ResponseInterpreter{"simprov": simInterp{}}, LineAlerts: alerts, SIMChanges: checker}
	if keys != nil {
		opts.Keys = keys
	}
	return newHarness(t, conn, op, opts)
}

const traceSIMBody = `{"msisdn":"6465550100","iccid":"8901240187144820000"}`

func TestD08TraceSIMChange(t *testing.T) {
	allowed := SIMChangeAnswer{Allowed: true}
	cases := []struct {
		name           string
		check, recheck SIMChangeAnswer
		checkErr       error
		alertErr       error
		sent           bool
		alerted        bool
	}{
		{"unlocked line", allowed, allowed, nil, nil, true, true},
		{"SIM-change lock on", SIMChangeAnswer{Reason: "SIM_CHANGE_LOCKED"}, allowed, nil, nil, false, true},
		{"line not held by ZoikoNex (cannot be shown unlocked)", SIMChangeAnswer{Reason: "LINE_NOT_REGISTERED"}, allowed, nil, nil, false, true},
		{"account closed", SIMChangeAnswer{Reason: "ACCOUNT_CLOSED"}, allowed, nil, nil, false, true},
		{"line protection unavailable", allowed, allowed, errors.New("customer-account did not answer"), nil, false, true},
		{"alert cannot be queued", allowed, allowed, nil, errors.New("database down"), false, false},
		{"lock turned on before the send", allowed, SIMChangeAnswer{Reason: "SIM_CHANGE_LOCKED"}, nil, nil, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := d08trace.Start("SIM_CHANGE", c.name)
			alerts := &traceSIMAlerts{err: c.alertErr, tr: tr, seen: map[string]bool{}}
			h := simTraceHarness(t, tr, &traceChecker{check: c.check, recheck: c.recheck, checkErr: c.checkErr, tr: tr}, alerts, nil)

			tr.Add("request received", "SIM change for the line ending 0100 (ZoikoNex-originated)")
			res, err := h.uc.Invoke(context.Background(), Request{ConnectorID: "11111111-1111-1111-1111-111111111111",
				Operation: "swap_sim", Body: []byte(traceSIMBody)})
			outcome := "sent"
			if err != nil {
				outcome = "refused: " + err.Error()
			}
			tr.Add("result recorded", res.Outcome)

			if c.sent {
				tr.RequireOrder(t, "request received", "customer alert queued", "lock rechecked before the send", "SIM change reached the carrier")
			} else {
				tr.RequireAbsent(t, "SIM change reached the carrier")
				if res.Outcome != invocation.OutcomeRejected {
					t.Fatalf("a refused SIM change must be recorded REJECTED, got %s", res.Outcome)
				}
			}
			if c.alerted {
				tr.RequireOrder(t, "request received", "customer alert queued")
			} else {
				tr.RequireAbsent(t, "customer alert queued")
			}
			tr.Write(t, outcome)
		})
	}
}

// The same request sent twice (same Idempotency-Key): one alert, one carrier
// call; the second caller gets the first answer.
func TestD08TraceSIMChangeDuplicate(t *testing.T) {
	tr := d08trace.Start("SIM_CHANGE", "same request sent twice")
	alerts := &traceSIMAlerts{tr: tr, seen: map[string]bool{}}
	checker := &traceChecker{check: SIMChangeAnswer{Allowed: true}, recheck: SIMChangeAnswer{Allowed: true}, tr: tr}
	h := simTraceHarness(t, tr, checker, alerts, &memKeys{claims: map[string]*invocation.KeyClaim{}})
	var replayed bool
	for i := 0; i < 2; i++ {
		tr.Add("request received", "SIM change, Idempotency-Key key-1")
		res, err := h.uc.Invoke(context.Background(), Request{ConnectorID: "11111111-1111-1111-1111-111111111111",
			Operation: "swap_sim", Body: []byte(traceSIMBody), IdempotencyKey: "key-1"})
		if err != nil {
			t.Fatal(err)
		}
		if res.Replayed {
			replayed = true
			tr.Add("first answer returned again", "no new check, alert or carrier call")
		}
	}
	n := 0
	for _, s := range tr.Steps() {
		if s.Name == "SIM change reached the carrier" {
			n++
		}
	}
	if n != 1 || !replayed {
		t.Fatalf("carrier calls %d, replayed %v; want 1 call and the second answered from the first", n, replayed)
	}
	tr.Write(t, "one carrier call, one alert")
}
