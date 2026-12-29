package invocation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
)

// cancelInterp is simInterp with a "cancel_line" operation whose body lists the
// numbers as {"lines": [...]}.
type cancelInterp struct{ simInterp }

func (cancelInterp) CancelsLine(op *capability.Operation) bool {
	return op.OperationName == "cancel_line"
}
func (cancelInterp) CancelledLines(body []byte) ([]string, bool) {
	var b struct{ Lines []string }
	return b.Lines, json.Unmarshal(body, &b) == nil && !slices.Contains(b.Lines, "")
}

// fakeCanceller refuses the numbers in locked at the check, and every recheck
// when lockedAtSend is set.
type fakeCanceller struct {
	locked       string
	lockedAtSend bool
	err          error
	asked        []string
	confirmed    []string
}

func (f *fakeCanceller) CheckCancellation(_ context.Context, _, _, msisdn string) (LineCheckAnswer, error) {
	f.asked = append(f.asked, msisdn)
	if msisdn == f.locked {
		return LineCheckAnswer{Reason: "ACCOUNT_LOCKED", RequestID: "req-" + msisdn}, f.err
	}
	return LineCheckAnswer{Allowed: true, RequestID: "req-" + msisdn}, f.err
}

func (f *fakeCanceller) ConfirmCancellation(_ context.Context, _, id string) (LineCheckAnswer, error) {
	f.confirmed = append(f.confirmed, id)
	return LineCheckAnswer{Allowed: !f.lockedAtSend, Reason: "ACCOUNT_LOCKED", RequestID: id}, nil
}

// 47 CFR 64.6402(k): a cancellation reaches the carrier only when every line in
// it is allowed, at the check and again at the send.
func TestUnitCancellationIsCheckedForEveryLine(t *testing.T) {
	const one, two = "6465550100", "6465550101"
	both := `{"lines":["` + one + `","` + two + `"]}`
	cases := []struct {
		name      string
		op, body  string
		checker   *fakeCanceller
		want      error
		sent      int32
		asked     int
		confirmed int
	}{
		{"every line allowed", "cancel_line", both, &fakeCanceller{}, nil, 1, 2, 2},
		{"one locked line refuses the batch", "cancel_line", both, &fakeCanceller{locked: two}, ErrCancellationDenied, 0, 2, 0},
		{"locked during login", "cancel_line", both, &fakeCanceller{lockedAtSend: true}, ErrCancellationDenied, 0, 2, 1},
		{"no answer", "cancel_line", both, &fakeCanceller{err: errors.New("down")}, ErrCancellationCheckUnavailable, 0, 1, 0},
		{"not configured", "cancel_line", both, nil, ErrCancellationCheckUnavailable, 0, 0, 0},
		{"a line without its number", "cancel_line", `{"lines":["` + one + `",""]}`, &fakeCanceller{}, ErrCancellationUnverifiable, 0, 0, 0},
		{"no line named", "cancel_line", `{}`, &fakeCanceller{}, ErrCancellationUnverifiable, 0, 0, 0},
		{"another operation is not checked", "suspend_line", both, &fakeCanceller{locked: one}, nil, 1, 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var sent atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				sent.Add(1)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()
			conn := activeConnector(srv.URL)
			conn.ProviderName = "simprov"
			op := certifiedOp(false)
			op.OperationName, op.HTTPMethod = c.op, http.MethodPut
			opts := Options{Interpreters: map[string]ResponseInterpreter{"simprov": cancelInterp{}}}
			if c.checker != nil {
				opts.Cancellations = c.checker
			}
			h := newHarness(t, conn, op, opts)
			res, err := h.uc.Invoke(context.Background(), Request{ConnectorID: "11111111-1111-1111-1111-111111111111",
				Operation: c.op, Body: []byte(c.body)})
			if (c.want == nil && err != nil) || (c.want != nil && !errors.Is(err, c.want)) {
				t.Fatalf("err %v, want %v", err, c.want)
			}
			if c.want != nil && (res == nil || res.Outcome != invocation.OutcomeRejected) {
				t.Fatalf("a refused cancellation must be on the ledger as REJECTED: %+v", res)
			}
			if sent.Load() != c.sent {
				t.Fatalf("%d calls reached the carrier, want %d", sent.Load(), c.sent)
			}
			if c.checker != nil && (len(c.checker.asked) != c.asked || len(c.checker.confirmed) != c.confirmed) {
				t.Errorf("asked %v confirmed %v", c.checker.asked, c.checker.confirmed)
			}
			if err != nil && (strings.Contains(err.Error(), one) || strings.Contains(err.Error(), two)) {
				t.Errorf("the error carries a number: %v", err)
			}
		})
	}
}
