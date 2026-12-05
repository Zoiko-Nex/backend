package invocation

// The gateway's use of the circuit breaker and bulkhead (Options.Breakers).
// The breaker's own state machine — opening at ≥50% over 20 with 10
// observations, half-open probes, cooldown doubling, both bulkheads — is
// tested in domain/webhook. These pin what the gateway feeds it and what it
// does with a refusal.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	domwh "zoikonex/integration-ecosystem/internal/domain/webhook"
)

// observationsToOpen is the breaker's minimum sample (domain/webhook).
const observationsToOpen = 10

type countingServer struct {
	calls  atomic.Int32
	status atomic.Int32
	srv    *httptest.Server
}

func newCountingServer(t *testing.T, status int) *countingServer {
	t.Helper()
	c := &countingServer{}
	c.status.Store(int32(status))
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		c.calls.Add(1)
		w.WriteHeader(int(c.status.Load()))
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func breakerHarness(t *testing.T, url string, op *capability.Operation, opts Options) *harness {
	t.Helper()
	if opts.Breakers == nil {
		opts.Breakers = domwh.NewBreakerRegistry(10, 50)
	}
	return newHarness(t, activeConnector(url), op, opts)
}

func (h *harness) call(t *testing.T) (*Result, error) {
	t.Helper()
	return h.uc.Invoke(context.Background(), Request{ConnectorID: "11111111-1111-1111-1111-111111111111", Operation: "calculate_tax"})
}

func TestBreakerOpensOnProviderFailuresAndRefusesBeforeDispatch(t *testing.T) {
	p := newCountingServer(t, http.StatusServiceUnavailable)
	h := breakerHarness(t, p.srv.URL, certifiedOp(false), Options{})

	for i := 0; i < observationsToOpen; i++ {
		if _, err := h.call(t); errors.Is(err, ErrProviderSuspended) {
			t.Fatalf("suspended after only %d failures", i)
		}
	}
	res, err := h.call(t)
	if !errors.Is(err, ErrProviderSuspended) {
		t.Fatalf("after %d consecutive 503s the next call should be suspended, got %v", observationsToOpen, err)
	}
	if got := p.calls.Load(); got != observationsToOpen {
		t.Fatalf("a suspended call reached the provider: %d calls", got)
	}
	if res.Outcome != invocation.OutcomeRejected || res.Attempts != 0 {
		t.Fatalf("a suspended call must be REJECTED with no attempt, got %s / %d", res.Outcome, res.Attempts)
	}
	last := h.ledger.records[len(h.ledger.records)-1]
	if last.Outcome != invocation.OutcomeRejected || last.ErrorSummary == "" {
		t.Fatalf("the suspension is not on the ledger: %+v", last)
	}
}

// One bad caller must not suspend a partner for every tenant: a 4xx is the
// provider correctly refusing a request.
func TestClientErrorsNeverOpenTheBreaker(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusNotFound,
		http.StatusConflict, http.StatusUnprocessableEntity} {
		p := newCountingServer(t, status)
		h := breakerHarness(t, p.srv.URL, certifiedOp(false), Options{})
		for i := 0; i < 2*observationsToOpen; i++ {
			if _, err := h.call(t); errors.Is(err, ErrProviderSuspended) {
				t.Fatalf("HTTP %d suspended the provider after %d calls", status, i)
			}
		}
	}
}

// Every transient class of ED-2026-08 §8.3 counts.
func TestTransientStatusesOpenTheBreaker(t *testing.T) {
	for _, status := range []int{http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusBadGateway, http.StatusGatewayTimeout} {
		p := newCountingServer(t, status)
		h := breakerHarness(t, p.srv.URL, certifiedOp(false), Options{})
		for i := 0; i < observationsToOpen; i++ {
			_, _ = h.call(t)
		}
		if _, err := h.call(t); !errors.Is(err, ErrProviderSuspended) {
			t.Errorf("HTTP %d did not open the breaker: %v", status, err)
		}
	}
}

// classedInterpreter reads every answer as one result class, as the Nexus
// interpreter does for HTTP 200 bodies.
type classedInterpreter struct{ class resultcode.Class }

func (classedInterpreter) PrepareBody(_ string, b []byte) ([]byte, string, error) { return b, "", nil }
func (c classedInterpreter) Interpret(context.Context, *connector.Connector, *capability.Operation, int, []byte, bool) resultcode.Interpretation {
	return resultcode.Interpretation{Class: c.class, Outcome: invocation.OutcomeProviderRejected}
}
func (classedInterpreter) Mutates(*capability.Operation) bool { return true }

// Nexus answers everything with HTTP 200. A T-Mobile refusal is a healthy
// provider; a T-Mobile timeout (GENS-0403, TRANSIENT) is not.
func TestInterpretedAnswersCountByClassNotByStatus(t *testing.T) {
	cases := map[resultcode.Class]bool{ // class → opens the breaker
		resultcode.ClassBusinessRejection: false,
		resultcode.ClassNotFound:          false,
		resultcode.ClassUnmapped:          false,
		resultcode.ClassTransient:         true,
		resultcode.ClassProviderFault:     true,
		resultcode.ClassRateLimited:       true,
	}
	for class, opens := range cases {
		p := newCountingServer(t, http.StatusOK)
		conn := activeConnector(p.srv.URL)
		h := breakerHarness(t, p.srv.URL, certifiedOp(false), Options{
			Interpreters: map[string]ResponseInterpreter{conn.ProviderName: classedInterpreter{class}},
		})
		for i := 0; i < observationsToOpen; i++ {
			_, _ = h.call(t)
		}
		_, err := h.call(t)
		if got := errors.Is(err, ErrProviderSuspended); got != opens {
			t.Errorf("class %s: suspended=%v, want %v", class, got, opens)
		}
	}
}

// A provider that times out is failing.
func TestTimeoutsOpenTheBreaker(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-time.After(time.Second):
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	conn := activeConnector(srv.URL)
	conn.TimeoutMs = 10
	h := newHarness(t, conn, certifiedOp(false), Options{Breakers: domwh.NewBreakerRegistry(10, 50)})
	for i := 0; i < observationsToOpen; i++ {
		_, _ = h.call(t)
	}
	if _, err := h.call(t); !errors.Is(err, ErrProviderSuspended) {
		t.Fatalf("timeouts did not open the breaker: %v", err)
	}
	if got := calls.Load(); got != observationsToOpen {
		t.Fatalf("%d calls reached the provider", got)
	}
}

// A retry is an attempt like any other: once the breaker opens mid-sequence the
// remaining retries are not sent, and the last real answer stands.
func TestRetriesStopWhenTheBreakerOpens(t *testing.T) {
	p := newCountingServer(t, http.StatusServiceUnavailable)
	conn := activeConnector(p.srv.URL)
	conn.RetryPolicy = &connector.RetryPolicy{MaxAttempts: 5, BackoffSeconds: 0, BackoffType: "FIXED"}
	breakers := domwh.NewBreakerRegistry(10, 50)
	// Nine failures recorded: the next attempt is the tenth observation.
	warm := newHarness(t, conn, certifiedOp(false), Options{Breakers: breakers})
	for i := 0; i < observationsToOpen-1; i++ {
		_, _ = warm.call(t)
	}

	h := newHarness(t, conn, certifiedOp(true), Options{Breakers: breakers, MaxAttempts: 5})
	res, err := h.call(t)
	if errors.Is(err, ErrProviderSuspended) {
		t.Fatal("the first attempt should have been admitted")
	}
	if res.Attempts != 1 {
		t.Fatalf("retries continued after the breaker opened: %d attempts", res.Attempts)
	}
	if got := p.calls.Load(); got != observationsToOpen {
		t.Fatalf("%d calls reached the provider, want %d", got, observationsToOpen)
	}
	if res.Outcome != invocation.OutcomeProviderError {
		t.Fatalf("the real answer (503) should stand, got %s", res.Outcome)
	}
}

// The bulkhead caps in-flight attempts per connector; an attempt over the cap
// is refused at once, not queued behind a slow partner.
func TestBulkheadRefusesOverTheConnectorLimit(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	h := breakerHarness(t, srv.URL, certifiedOp(false), Options{Breakers: domwh.NewBreakerRegistry(1, 50)})

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := h.call(t); err != nil {
			t.Errorf("the admitted call failed: %v", err)
		}
	}()
	for calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	if _, err := h.call(t); !errors.Is(err, ErrProviderSuspended) {
		t.Fatalf("a second in-flight call over the limit of 1: got %v", err)
	}
	close(release)
	wg.Wait()
	if _, err := h.call(t); err != nil {
		t.Fatalf("the slot was not released: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("%d calls reached the provider, want 2", got)
	}
}

// Another tenant's failing partner does not suspend this one.
func TestBreakerIsPerConnector(t *testing.T) {
	bad := newCountingServer(t, http.StatusServiceUnavailable)
	good := newCountingServer(t, http.StatusOK)
	breakers := domwh.NewBreakerRegistry(10, 50)

	failing := newHarness(t, activeConnector(bad.srv.URL), certifiedOp(false), Options{Breakers: breakers})
	for i := 0; i <= observationsToOpen; i++ {
		_, _ = failing.call(t)
	}
	other := activeConnector(good.srv.URL)
	other.ConnectorID, other.TenantID = "55555555-5555-5555-5555-555555555555", "66666666-6666-6666-6666-666666666666"
	h := newHarness(t, other, certifiedOp(false), Options{Breakers: breakers})
	if _, err := h.uc.Invoke(context.Background(), Request{ConnectorID: other.ConnectorID, Operation: "calculate_tax"}); err != nil {
		t.Fatalf("a healthy connector was suspended by another's breaker: %v", err)
	}
}

func TestProviderHealthyIgnoresCallerAndConfigErrors(t *testing.T) {
	if !providerHealthy(0, context.Canceled, nil) {
		t.Error("a caller cancelling counted against the provider")
	}
	if !providerHealthy(0, ErrUnsupportedAuth, nil) {
		t.Error("our own auth misconfiguration counted against the provider")
	}
	if providerHealthy(0, context.DeadlineExceeded, nil) {
		t.Error("a timeout did not count against the provider")
	}
}
