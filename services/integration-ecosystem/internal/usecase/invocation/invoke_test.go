package invocation

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"log/slog"
	"os"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	dlqdom "zoikonex/integration-ecosystem/internal/domain/dlq"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	dlqUC "zoikonex/integration-ecosystem/internal/usecase/dlq"
)

// ─── Fakes ────────────────────────────────────────────────────────────────────

// fakeConnectorRepo filters like the Postgres repository (issue #71): the
// connector is found only by its own id and only for the tenant in the
// context. A fake that returned it for any id or tenant would let a usecase
// that stopped passing the caller's tenant pass every test.
type fakeConnectorRepo struct {
	conn *connector.Connector
}

func (f *fakeConnectorRepo) Create(context.Context, *connector.Connector) error { return nil }
func (f *fakeConnectorRepo) GetByID(ctx context.Context, id string) (*connector.Connector, error) {
	if f.conn == nil || id != f.conn.ConnectorID || postgres.GetTenantID(ctx) != f.conn.TenantID {
		return nil, nil
	}
	return f.conn, nil
}
func (f *fakeConnectorRepo) ListByTenant(_ context.Context, tenantID, _, _ string) ([]connector.Connector, error) {
	if f.conn == nil || tenantID == "" || tenantID != f.conn.TenantID {
		return nil, nil
	}
	return []connector.Connector{*f.conn}, nil
}
func (f *fakeConnectorRepo) Update(context.Context, *connector.Connector) error { return nil }

type fakeOperationRepo struct {
	op *capability.Operation
}

func (f *fakeOperationRepo) Create(context.Context, *capability.Operation) error { return nil }
func (f *fakeOperationRepo) GetByName(_ context.Context, _, _ string) (*capability.Operation, error) {
	return f.op, nil
}
func (f *fakeOperationRepo) GetByID(context.Context, string) (*capability.Operation, error) {
	return f.op, nil
}
func (f *fakeOperationRepo) ListByConnector(context.Context, string) ([]capability.Operation, error) {
	return nil, nil
}
func (f *fakeOperationRepo) Update(context.Context, *capability.Operation) error { return nil }
func (f *fakeOperationRepo) Delete(context.Context, string) error                { return nil }

type fakeLedger struct {
	records []invocation.Record
}

func (f *fakeLedger) Create(_ context.Context, r *invocation.Record) error {
	f.records = append(f.records, *r)
	return nil
}
func (f *fakeLedger) List(context.Context, string, int) ([]invocation.Record, error) {
	return f.records, nil
}

type fakeResolver struct {
	cred *domcred.Credential
	err  error
}

func (f *fakeResolver) Resolve(context.Context, string) (*domcred.Credential, error) {
	return f.cred, f.err
}
func (f *fakeResolver) Name() string { return "fake" }

type fakeDLQ struct {
	enqueued []dlqUC.EnqueueRequest
}

func (f *fakeDLQ) EnqueueRecord(_ context.Context, req dlqUC.EnqueueRequest) error {
	f.enqueued = append(f.enqueued, req)
	return nil
}
func (f *fakeDLQ) ReprocessRecord(context.Context, string, dlqUC.ActionRequest) (*dlqdom.Action, error) {
	return nil, nil
}
func (f *fakeDLQ) RequestWriteOff(context.Context, string, dlqUC.ActionRequest) (*dlqdom.Action, error) {
	return nil, nil
}
func (f *fakeDLQ) ApproveWriteOff(context.Context, string, string) (*dlqdom.Action, error) {
	return nil, nil
}
func (f *fakeDLQ) ListActions(context.Context, string) ([]dlqdom.Action, error) { return nil, nil }
func (f *fakeDLQ) GetRecord(context.Context, string) (*dlqdom.DLQRecord, error) {
	return nil, nil
}
func (f *fakeDLQ) ListPending(context.Context, string, int) ([]dlqdom.DLQRecord, error) {
	return nil, nil
}

// ─── Harness ──────────────────────────────────────────────────────────────────

type harness struct {
	uc     Usecase
	ledger *fakeLedger
	dlq    *fakeDLQ
}

// asCaller stands in for the authenticated request: a call whose context
// carries no tenant is made as the connector's own tenant, the way
// AuthMiddleware binds the token's tenant. A context that already names a
// tenant is left alone, so a test can call as another tenant.
type asCaller struct {
	Usecase
	tenantID string
}

func (a asCaller) bind(ctx context.Context) context.Context {
	if postgres.GetTenantID(ctx) == "" {
		return context.WithValue(ctx, postgres.TenantIDKey, a.tenantID)
	}
	return ctx
}

func (a asCaller) Invoke(ctx context.Context, req Request) (*Result, error) {
	return a.Usecase.Invoke(a.bind(ctx), req)
}

func (a asCaller) ListInvocations(ctx context.Context, connectorID string, limit int) ([]invocation.Record, error) {
	return a.Usecase.ListInvocations(a.bind(ctx), connectorID, limit)
}

func newHarness(t *testing.T, conn *connector.Connector, op *capability.Operation, opts Options) *harness {
	t.Helper()
	ledger := &fakeLedger{}
	dlq := &fakeDLQ{}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	uc := NewUsecase(
		&fakeConnectorRepo{conn: conn},
		&fakeOperationRepo{op: op},
		ledger,
		&fakeResolver{cred: &domcred.Credential{Value: "sk_test_123"}},
		dlq,
		NewRateLimiter(),
		&http.Client{},
		logger,
		opts,
		func() string { return "inv_fixed" },
	)
	tenantID := ""
	if conn != nil {
		tenantID = conn.TenantID
	}
	return &harness{uc: asCaller{Usecase: uc, tenantID: tenantID}, ledger: ledger, dlq: dlq}
}

func activeConnector(baseURL string) *connector.Connector {
	return &connector.Connector{
		ConnectorID:         "11111111-1111-1111-1111-111111111111",
		TenantID:            "22222222-2222-2222-2222-222222222222",
		BrandID:             "33333333-3333-3333-3333-333333333333",
		DataResidencyRegion: "us-east-1",
		ProviderName:        "suretax",
		ConnectorType:       "TAX_PROVIDER",
		AuthType:            "API_KEY",
		Status:              connector.StatusActive,
		BaseURL:             baseURL,
		TimeoutMs:           2000,
		VaultCredentialPath: "zoikonex/tax/suretax",
	}
}

func certifiedOp(retryable bool) *capability.Operation {
	return &capability.Operation{
		OperationID:         "44444444-4444-4444-4444-444444444444",
		OperationName:       "calculate_tax",
		HTTPMethod:          http.MethodPost,
		PathTemplate:        "/v1/tax/calculate",
		IsRetryable:         retryable,
		CertificationStatus: capability.CertCertified,
	}
}

// ─── Tests ────────────────────────────────────────────────────────────────────

func TestInvoke_SuccessRecordsLedgerAndAttachesCredential(t *testing.T) {
	var gotAuth, gotIdem string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotIdem = r.Header.Get("Idempotency-Key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tax_amount":"0.04"}`))
	}))
	defer srv.Close()

	h := newHarness(t, activeConnector(srv.URL), certifiedOp(false), Options{RequireCertification: true})

	res, err := h.uc.Invoke(context.Background(), Request{
		ConnectorID:    "11111111-1111-1111-1111-111111111111",
		Operation:      "calculate_tax",
		Body:           []byte(`{"amount":"0.35"}`),
		IdempotencyKey: "idem-1",
	})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if res.Status != 200 || res.Outcome != invocation.OutcomeSuccess {
		t.Fatalf("expected a 200/SUCCESS, got %d/%s", res.Status, res.Outcome)
	}
	// A bare API key in an Authorization header is rejected by most providers, so
	// the gateway adds the Bearer scheme.
	if gotAuth != "Bearer sk_test_123" {
		t.Errorf("expected the resolved credential to be attached, got %q", gotAuth)
	}
	if gotIdem != "idem-1" {
		t.Errorf("expected the idempotency key to be forwarded, got %q", gotIdem)
	}
	if len(h.ledger.records) != 1 {
		t.Fatalf("expected one ledger row, got %d", len(h.ledger.records))
	}
	if h.ledger.records[0].Outcome != invocation.OutcomeSuccess {
		t.Errorf("ledger outcome = %s", h.ledger.records[0].Outcome)
	}
}

// A non-retryable operation must be attempted exactly once. Retrying a card
// charge after an ambiguous failure double-charges a customer.
func TestInvoke_NonRetryableOperationIsAttemptedOnce(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	conn := activeConnector(srv.URL)
	conn.RetryPolicy = &connector.RetryPolicy{MaxAttempts: 5, BackoffSeconds: 0, BackoffType: "FIXED"}

	h := newHarness(t, conn, certifiedOp(false), Options{RequireCertification: true, MaxAttempts: 5})

	res, _ := h.uc.Invoke(context.Background(), Request{
		ConnectorID: conn.ConnectorID, Operation: "calculate_tax",
	})
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("expected exactly 1 provider call for a non-retryable operation, got %d", got)
	}
	if res.Outcome != invocation.OutcomeProviderError {
		t.Errorf("expected PROVIDER_ERROR, got %s", res.Outcome)
	}
	// Non-retryable failures must not be queued for replay.
	if len(h.dlq.enqueued) != 0 {
		t.Errorf("a non-retryable operation was dead-lettered for replay: %d records", len(h.dlq.enqueued))
	}
}

func TestInvoke_RetryableOperationRetriesThenDeadLetters(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	conn := activeConnector(srv.URL)
	conn.RetryPolicy = &connector.RetryPolicy{MaxAttempts: 3, BackoffSeconds: 0, BackoffType: "FIXED"}

	h := newHarness(t, conn, certifiedOp(true), Options{RequireCertification: true, MaxAttempts: 3})

	res, _ := h.uc.Invoke(context.Background(), Request{
		ConnectorID: conn.ConnectorID, Operation: "calculate_tax",
	})
	if got := atomic.LoadInt32(&calls); got != 3 {
		t.Fatalf("expected 3 attempts, got %d", got)
	}
	if res.Attempts != 3 {
		t.Errorf("result reported %d attempts", res.Attempts)
	}
	if len(h.dlq.enqueued) != 1 {
		t.Fatalf("expected the terminal failure to be dead-lettered, got %d records", len(h.dlq.enqueued))
	}
	if h.dlq.enqueued[0].EventType != "ConnectorInvocationFailed" {
		t.Errorf("unexpected DLQ event type %q", h.dlq.enqueued[0].EventType)
	}
	if res.DLQID == "" {
		t.Error("result did not carry the DLQ id")
	}
}

// A 4xx is a refusal the provider will repeat, so it must not burn the budget.
func TestInvoke_DoesNotRetryClientErrors(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusUnprocessableEntity)
	}))
	defer srv.Close()

	conn := activeConnector(srv.URL)
	conn.RetryPolicy = &connector.RetryPolicy{MaxAttempts: 5, BackoffSeconds: 0, BackoffType: "FIXED"}

	h := newHarness(t, conn, certifiedOp(true), Options{RequireCertification: true, MaxAttempts: 5})
	_, _ = h.uc.Invoke(context.Background(), Request{ConnectorID: conn.ConnectorID, Operation: "calculate_tax"})

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("expected a 422 not to be retried, got %d calls", got)
	}
}

func TestInvoke_RejectsInactiveConnector(t *testing.T) {
	conn := activeConnector("https://provider.example.com")
	conn.Status = connector.StatusSuspended

	h := newHarness(t, conn, certifiedOp(false), Options{RequireCertification: true})
	_, err := h.uc.Invoke(context.Background(), Request{ConnectorID: conn.ConnectorID, Operation: "calculate_tax"})
	if !errors.Is(err, ErrConnectorInactive) {
		t.Fatalf("expected ErrConnectorInactive, got %v", err)
	}
	if len(h.ledger.records) != 1 || h.ledger.records[0].Outcome != invocation.OutcomeRejected {
		t.Error("a refused call was not recorded as REJECTED on the ledger")
	}
}

func TestInvoke_RejectsUncertifiedOperationWhenGateOn(t *testing.T) {
	op := certifiedOp(false)
	op.CertificationStatus = capability.CertSandboxPassed

	h := newHarness(t, activeConnector("https://provider.example.com"), op, Options{RequireCertification: true})
	_, err := h.uc.Invoke(context.Background(), Request{ConnectorID: activeConnector("").ConnectorID, Operation: "calculate_tax"})
	if !errors.Is(err, capability.ErrNotCertified) {
		t.Fatalf("expected ErrNotCertified, got %v", err)
	}
}

func TestInvoke_RejectsUnregisteredOperation(t *testing.T) {
	h := newHarness(t, activeConnector("https://provider.example.com"), nil, Options{})
	_, err := h.uc.Invoke(context.Background(), Request{ConnectorID: activeConnector("").ConnectorID, Operation: "definitely_not_registered"})
	if !errors.Is(err, ErrOperationNotFound) {
		t.Fatalf("expected ErrOperationNotFound, got %v", err)
	}
}

func TestInvoke_RejectsConnectorWithoutBaseURL(t *testing.T) {
	conn := activeConnector("")
	h := newHarness(t, conn, certifiedOp(false), Options{})
	_, err := h.uc.Invoke(context.Background(), Request{ConnectorID: conn.ConnectorID, Operation: "calculate_tax"})
	if !errors.Is(err, ErrNoBaseURL) {
		t.Fatalf("expected ErrNoBaseURL, got %v", err)
	}
}

// The caller must not be able to override the resolved credential or inject
// headers through a value containing CRLF.
func TestSanitizeCallerHeaders(t *testing.T) {
	out := sanitizeCallerHeaders(map[string]string{
		"Authorization":       "Bearer attacker",
		"Cookie":              "session=x",
		"Host":                "evil.example.com",
		"Content-Length":      "0",
		"X-ZoikoNex-Sigparam": "spoof",
		"X-Injected":          "a\r\nX-Evil: yes",
		"X-Provider-Tenant":   "acme",
	})

	for _, blocked := range []string{"Authorization", "Cookie", "Host", "Content-Length", "X-ZoikoNex-Sigparam", "X-Injected"} {
		if _, present := out[blocked]; present {
			t.Errorf("header %q should have been stripped", blocked)
		}
	}
	if out["X-Provider-Tenant"] != "acme" {
		t.Error("a benign caller header was dropped")
	}
}

func TestInvoke_TimeoutIsClassified(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	conn := activeConnector(srv.URL)
	conn.TimeoutMs = 20 // far below the handler's sleep

	h := newHarness(t, conn, certifiedOp(false), Options{})
	res, err := h.uc.Invoke(context.Background(), Request{ConnectorID: conn.ConnectorID, Operation: "calculate_tax"})
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if res.Outcome != invocation.OutcomeTimeout {
		t.Fatalf("expected TIMEOUT, got %s", res.Outcome)
	}
}

func TestInvoke_RateLimitedBeforeDialling(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	conn := activeConnector(srv.URL)
	conn.RateLimitPerMinute = 1

	h := newHarness(t, conn, certifiedOp(false), Options{})
	req := Request{ConnectorID: conn.ConnectorID, Operation: "calculate_tax"}

	if _, err := h.uc.Invoke(context.Background(), req); err != nil {
		t.Fatalf("first call failed: %v", err)
	}
	_, err := h.uc.Invoke(context.Background(), req)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited, got %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("the rate-limited call still reached the provider (%d calls)", got)
	}
}

// A provider that puts the line in the path must not leave a full ICCID or
// MSISDN in the ledger or the DLQ.
func TestRedactURLMasksIdentifiersInThePath(t *testing.T) {
	got := redactURL("https://api.transatel.com/connectivity-management/subscribers/api/subscribers/sim-serial/8944000000000000001/suspend?x=1")
	if strings.Contains(got, "8944000000000000001") || !strings.Contains(got, "0001/suspend") || !strings.Contains(got, "x=REDACTED") {
		t.Fatalf("got %s", got)
	}
	if got := redactURL("https://api.transatel.com/api/transactions/c1e2fac8"); got != "https://api.transatel.com/api/transactions/c1e2fac8" {
		t.Fatalf("a path without identifiers must be unchanged: %s", got)
	}
	m := maskedParams(map[string]string{"iccid": "8944000000000000001", "codeType": "PAC"})
	if m["iccid"] == "8944000000000000001" || m["codeType"] != "PAC" {
		t.Fatalf("params %v", m)
	}
}

// Query values are commonly used to carry api keys, so they must not be persisted.
func TestRedactURL(t *testing.T) {
	got := redactURL("https://provider.example.com/v1/tax?api_key=sk_live_secret&mode=test")
	if strings.Contains(got, "sk_live_secret") {
		t.Fatalf("secret survived redaction: %s", got)
	}
	if !strings.Contains(got, "api_key=REDACTED") {
		t.Fatalf("expected the parameter to be kept with a redacted value: %s", got)
	}
	if !strings.Contains(got, "provider.example.com/v1/tax") {
		t.Fatalf("host and path should be preserved for triage: %s", got)
	}
}

func TestTruncateError_BoundsLengthOnRuneBoundary(t *testing.T) {
	long := strings.Repeat("é", 600) // 2 bytes per rune
	got := invocation.TruncateError(long)
	if len(got) > 500 {
		t.Fatalf("expected at most 500 bytes, got %d", len(got))
	}
	if !strings.HasSuffix(got, "…") {
		t.Error("expected a truncation marker")
	}
	// Must still be valid UTF-8 — a mid-rune cut would corrupt it.
	for _, r := range got {
		if r == '�' {
			t.Fatal("truncation split a multi-byte rune")
		}
	}
}

// stampingInterpreter stamps a transaction id, as Nexus does.
type stampingInterpreter struct{}

func (stampingInterpreter) PrepareBody(_ string, body []byte) ([]byte, string, error) {
	return body, "ZNTESTTXN0099", nil
}
func (stampingInterpreter) Interpret(context.Context, *connector.Connector, *capability.Operation, int, []byte, bool) resultcode.Interpretation {
	return resultcode.Interpretation{Outcome: invocation.OutcomePending, Class: resultcode.ClassPending}
}
func (stampingInterpreter) Mutates(*capability.Operation) bool { return true }

type recordingMatcher struct{ calls []string }

func (m *recordingMatcher) MatchPending(_ context.Context, tenantID, connectorID, txnID string) error {
	m.calls = append(m.calls, tenantID+"/"+connectorID+"/"+txnID)
	return nil
}

// A provider can call back before the ledger row is written; writing the row
// must pick up whatever is waiting for its transaction id.
func TestInvoke_WritingTheLedgerAppliesWaitingCallbacks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	conn := activeConnector(srv.URL)
	matcher := &recordingMatcher{}
	h := newHarness(t, conn, certifiedOp(false), Options{
		Interpreters: map[string]ResponseInterpreter{conn.ProviderName: stampingInterpreter{}},
		Completions:  matcher,
	})
	if _, err := h.uc.Invoke(context.Background(), Request{ConnectorID: conn.ConnectorID, Operation: "calculate_tax", Body: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	want := conn.TenantID + "/" + conn.ConnectorID + "/ZNTESTTXN0099"
	if len(matcher.calls) != 1 || matcher.calls[0] != want {
		t.Fatalf("waiting callbacks were not matched after the ledger write: %v", matcher.calls)
	}
}

// referenceInterpreter answers every 2xx with a replay reference, and
// classifies it as outcome says.
type referenceInterpreter struct{ outcome string }

func (referenceInterpreter) PrepareBody(_ string, body []byte) ([]byte, string, error) {
	return body, "", nil
}
func (r referenceInterpreter) Interpret(context.Context, *connector.Connector, *capability.Operation, int, []byte, bool) resultcode.Interpretation {
	return resultcode.Interpretation{Outcome: r.outcome, Class: resultcode.ClassSuccess}
}
func (referenceInterpreter) Mutates(*capability.Operation) bool { return true }
func (referenceInterpreter) ReplayReference(_ []byte, status int, _ []byte) string {
	if status < 200 || status >= 300 {
		return ""
	}
	return "REF-1"
}

// A replay reference is kept on the result of a successful call only, and is
// never written to the ledger or offered for notification matching.
func TestInvoke_ReplayReferenceIsKeptForASuccessOnlyAndNeverCorrelated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	for outcome, want := range map[string]string{
		invocation.OutcomeSuccess:          "REF-1",
		invocation.OutcomePending:          "",
		invocation.OutcomeProviderRejected: "",
		invocation.OutcomeOutcomeUnknown:   "",
	} {
		conn := activeConnector(srv.URL)
		matcher := &recordingMatcher{}
		h := newHarness(t, conn, certifiedOp(false), Options{
			Interpreters: map[string]ResponseInterpreter{conn.ProviderName: referenceInterpreter{outcome: outcome}},
			Completions:  matcher,
		})
		res, _ := h.uc.Invoke(context.Background(), Request{ConnectorID: conn.ConnectorID, Operation: "calculate_tax", Body: []byte(`{}`)})
		if res == nil || res.ReplayReference != want {
			t.Errorf("%s: result = %+v, want replay reference %q", outcome, res, want)
		}
		if len(h.ledger.records) != 1 || h.ledger.records[0].ProviderTransactionID != "" {
			t.Errorf("%s: ledger = %+v, want one row without a transaction id", outcome, h.ledger.records)
		}
		if len(matcher.calls) != 0 {
			t.Errorf("%s: a replay reference was offered for matching: %v", outcome, matcher.calls)
		}
	}
}
