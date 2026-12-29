package invocation

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

// Go's HTTP client resends a request it considers idempotent when a reused
// keep-alive connection fails before the answer arrives, and an
// Idempotency-Key header makes a POST qualify. These tests run the real
// net/http transport against a provider that answers the first request on a
// connection and then, for any later one, reads it in full and hangs up
// without answering: exactly the moment a write may have been applied.

type receivedRequest struct {
	method, path, idempotencyKey, body string
	// connClose: the request asked for its connection to be closed after it.
	connClose bool
}

// droppingProvider answers the first request on each connection and drops the
// connection after reading any later one. With dropWrites it also drops the
// connection after reading any request to /v1/write, even the first.
type droppingProvider struct {
	ln         net.Listener
	dropWrites bool
	mu         sync.Mutex
	received   []receivedRequest
}

func newDroppingProvider(t *testing.T) *droppingProvider {
	return startDroppingProvider(t, false)
}

func startDroppingProvider(t *testing.T, dropWrites bool) *droppingProvider {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	p := &droppingProvider{ln: ln, dropWrites: dropWrites}
	go p.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return p
}

func (p *droppingProvider) serve() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		go p.handle(c)
	}
}

func (p *droppingProvider) handle(c net.Conn) {
	defer func() { _ = c.Close() }()
	br := bufio.NewReader(c)
	for n := 0; ; n++ {
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		body, _ := io.ReadAll(req.Body)
		p.mu.Lock()
		p.received = append(p.received, receivedRequest{method: req.Method, path: req.URL.Path,
			idempotencyKey: req.Header.Get("Idempotency-Key"), body: string(body), connClose: req.Close})
		p.mu.Unlock()
		if n > 0 || (p.dropWrites && req.URL.Path == "/v1/write") {
			// Received in full; the connection drops before any answer.
			return
		}
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}")
	}
}

func (p *droppingProvider) url() string { return "http://" + p.ln.Addr().String() }

func (p *droppingProvider) requests(path string) []receivedRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []receivedRequest
	for _, r := range p.received {
		if r.path == path {
			out = append(out, r)
		}
	}
	return out
}

// methodInterpreter classifies writes by HTTP method, as the provider
// interpreters do from their catalogues, and reads every answer as SUCCESS.
type methodInterpreter struct{}

func (methodInterpreter) PrepareBody(_ string, body []byte) ([]byte, string, error) {
	return body, "", nil
}
func (methodInterpreter) Interpret(context.Context, *connector.Connector, *capability.Operation, int, []byte, bool) resultcode.Interpretation {
	return resultcode.Interpretation{Outcome: invocation.OutcomeSuccess, Class: resultcode.ClassSuccess}
}
func (methodInterpreter) Mutates(op *capability.Operation) bool {
	return op.HTTPMethod != http.MethodGet
}

// keepAliveCall warms one keep-alive connection to the provider with the
// usecase's own client, then makes the call, which reuses that connection.
func keepAliveCall(t *testing.T, p *droppingProvider, op *capability.Operation, interpreted bool, body []byte) (*Result, *fakeLedger, error) {
	t.Helper()
	conn := activeConnector(p.url())
	opts := Options{}
	if interpreted {
		opts.Interpreters = map[string]ResponseInterpreter{conn.ProviderName: methodInterpreter{}}
	}
	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)
	ledger := &fakeLedger{}
	uc := NewUsecase(&fakeConnectorRepo{conn: conn}, &fakeOperationRepo{op: op}, ledger,
		&fakeResolver{cred: &domcred.Credential{Value: "sk_test_123"}}, &fakeDLQ{}, NewRateLimiter(), client,
		slog.New(slog.NewTextHandler(io.Discard, nil)), opts, func() string { return "inv_fixed" })

	warm, err := client.Get(p.url() + "/warm")
	if err != nil {
		t.Fatalf("warm the connection: %v", err)
	}
	_, _ = io.Copy(io.Discard, warm.Body)
	_ = warm.Body.Close()

	ctx := asCaller{Usecase: uc, tenantID: conn.TenantID}
	res, callErr := ctx.Invoke(context.Background(), Request{
		ConnectorID: conn.ConnectorID, Operation: op.OperationName, Body: body, IdempotencyKey: "k-transport-1",
	})
	return res, ledger, callErr
}

func writeOp(method string) *capability.Operation {
	op := certifiedOp(false)
	op.HTTPMethod = method
	op.PathTemplate = "/v1/write"
	return op
}

func TestAWriteIsNotResentByTheTransportWhenTheConnectionDrops(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch} {
		t.Run(method, func(t *testing.T) {
			p := newDroppingProvider(t)
			res, ledger, err := keepAliveCall(t, p, writeOp(method), true, []byte(`{"order":"synthetic-1"}`))

			got := p.requests("/v1/write")
			if len(got) != 1 {
				t.Fatalf("the provider received the write %d times, want exactly 1", len(got))
			}
			if got[0].idempotencyKey != "k-transport-1" || got[0].body != `{"order":"synthetic-1"}` {
				t.Errorf("the write arrived as %+v; the Idempotency-Key header and body must still be sent", got[0])
			}
			if err == nil || res == nil || res.Outcome != invocation.OutcomeOutcomeUnknown {
				t.Errorf("result = %+v, %v; want OUTCOME_UNKNOWN with an error", res, err)
			}
			if len(ledger.records) != 1 || ledger.records[0].Outcome != invocation.OutcomeOutcomeUnknown || ledger.records[0].Attempts != 1 {
				t.Errorf("ledger = %+v, want one OUTCOME_UNKNOWN row of one attempt", ledger.records)
			}
		})
	}
}

// A read keeps the client's behaviour: it is resent on a fresh connection and
// answered.
func TestAReadIsStillResentByTheTransportWhenTheConnectionDrops(t *testing.T) {
	p := newDroppingProvider(t)
	read := certifiedOp(true)
	read.HTTPMethod = http.MethodGet
	read.PathTemplate = "/v1/read"
	res, _, err := keepAliveCall(t, p, read, true, nil)
	if err != nil || res == nil || res.Outcome != invocation.OutcomeSuccess || res.Attempts != 1 {
		t.Fatalf("read = %+v, %v; want SUCCESS in one attempt", res, err)
	}
	if n := len(p.requests("/v1/read")); n != 2 {
		t.Errorf("the provider received the read %d times, want 2 (the transport's resend)", n)
	}
}

// A provider without an interpreter (Stripe) keeps the client's behaviour
// for its writes: unchanged by this guard.
func TestAnUninterpretedWriteKeepsTheTransportBehaviour(t *testing.T) {
	p := newDroppingProvider(t)
	res, _, err := keepAliveCall(t, p, writeOp(http.MethodPost), false, []byte(`{"amount":"1"}`))
	if err != nil || res == nil || res.Outcome != invocation.OutcomeSuccess {
		t.Fatalf("write = %+v, %v; want SUCCESS", res, err)
	}
	if n := len(p.requests("/v1/write")); n != 2 {
		t.Errorf("the provider received the write %d times, want 2 (unchanged transport behaviour)", n)
	}
}
