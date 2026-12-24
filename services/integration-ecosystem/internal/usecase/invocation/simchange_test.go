package invocation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// simInterp is a provider whose "swap_sim" operation changes a line's SIM and
// whose bodies name subscribers as {"msisdn": ...}.
type simInterp struct{ unreadable bool }

func (simInterp) PrepareBody(_ string, b []byte) ([]byte, string, error) { return b, "", nil }
func (simInterp) Interpret(context.Context, *connector.Connector, *capability.Operation, int, []byte, bool) resultcode.Interpretation {
	return resultcode.Interpretation{Outcome: "SUCCESS"}
}
func (simInterp) Mutates(*capability.Operation) bool       { return true }
func (simInterp) Effect(*capability.Operation) string      { return "write" }
func (simInterp) ChangesSIM(op *capability.Operation) bool { return op.OperationName == "swap_sim" }
func (s simInterp) Subscribers(body []byte) ([]guardrail.SubscriberRef, bool) {
	if s.unreadable {
		return nil, false
	}
	if string(body) == `{"iccid":"8901"}` {
		return []guardrail.SubscriberRef{{Type: guardrail.IdentifierICCID, Value: "8901"}}, true
	}
	return []guardrail.SubscriberRef{{Type: guardrail.IdentifierMSISDN, Value: "6465550100"},
		{Type: guardrail.IdentifierICCID, Value: "8901"}}, true
}

func (simInterp) SIMChangeLine(body []byte) (string, string, bool) {
	var b struct{ MSISDN, ICCID string }
	if json.Unmarshal(body, &b) != nil || b.MSISDN == "" || b.ICCID == "" {
		return "", "", false
	}
	return b.MSISDN, b.ICCID, true
}

// fakeSIMAlerts records the SIM-change alerts queued.
type fakeSIMAlerts struct {
	got []string
	err error
}

func (f *fakeSIMAlerts) AlertSIMChange(_ context.Context, _, _, _, sourceRef, decision, msisdn, iccid string) error {
	if f.err != nil {
		return f.err
	}
	f.got = append(f.got, decision+"|"+msisdn+"|"+iccid)
	return nil
}

type fakeSIMChecker struct {
	answer SIMChangeAnswer
	err    error
	asked  []string
	// confirms answers the rechecks in order; past its end a recheck is
	// allowed. confirmErr fails every recheck.
	confirms   []SIMChangeAnswer
	confirmErr error
	confirmed  []string
}

func (f *fakeSIMChecker) CheckSIMChange(_ context.Context, tenantID, connectorID, msisdn string) (SIMChangeAnswer, error) {
	f.asked = append(f.asked, tenantID+"|"+connectorID+"|"+msisdn)
	a := f.answer
	if a.Allowed && a.RequestID == "" {
		a.RequestID = "req-1"
	}
	return a, f.err
}

func (f *fakeSIMChecker) ConfirmSIMChange(_ context.Context, tenantID, requestID string) (SIMChangeAnswer, error) {
	f.confirmed = append(f.confirmed, tenantID+"|"+requestID)
	if f.confirmErr != nil {
		return SIMChangeAnswer{}, f.confirmErr
	}
	if n := len(f.confirmed); n <= len(f.confirms) {
		return f.confirms[n-1], nil
	}
	return SIMChangeAnswer{Allowed: true, RequestID: requestID}, nil
}

func simHarness(t *testing.T, opName string, interp simInterp, checker SIMChangeChecker) (*harness, *atomic.Int32) {
	return simHarnessAlerts(t, opName, interp, checker, &fakeSIMAlerts{})
}

func simHarnessAlerts(t *testing.T, opName string, interp simInterp, checker SIMChangeChecker, alerts SIMChangeAlerts) (*harness, *atomic.Int32) {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	conn := activeConnector(srv.URL)
	conn.ProviderName = "simprov"
	op := certifiedOp(false)
	op.OperationName, op.HTTPMethod = opName, http.MethodPut
	opts := Options{Interpreters: map[string]ResponseInterpreter{"simprov": interp}, LineAlerts: alerts}
	if checker != nil {
		opts.SIMChanges = checker
	}
	return newHarness(t, conn, op, opts), &sent
}

func TestUnitSIMChangeIsCheckedBeforeAnythingIsSent(t *testing.T) {
	cases := []struct {
		name    string
		op      string
		interp  simInterp
		checker *fakeSIMChecker
		body    string
		wantErr error
		sent    int32
	}{
		{"unlocked line is sent", "swap_sim", simInterp{}, &fakeSIMChecker{answer: SIMChangeAnswer{Allowed: true}}, `{"msisdn":"6465550100","iccid":"8901"}`, nil, 1},
		{"locked line is refused", "swap_sim", simInterp{}, &fakeSIMChecker{answer: SIMChangeAnswer{Reason: "SIM_CHANGE_LOCKED"}}, `{"msisdn":"6465550100"}`, ErrSIMChangeDenied, 0},
		{"checker failure is refused", "swap_sim", simInterp{}, &fakeSIMChecker{err: errors.New("down")}, `{"msisdn":"6465550100"}`, ErrSIMChangeCheckUnavailable, 0},
		{"no checker configured is refused", "swap_sim", simInterp{}, nil, `{"msisdn":"6465550100"}`, ErrSIMChangeCheckUnavailable, 0},
		{"no msisdn in the request is refused", "swap_sim", simInterp{}, &fakeSIMChecker{answer: SIMChangeAnswer{Allowed: true}}, `{"iccid":"8901"}`, ErrSIMChangeUnverifiable, 0},
		{"unreadable request is refused", "swap_sim", simInterp{unreadable: true}, &fakeSIMChecker{answer: SIMChangeAnswer{Allowed: true}}, `{`, ErrSIMChangeUnverifiable, 0},
		{"other writes are not checked", "plan_change", simInterp{}, nil, `{"msisdn":"6465550100"}`, nil, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var checker SIMChangeChecker
			if c.checker != nil {
				checker = c.checker
			}
			h, sent := simHarness(t, c.op, c.interp, checker)
			res, err := h.uc.Invoke(context.Background(), Request{ConnectorID: "11111111-1111-1111-1111-111111111111",
				Operation: c.op, Body: []byte(c.body)})
			if c.wantErr == nil && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if c.wantErr != nil && !errors.Is(err, c.wantErr) {
				t.Fatalf("error %v, want %v", err, c.wantErr)
			}
			if sent.Load() != c.sent {
				t.Fatalf("requests sent to the carrier: %d, want %d", sent.Load(), c.sent)
			}
			if c.wantErr != nil && (res == nil || res.Outcome != invocation.OutcomeRejected) {
				t.Fatalf("a refused SIM change must be on the ledger as REJECTED: %+v", res)
			}
			if c.checker != nil && c.wantErr == nil && c.op == "swap_sim" &&
				(len(c.checker.asked) != 1 || c.checker.asked[0] != "22222222-2222-2222-2222-222222222222|11111111-1111-1111-1111-111111111111|6465550100") {
				t.Fatalf("asked %v", c.checker.asked)
			}
		})
	}
}

type opsRepo struct {
	fakeOperationRepo
	ops []capability.Operation
}

func (o *opsRepo) ListByConnector(context.Context, string) ([]capability.Operation, error) {
	return o.ops, nil
}

type outcomeLedger struct {
	fakeLedger
	rows  []invocation.OutcomeRow
	asked []invocation.OperationRef
}

func (l *outcomeLedger) OutcomesForOperations(_ context.Context, _ string, ops []invocation.OperationRef, _, _ time.Time) ([]invocation.OutcomeRow, error) {
	l.asked = ops
	return l.rows, nil
}

func TestUnitSIMChangeOutcomesCountsOnlySIMChangeOperations(t *testing.T) {
	conn := activeConnector("http://unused")
	conn.ProviderName = "simprov"
	ledger := &outcomeLedger{rows: []invocation.OutcomeRow{
		{InvocationID: "i1", Outcome: invocation.OutcomeSuccess},
		{InvocationID: "i2", Outcome: invocation.OutcomeRejected, ErrorSummary: ErrSIMChangeDenied.Error() + " (SIM_CHANGE_LOCKED)"},
		{InvocationID: "i3", Outcome: invocation.OutcomeRejected, ErrorSummary: "operation not certified"},
		{InvocationID: "i4", Outcome: invocation.OutcomeProviderError},
		{InvocationID: "i5", Outcome: invocation.OutcomeOutcomeUnknown},
	}}
	ops := &opsRepo{ops: []capability.Operation{{OperationName: "swap_sim"}, {OperationName: "plan_change"}}}
	uc := NewUsecase(&fakeConnectorRepo{conn: conn}, ops, ledger, &fakeResolver{}, &fakeDLQ{}, NewRateLimiter(), &http.Client{},
		nil, Options{Interpreters: map[string]ResponseInterpreter{"simprov": simInterp{}}}, func() string { return "x" })
	ctx := context.WithValue(context.Background(), postgres.TenantIDKey, conn.TenantID)
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	if _, err := uc.(OutcomeReporter).SIMChangeOutcomes(ctx, from, from); !errors.Is(err, ErrInvalidPeriod) {
		t.Fatalf("empty period: %v", err)
	}
	out, err := uc.(OutcomeReporter).SIMChangeOutcomes(ctx, from, from.AddDate(0, 1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(ledger.asked) != 1 || ledger.asked[0].OperationName != "swap_sim" || ledger.asked[0].ConnectorID != conn.ConnectorID {
		t.Fatalf("asked for %+v", ledger.asked)
	}
	if out.Attempts != 5 || out.Succeeded != 1 || out.RefusedByProtection != 1 || out.Failed != 2 || out.Pending != 1 ||
		len(out.InvocationIDs) != 5 || out.ByOutcome[invocation.OutcomeRejected] != 2 {
		t.Fatalf("%+v", out)
	}
}

type noRatePolicies struct{}

func (noRatePolicies) List(context.Context, string) ([]guardrail.RatePolicy, error) { return nil, nil }
func (noRatePolicies) Upsert(context.Context, string, string, guardrail.RatePolicy) (*guardrail.RatePolicy, error) {
	return nil, nil
}
func (noRatePolicies) Remove(context.Context, string, string, string) error { return nil }

type noLimit struct{}

func (noLimit) Reserve(context.Context, []guardrail.Reservation) error { return nil }

type openChanges struct{ open bool }

func (o openChanges) OpenOnLine(context.Context, string, []guardrail.SubscriberKey) (bool, error) {
	return o.open, nil
}

func TestUnitAWriteWaitsForAnOpenManualPortalChange(t *testing.T) {
	h, err := guardrail.NewHasher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	for _, open := range []bool{true, false} {
		var sent atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			sent.Add(1)
			_, _ = w.Write([]byte(`{}`))
		}))
		conn := activeConnector(srv.URL)
		conn.ProviderName = "simprov"
		op := certifiedOp(false)
		op.OperationName, op.HTTPMethod = "plan_change", http.MethodPut
		hn := newHarness(t, conn, op, Options{Interpreters: map[string]ResponseInterpreter{"simprov": simInterp{}},
			Guardrails: &Guardrails{Hasher: h, RatePolicies: noRatePolicies{}, Limiter: noLimit{}, ManualChanges: openChanges{open: open}}})
		_, err := hn.uc.Invoke(context.Background(), Request{ConnectorID: conn.ConnectorID, Operation: "plan_change",
			Body: []byte(`{"msisdn":"6465550100"}`)})
		srv.Close()
		if open && (!errors.Is(err, ErrManualChangeOpen) || sent.Load() != 0) {
			t.Fatalf("open change: err %v, sent %d", err, sent.Load())
		}
		if !open && (err != nil || sent.Load() != 1) {
			t.Fatalf("no open change: err %v, sent %d", err, sent.Load())
		}
	}
}

// The customer is alerted to every SIM-change request, refused ones included,
// and an allowed change is not sent when its alert cannot be queued (D08).
func TestUnitSIMChangeAlertsTheCustomerFirst(t *testing.T) {
	body := []byte(`{"msisdn":"6465550100","iccid":"8901"}`)
	req := Request{ConnectorID: "11111111-1111-1111-1111-111111111111", Operation: "swap_sim", Body: body}

	alerts := &fakeSIMAlerts{}
	h, sent := simHarnessAlerts(t, "swap_sim", simInterp{}, &fakeSIMChecker{answer: SIMChangeAnswer{Allowed: true}}, alerts)
	if _, err := h.uc.Invoke(context.Background(), req); err != nil || sent.Load() != 1 {
		t.Fatalf("allowed change: err %v sent %d", err, sent.Load())
	}
	if len(alerts.got) != 1 || alerts.got[0] != "ALLOWED|6465550100|8901" {
		t.Fatalf("alerts %v", alerts.got)
	}

	alerts = &fakeSIMAlerts{}
	h, _ = simHarnessAlerts(t, "swap_sim", simInterp{}, &fakeSIMChecker{answer: SIMChangeAnswer{Reason: "SIM_CHANGE_LOCKED"}}, alerts)
	if _, err := h.uc.Invoke(context.Background(), req); !errors.Is(err, ErrSIMChangeDenied) {
		t.Fatalf("locked change: %v", err)
	}
	if len(alerts.got) != 1 || alerts.got[0] != "REFUSED|6465550100|8901" {
		t.Fatalf("a refused request must be alerted too: %v", alerts.got)
	}

	h, sent = simHarnessAlerts(t, "swap_sim", simInterp{}, &fakeSIMChecker{answer: SIMChangeAnswer{Allowed: true}},
		&fakeSIMAlerts{err: errors.New("db down")})
	if _, err := h.uc.Invoke(context.Background(), req); !errors.Is(err, ErrSIMChangeAlertUnavailable) || sent.Load() != 0 {
		t.Fatalf("no alert, still sent: err %v sent %d", err, sent.Load())
	}

	h, sent = simHarnessAlerts(t, "swap_sim", simInterp{}, &fakeSIMChecker{answer: SIMChangeAnswer{Allowed: true}}, nil)
	if _, err := h.uc.Invoke(context.Background(), req); !errors.Is(err, ErrSIMChangeAlertUnavailable) || sent.Load() != 0 {
		t.Fatalf("no alert queue configured, still sent: err %v sent %d", err, sent.Load())
	}
}

// D08 A4 simulation: the line's SIM-change lock is turned on after the check
// and before the carrier call (for example during login). The recheck right
// before the send stops it; nothing reaches the carrier.
func TestUnitSIMChangeLockedAfterTheCheckIsNotSent(t *testing.T) {
	body := []byte(`{"msisdn":"6465550100","iccid":"8901"}`)
	locked := SIMChangeAnswer{Reason: "SIM_CHANGE_LOCKED"}
	cases := []struct {
		name    string
		checker SIMChangeChecker
		wantErr error
		sent    int32
	}{
		{"lock still off at the send", &fakeSIMChecker{answer: SIMChangeAnswer{Allowed: true}}, nil, 1},
		{"lock turned on before the send", &fakeSIMChecker{answer: SIMChangeAnswer{Allowed: true}, confirms: []SIMChangeAnswer{locked}}, ErrSIMChangeDenied, 0},
		{"recheck cannot be made", &fakeSIMChecker{answer: SIMChangeAnswer{Allowed: true}, confirmErr: errors.New("down")}, ErrSIMChangeCheckUnavailable, 0},
		{"check returned no request id", noIDChecker{}, ErrSIMChangeCheckUnavailable, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, sent := simHarness(t, "swap_sim", simInterp{}, c.checker)
			res, err := h.uc.Invoke(context.Background(), Request{ConnectorID: "11111111-1111-1111-1111-111111111111",
				Operation: "swap_sim", Body: body})
			if c.wantErr == nil && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if c.wantErr != nil && !errors.Is(err, c.wantErr) {
				t.Fatalf("error %v, want %v", err, c.wantErr)
			}
			if sent.Load() != c.sent {
				t.Fatalf("requests sent to the carrier: %d, want %d", sent.Load(), c.sent)
			}
			// The FCC record counts a refusal by its error text.
			if c.wantErr != nil && (res == nil || res.Outcome != invocation.OutcomeRejected ||
				!strings.HasPrefix(err.Error(), simChangeRefusalPrefix)) {
				t.Fatalf("must be REJECTED and counted as refused by protection: %+v, %v", res, err)
			}
		})
	}
}

type noIDChecker struct{}

func (noIDChecker) CheckSIMChange(context.Context, string, string, string) (SIMChangeAnswer, error) {
	return SIMChangeAnswer{Allowed: true}, nil
}
func (noIDChecker) ConfirmSIMChange(context.Context, string, string) (SIMChangeAnswer, error) {
	return SIMChangeAnswer{Allowed: true}, nil
}

// D08 A4 simulation: the carrier refuses the bearer token (401), the platform
// logs in again, and the lock is turned on during that second login. The
// resend is stopped by its own recheck; the 401 (nothing done) stands.
func TestUnitSIMChangeResendAfterReloginIsRechecked(t *testing.T) {
	for name, c := range map[string]struct {
		confirms []SIMChangeAnswer
		hits     int32
		status   int
	}{
		"lock still off: resent":         {nil, 2, http.StatusOK},
		"lock turned on: resend stopped": {[]SIMChangeAnswer{{Allowed: true}, {Reason: "SIM_CHANGE_LOCKED"}}, 1, http.StatusUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newBusinessServer(t, 1, false)
			conn := connectorWithAuth(srv.URL, "JWT_PASSWORD_GRANT")
			conn.ProviderName = "simprov"
			op := certifiedOp(false)
			op.OperationName, op.HTTPMethod = "swap_sim", http.MethodPut
			checker := &fakeSIMChecker{answer: SIMChangeAnswer{Allowed: true}, confirms: c.confirms}
			h := newHarness(t, conn, op, Options{Tokens: &fakeTokenSource{prefix: "jwt"},
				Interpreters: map[string]ResponseInterpreter{"simprov": simInterp{}},
				LineAlerts:   &fakeSIMAlerts{}, SIMChanges: checker})
			res, _ := h.uc.Invoke(context.Background(), Request{ConnectorID: "11111111-1111-1111-1111-111111111111",
				Operation: "swap_sim", Body: []byte(`{"msisdn":"6465550100","iccid":"8901"}`)})
			if n := srv.hits.Load(); n != c.hits || res == nil || res.Status != c.status {
				t.Fatalf("carrier calls %d, result %+v; want %d calls, status %d", n, res, c.hits, c.status)
			}
			if len(checker.confirmed) != 2 {
				t.Fatalf("rechecks %v, want one before each send", checker.confirmed)
			}
		})
	}
}

// D08 A4 simulation: the carrier does not answer a SIM change in time. It is
// sent once, never retried (a write may already have happened), and recorded
// as OUTCOME_UNKNOWN, which the FCC record counts as pending until reconciled.
func TestUnitSIMChangeTimeoutIsSentOnceAndLeftUnknown(t *testing.T) {
	var sent atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	conn := activeConnector(srv.URL)
	conn.ProviderName, conn.TimeoutMs = "simprov", 50
	op := certifiedOp(true) // marked retryable: a write must still go once
	op.OperationName, op.HTTPMethod = "swap_sim", http.MethodPut
	checker := &fakeSIMChecker{answer: SIMChangeAnswer{Allowed: true}}
	h := newHarness(t, conn, op, Options{Interpreters: map[string]ResponseInterpreter{"simprov": simInterp{}},
		LineAlerts: &fakeSIMAlerts{}, SIMChanges: checker, MaxAttempts: 3})

	res, _ := h.uc.Invoke(context.Background(), Request{ConnectorID: "11111111-1111-1111-1111-111111111111",
		Operation: "swap_sim", Body: []byte(`{"msisdn":"6465550100","iccid":"8901"}`)})
	if sent.Load() != 1 {
		t.Fatalf("carrier calls %d, want exactly 1", sent.Load())
	}
	if res == nil || res.Outcome != invocation.OutcomeOutcomeUnknown {
		t.Fatalf("result %+v, want OUTCOME_UNKNOWN", res)
	}
	if len(checker.confirmed) != 1 {
		t.Fatalf("rechecks %v, want one before the only send", checker.confirmed)
	}
}
