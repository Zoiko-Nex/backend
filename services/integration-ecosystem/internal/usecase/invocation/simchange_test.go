package invocation

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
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

type fakeSIMChecker struct {
	answer SIMChangeAnswer
	err    error
	asked  []string
}

func (f *fakeSIMChecker) CheckSIMChange(_ context.Context, tenantID, connectorID, msisdn string) (SIMChangeAnswer, error) {
	f.asked = append(f.asked, tenantID+"|"+connectorID+"|"+msisdn)
	return f.answer, f.err
}

func simHarness(t *testing.T, opName string, interp simInterp, checker SIMChangeChecker) (*harness, *atomic.Int32) {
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
	opts := Options{Interpreters: map[string]ResponseInterpreter{"simprov": interp}}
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
		{"unlocked line is sent", "swap_sim", simInterp{}, &fakeSIMChecker{answer: SIMChangeAnswer{Allowed: true}}, `{"msisdn":"6465550100"}`, nil, 1},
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
