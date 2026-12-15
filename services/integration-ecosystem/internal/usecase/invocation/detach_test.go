package invocation

// A caller that goes away — a client disconnect, or a deploy cutting the HTTP
// drain short (G8 restart behaviour) — must not change what a provider call
// did or whether the ledger knows about it.
//
//   - A write already sent runs to its own timeout: cancelling it cannot undo
//     it at the provider, it can only turn a known answer into
//     OUTCOME_UNKNOWN (INT-API-016).
//   - The ledger row is written whatever happened to the caller. pgx refuses
//     a cancelled context, so a row written on the caller's context is lost
//     exactly when it matters: the provider acted and nothing here says so.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/invocation"
)

// ctxLedger refuses a cancelled context, as the Postgres ledger does.
type ctxLedger struct {
	mu      sync.Mutex
	records []invocation.Record
}

func (l *ctxLedger) Create(ctx context.Context, r *invocation.Record) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, *r)
	return nil
}

func (l *ctxLedger) List(context.Context, string, int) ([]invocation.Record, error) { return nil, nil }

func (l *ctxLedger) all() []invocation.Record {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]invocation.Record(nil), l.records...)
}

// slowProvider signals when a request arrives and answers 200 only when told.
type slowProvider struct {
	received chan struct{}
	release  chan struct{}
	srv      *httptest.Server
}

func newSlowProvider(t *testing.T) *slowProvider {
	t.Helper()
	p := &slowProvider{received: make(chan struct{}, 1), release: make(chan struct{})}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		p.received <- struct{}{}
		<-p.release
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(func() {
		select {
		case <-p.release:
		default:
			close(p.release)
		}
		p.srv.Close()
	})
	return p
}

func detachHarness(t *testing.T, url string, retryable bool) (Usecase, *ctxLedger) {
	t.Helper()
	ledger := &ctxLedger{}
	h := newHarness(t, activeConnector(url), certifiedOp(retryable), Options{})
	caller := h.uc.(asCaller)
	caller.Usecase.(*usecase).ledger = ledger
	return caller, ledger
}

// cancelWhileWithProvider starts a call, cancels its context once the provider
// has the request, then lets the provider answer.
func cancelWhileWithProvider(t *testing.T, uc Usecase, p *slowProvider) (*Result, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	type out struct {
		res *Result
		err error
	}
	done := make(chan out, 1)
	go func() {
		res, err := uc.Invoke(ctx, Request{ConnectorID: "11111111-1111-1111-1111-111111111111", Operation: "calculate_tax"})
		done <- out{res, err}
	}()
	select {
	case <-p.received:
	case <-time.After(2 * time.Second):
		t.Fatal("the request never reached the provider")
	}
	cancel()
	time.Sleep(50 * time.Millisecond) // let a cancellation, if honoured, abort the call
	close(p.release)
	select {
	case o := <-done:
		return o.res, o.err
	case <-time.After(3 * time.Second):
		t.Fatal("the call did not finish")
		return nil, nil
	}
}

func TestAWriteAlreadySentRunsToItsAnswerWhenTheCallerGoesAway(t *testing.T) {
	p := newSlowProvider(t)
	uc, ledger := detachHarness(t, p.srv.URL, false) // non-retryable: a write

	res, err := cancelWhileWithProvider(t, uc, p)
	if err != nil {
		t.Fatalf("the write's own answer was a 200, got error %v", err)
	}
	if res.Outcome != invocation.OutcomeSuccess {
		t.Fatalf("the caller leaving turned a known answer into %s", res.Outcome)
	}
	recs := ledger.all()
	if len(recs) != 1 || recs[0].Outcome != invocation.OutcomeSuccess {
		t.Fatalf("the ledger must hold the write's real outcome: %+v", recs)
	}
}

// A read may be abandoned — nothing changed at the provider — but the
// attempt is still recorded.
func TestAnAbandonedReadIsStillRecorded(t *testing.T) {
	p := newSlowProvider(t)
	uc, ledger := detachHarness(t, p.srv.URL, true) // retryable: a read

	res, _ := cancelWhileWithProvider(t, uc, p)
	if res == nil {
		t.Fatal("no result")
	}
	recs := ledger.all()
	if len(recs) != 1 {
		t.Fatalf("an abandoned read left %d ledger rows, want 1", len(recs))
	}
	if recs[0].Outcome == invocation.OutcomeSuccess {
		t.Fatalf("an abandoned read must not be recorded as a success: %+v", recs[0])
	}
}

// A caller that has already gone before anything is sent is refused without
// dispatch: detaching starts at the provider, not before.
func TestACallerGoneBeforeDispatchSendsNothing(t *testing.T) {
	p := newSlowProvider(t)
	uc, _ := detachHarness(t, p.srv.URL, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = uc.Invoke(ctx, Request{ConnectorID: "11111111-1111-1111-1111-111111111111", Operation: "calculate_tax"})
	select {
	case <-p.received:
		t.Fatal("a request was sent for a caller that had already gone")
	case <-time.After(100 * time.Millisecond):
	}
}
