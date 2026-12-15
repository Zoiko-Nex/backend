package onboarding_test

// End-to-end test of the whole provider-onboarding sequence, using Stripe as the
// worked example from RUNBOOK.md §5.
//
// This exists because every individual unit passed while the flow as a whole was
// broken: credential submission wrote the secret to the derived Vault path, and
// the invocation layer read connectors.vault_credential_path, which registration
// only fills with a placeholder. No unit test could see that, because the defect
// lived in the seam between two of them.
//
// The guard against that class of bug is here: the fake Vault is keyed BY PATH and
// shared between the writer and the resolver, so if submission and invocation ever
// disagree about where a secret lives, TestStripeOnboardingFlow fails at the
// invoke step instead of in production.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	domconn "zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	dlqdom "zoikonex/integration-ecosystem/internal/domain/dlq"
	dominv "zoikonex/integration-ecosystem/internal/domain/invocation"
	domonb "zoikonex/integration-ecosystem/internal/domain/onboarding"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	capabilityUC "zoikonex/integration-ecosystem/internal/usecase/capability"
	connectorUC "zoikonex/integration-ecosystem/internal/usecase/connector"
	dlqUC "zoikonex/integration-ecosystem/internal/usecase/dlq"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
	onboardingUC "zoikonex/integration-ecosystem/internal/usecase/onboarding"
)

const (
	tenantID    = "22222222-2222-2222-2222-222222222222"
	makerID     = "engineer@zoiko.com"
	approverID  = "sre@zoiko.com"
	checkerID   = "release@zoiko.com"
	qualifierID = "ci-qualification@zoiko.com"
	stripeKey   = "sk_live_TESTONLY_51ABCdefGHIjklMNOpqrs"
)

// ─── Fake Vault: one map, shared by the writer and the resolver ───────────────

type fakeVault struct {
	mu     sync.Mutex
	byPath map[string]*domcred.Credential
}

func newFakeVault() *fakeVault {
	return &fakeVault{byPath: map[string]*domcred.Credential{}}
}
func (v *fakeVault) Name() string { return "fake-vault" }

func (v *fakeVault) Write(_ context.Context, path string, c *domcred.Credential) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	copied := *c
	v.byPath[path] = &copied
	return nil
}
func (v *fakeVault) Delete(_ context.Context, path string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.byPath, path)
	return nil
}
func (v *fakeVault) Resolve(_ context.Context, path string) (*domcred.Credential, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	c, ok := v.byPath[path]
	if !ok {
		// Exactly the failure the seam bug produced. Naming the path makes a
		// regression legible instead of mysterious.
		return nil, errors.New(domcred.ErrNotFound.Error() + " (fake vault has no entry at " + path + ")")
	}
	return c, nil
}

// ─── In-memory repositories ───────────────────────────────────────────────────

type memTx struct{}

func (memTx) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type memOutbox struct {
	mu     sync.Mutex
	events []outbox.Outbox
}

func (m *memOutbox) Create(_ context.Context, o *outbox.Outbox) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, *o)
	return nil
}
func (m *memOutbox) GetPending(context.Context, int) ([]outbox.Outbox, error) { return nil, nil }
func (m *memOutbox) MarkProcessed(context.Context, string) error              { return nil }

func (m *memOutbox) types() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.events))
	for _, e := range m.events {
		out = append(out, e.EventType)
	}
	return out
}

type memConnectors struct {
	mu   sync.Mutex
	byID map[string]*domconn.Connector
}

func (m *memConnectors) Create(_ context.Context, c *domconn.Connector) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	copied := *c
	m.byID[c.ConnectorID] = &copied
	return nil
}
func (m *memConnectors) GetByID(_ context.Context, id string) (*domconn.Connector, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.byID[id]
	if !ok {
		return nil, nil
	}
	copied := *c
	return &copied, nil
}
func (m *memConnectors) ListByTenant(context.Context, string, string, string) ([]domconn.Connector, error) {
	return nil, nil
}
func (m *memConnectors) Update(_ context.Context, c *domconn.Connector) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.byID[c.ConnectorID]; !ok {
		return errors.New("connector not found")
	}
	copied := *c
	copied.Version++
	m.byID[c.ConnectorID] = &copied
	c.Version++
	return nil
}

type memOperations struct {
	mu     sync.Mutex
	byID   map[string]*capability.Operation
	byName map[string]string // connectorID|name -> id
}

func (m *memOperations) Create(_ context.Context, o *capability.Operation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	copied := *o
	m.byID[o.OperationID] = &copied
	m.byName[o.ConnectorID+"|"+o.OperationName] = o.OperationID
	return nil
}
func (m *memOperations) GetByName(_ context.Context, connectorID, name string) (*capability.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byName[connectorID+"|"+name]
	if !ok {
		return nil, nil
	}
	copied := *m.byID[id]
	return &copied, nil
}
func (m *memOperations) GetByID(_ context.Context, id string) (*capability.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.byID[id]
	if !ok {
		return nil, nil
	}
	copied := *o
	return &copied, nil
}
func (m *memOperations) ListByConnector(context.Context, string) ([]capability.Operation, error) {
	return nil, nil
}
func (m *memOperations) Update(_ context.Context, o *capability.Operation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	copied := *o
	m.byID[o.OperationID] = &copied
	return nil
}
func (m *memOperations) Delete(context.Context, string) error { return nil }

type memInvocations struct {
	mu      sync.Mutex
	records []dominv.Record
}

func (m *memInvocations) Create(_ context.Context, r *dominv.Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records = append(m.records, *r)
	return nil
}
func (m *memInvocations) List(context.Context, string, int) ([]dominv.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.records, nil
}
func (m *memInvocations) LatestSuccess(_ context.Context, connectorID, operation string) (*dominv.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.records) - 1; i >= 0; i-- {
		if r := m.records[i]; r.ConnectorID == connectorID && r.OperationName == operation && r.Outcome == dominv.OutcomeSuccess {
			return &r, nil
		}
	}
	return nil, nil
}
func (m *memInvocations) last() dominv.Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.records[len(m.records)-1]
}

type memCredentials struct {
	mu   sync.Mutex
	byID map[string]*domonb.Credential
}

func (m *memCredentials) Create(_ context.Context, c *domonb.Credential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	copied := *c
	m.byID[c.CredentialID] = &copied
	return nil
}
func (m *memCredentials) GetActive(_ context.Context, connectorID, env string) (*domonb.Credential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.byID {
		if c.ConnectorID == connectorID && c.Environment == env && c.Status == domonb.CredActive {
			copied := *c
			return &copied, nil
		}
	}
	return nil, nil
}
func (m *memCredentials) GetByID(_ context.Context, id string) (*domonb.Credential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.byID[id]
	if !ok {
		return nil, nil
	}
	copied := *c
	return &copied, nil
}
func (m *memCredentials) ListByConnector(context.Context, string) ([]domonb.Credential, error) {
	return nil, nil
}
func (m *memCredentials) MarkStatus(_ context.Context, id, status, actor, note string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.byID[id]
	if !ok {
		return domonb.ErrCredentialNotFound
	}
	c.Status = status
	c.CompromiseNote = note
	return nil
}
func (m *memCredentials) TouchLastUsed(context.Context, string, time.Time) error { return nil }

type memActivations struct {
	mu        sync.Mutex
	byID      map[string]*domonb.Activation
	approvals map[string][]domonb.Approval
}

func (m *memActivations) Create(_ context.Context, a *domonb.Activation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	copied := *a
	m.byID[a.ActivationID] = &copied
	return nil
}
func (m *memActivations) GetByID(_ context.Context, id string) (*domonb.Activation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.byID[id]
	if !ok {
		return nil, nil
	}
	copied := *a
	copied.Approvals = append([]domonb.Approval(nil), m.approvals[id]...)
	return &copied, nil
}
func (m *memActivations) ListByConnector(_ context.Context, connectorID string) ([]domonb.Activation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domonb.Activation
	for _, a := range m.byID {
		if a.ConnectorID == connectorID {
			out = append(out, *a)
		}
	}
	return out, nil
}
func (m *memActivations) Update(_ context.Context, a *domonb.Activation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Mirrors the DB CHECK constraint, so the test exercises the same rule the
	// database would enforce.
	if a.CheckerIdentity != "" && strings.EqualFold(a.CheckerIdentity, a.MakerIdentity) && strings.TrimSpace(a.CheckerOverride) == "" {
		return errors.New("chk_maker_is_not_checker violated")
	}
	copied := *a
	copied.Version++
	m.byID[a.ActivationID] = &copied
	a.Version++
	return nil
}
func (m *memActivations) AddApproval(_ context.Context, ap *domonb.Approval) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing := m.approvals[ap.ActivationID]
	for i := range existing {
		if existing[i].ApprovalRole == ap.ApprovalRole {
			existing[i] = *ap // one decision per role; latest wins
			m.approvals[ap.ActivationID] = existing
			return nil
		}
	}
	m.approvals[ap.ActivationID] = append(existing, *ap)
	return nil
}
func (m *memActivations) ListApprovals(_ context.Context, id string) ([]domonb.Approval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]domonb.Approval(nil), m.approvals[id]...), nil
}

type memDLQ struct {
	mu       sync.Mutex
	enqueued []dlqUC.EnqueueRequest
}

func (m *memDLQ) EnqueueRecord(_ context.Context, req dlqUC.EnqueueRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.enqueued = append(m.enqueued, req)
	return nil
}
func (m *memDLQ) ReprocessRecord(context.Context, string, dlqUC.ActionRequest) (*dlqdom.Action, error) {
	return nil, nil
}
func (m *memDLQ) RequestWriteOff(context.Context, string, dlqUC.ActionRequest) (*dlqdom.Action, error) {
	return nil, nil
}
func (m *memDLQ) ApproveWriteOff(context.Context, string, string) (*dlqdom.Action, error) {
	return nil, nil
}
func (m *memDLQ) ListActions(context.Context, string) ([]dlqdom.Action, error) { return nil, nil }
func (m *memDLQ) GetRecord(context.Context, string) (*dlqdom.DLQRecord, error) {
	return nil, nil
}
func (m *memDLQ) ListPending(context.Context, string, int) ([]dlqdom.DLQRecord, error) {
	return nil, nil
}

// ─── Harness ──────────────────────────────────────────────────────────────────

type stack struct {
	connectors  *memConnectors
	operations  *memOperations
	invocations *memInvocations
	credentials *memCredentials
	activations *memActivations
	vault       *fakeVault
	outbox      *memOutbox
	dlq         *memDLQ

	connectorUC  connectorUC.ConnectorUsecase
	capabilityUC capabilityUC.Usecase
	onboardingUC onboardingUC.Usecase
	invocationUC invocationUC.Usecase
	testSubs     *memTestSubscribers
}

var idCounter int

func nextID() string {
	idCounter++
	// Deterministic v4-shaped ids so failures are reproducible.
	return "00000000-0000-4000-8000-" + strings.Repeat("0", 12-len(itoa(idCounter))) + itoa(idCounter)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func newStack(t *testing.T, providerURL string) *stack {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	s := &stack{
		connectors:  &memConnectors{byID: map[string]*domconn.Connector{}},
		operations:  &memOperations{byID: map[string]*capability.Operation{}, byName: map[string]string{}},
		invocations: &memInvocations{},
		credentials: &memCredentials{byID: map[string]*domonb.Credential{}},
		activations: &memActivations{byID: map[string]*domonb.Activation{}, approvals: map[string][]domonb.Approval{}},
		vault:       newFakeVault(),
		outbox:      &memOutbox{},
		dlq:         &memDLQ{},
		testSubs:    newMemTestSubscribers(),
	}
	tx := memTx{}

	s.connectorUC = connectorUC.NewConnectorUsecase(s.connectors, s.outbox, tx)
	s.capabilityUC = capabilityUC.NewUsecase(s.operations, s.connectors, s.outbox, tx, nextID, s.invocations)
	s.onboardingUC = onboardingUC.NewUsecase(
		s.credentials, s.activations, s.connectors, s.connectorUC,
		s.vault, s.outbox, tx, "zoikonex", nextID, s.testSubs,
	)
	s.invocationUC = invocationUC.NewUsecase(
		s.connectors, s.operations, s.invocations, s.vault, s.dlq,
		invocationUC.NewRateLimiter(), &http.Client{}, logger,
		invocationUC.Options{RequireCertification: true, MaxAttempts: 3},
		nextID,
	)
	_ = providerURL
	return s
}

// ─── The flow ─────────────────────────────────────────────────────────────────

// TestStripeOnboardingFlow walks RUNBOOK.md §5 end to end and then makes a real
// (loopback) provider call, asserting the credential submitted in step 2 is the
// one used in step 5.
func TestStripeOnboardingFlow(t *testing.T) {
	var gotAuth, gotIdem string
	var gotBody []byte

	stripe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotIdem = r.Header.Get("Idempotency-Key")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"pi_123","status":"succeeded"}`))
	}))
	defer stripe.Close()

	s := newStack(t, stripe.URL)
	ctx := context.Background()
	connectorID := nextID()

	// ── Step 1: register the connection and declare the §4.1 topology ─────────
	if err := s.connectorUC.RegisterConnector(ctx, connectorUC.RegisterConnectorRequest{
		ConnectorID:         connectorID,
		TenantID:            tenantID,
		ConnectorName:       "Stripe — card acquiring",
		ProviderName:        "stripe",
		ConnectorType:       "PAYMENT_GATEWAY",
		AuthType:            "API_KEY",
		VaultCredentialPath: "zoikonex/pending/stripe", // placeholder, as the UI sends
		BaseURL:             stripe.URL,
		TimeoutMs:           8000,
		RateLimitPerMinute:  100,
		TenancyMode:         "TENANT_MANAGED",
		ContractingEntity:   "GoLite Mobile Inc",
		CredentialScope:     "TENANT",
		FundsFlowMode:       "direct-to-tenant",
		MerchantOrPayeeRole: "TENANT",
		RegulatedRole:       "none — tenant is merchant of record",
		DataProcessingRole:  "PROCESSOR",
		RevenuePresentation: "N-A",
		ArrangementVersion:  "ARR-2026-014",
	}); err != nil {
		t.Fatalf("step 1 register: %v", err)
	}

	conn, _ := s.connectors.GetByID(ctx, connectorID)
	if conn.Status != domconn.StatusDraft {
		t.Fatalf("expected DRAFT after registration, got %s", conn.Status)
	}

	// A DRAFT connector must not be invocable, whatever else is configured.
	if _, err := s.invocationUC.Invoke(ctx, invocationUC.Request{
		ConnectorID: connectorID, Operation: "charge_card",
	}); !errors.Is(err, invocationUC.ErrConnectorInactive) {
		t.Fatalf("a DRAFT connector was invocable: %v", err)
	}

	// ── Step 2: submit the credential ─────────────────────────────────────────
	cred, err := s.onboardingUC.SubmitCredential(ctx, onboardingUC.SubmitCredentialRequest{
		ConnectorID:    connectorID,
		Environment:    "PRODUCTION",
		CredentialType: "API_KEY",
		Material:       domcred.Material{Value: stripeKey},
		SubmittedBy:    makerID,
	})
	if err != nil {
		t.Fatalf("step 2 submit credential: %v", err)
	}

	// §4.4: metadata only. The secret must not be recoverable from the record.
	if strings.Contains(cred.Fingerprint, stripeKey) || cred.HintSuffix != "pqrs" {
		t.Errorf("credential metadata leaks or mis-hints: fp=%s hint=%s", cred.Fingerprint, cred.HintSuffix)
	}

	// THE SEAM. The connector must now point at where the secret actually landed,
	// not at the placeholder it was registered with.
	conn, _ = s.connectors.GetByID(ctx, connectorID)
	wantPath := domcred.VaultPathFor("zoikonex", tenantID, connectorID, "PRODUCTION")
	if conn.VaultCredentialPath != wantPath {
		t.Fatalf("connector still points at %q, but the secret was written to %q — this is the seam bug",
			conn.VaultCredentialPath, wantPath)
	}

	// ── Step 3: register the operation and walk the certification gate ────────
	op, err := s.capabilityUC.Register(ctx, capabilityUC.RegisterRequest{
		ConnectorID:   connectorID,
		OperationName: "charge_card",
		HTTPMethod:    "POST",
		PathTemplate:  "/v1/payment_intents",
		IsRetryable:   false, // a charge must never be retried automatically
	})
	if err != nil {
		t.Fatalf("step 3 register operation: %v", err)
	}
	if op.CertificationStatus != capability.CertUncertified {
		t.Fatalf("a new operation should be UNCERTIFIED, got %s", op.CertificationStatus)
	}

	// Certifying straight from UNCERTIFIED must be refused (§11.1).
	if _, err := s.capabilityUC.Certify(ctx, op.OperationID, capability.CertCertified, approverID, "tested against the fake provider"); err == nil {
		t.Fatal("certification skipped the sandbox stage")
	}
	if _, err := s.capabilityUC.Certify(ctx, op.OperationID, capability.CertSandboxPassed, approverID, "tested against the fake provider"); err != nil {
		t.Fatalf("sandbox pass: %v", err)
	}
	if _, err := s.capabilityUC.Certify(ctx, op.OperationID, capability.CertCertified, approverID, "tested against the fake provider"); err != nil {
		t.Fatalf("certify: %v", err)
	}

	// ── Step 4: maker-checker activation ──────────────────────────────────────
	act, err := s.onboardingUC.RequestActivation(ctx, connectorID, "PRODUCTION", "adapter-v1", makerID, "corr-1")
	if err != nil {
		t.Fatalf("step 4 request activation: %v", err)
	}

	required, err := s.onboardingUC.RequiredApprovals(ctx, connectorID)
	if err != nil {
		t.Fatalf("required approvals: %v", err)
	}
	// A payment connector pulls in the regulated set (§10 stage 5).
	for _, role := range []string{
		domonb.ApprovalOperational, domonb.ApprovalBusiness, domonb.ApprovalSecurity,
		domonb.ApprovalCompliance, domonb.ApprovalLegal, domonb.ApprovalFinance,
	} {
		if !contains(required, role) {
			t.Errorf("a payment connector must require %s, got %v", role, required)
		}
	}

	// Activation before qualification must fail.
	if _, err := s.onboardingUC.Activate(ctx, act.ActivationID, checkerID); !errors.Is(err, domonb.ErrQualificationNeeded) {
		t.Fatalf("activation was permitted before qualification: %v", err)
	}

	if _, err := s.onboardingUC.RecordQualification(ctx, act.ActivationID, "connector-qual-v1", "sha256:abc", true, qualifierID); err != nil {
		t.Fatalf("record qualification: %v", err)
	}

	// Activation with approvals outstanding must fail.
	if _, err := s.onboardingUC.Activate(ctx, act.ActivationID, checkerID); !errors.Is(err, domonb.ErrApprovalsIncomplete) {
		t.Fatalf("activation was permitted with approvals outstanding: %v", err)
	}

	// The maker cannot approve any stage.
	if _, err := s.onboardingUC.Approve(ctx, act.ActivationID, domonb.ApprovalOperational, makerID, "APPROVED", ""); !errors.Is(err, domonb.ErrMakerCannotCheck) {
		t.Fatalf("the maker was allowed to approve: %v", err)
	}

	for i, role := range required {
		if _, err := s.onboardingUC.Approve(ctx, act.ActivationID, role, approverFor(role), "APPROVED", "ok"); err != nil {
			t.Fatalf("approve %s: %v", role, err)
		}
		if i == 0 {
			// One identity signs one role: the first approver cannot also sign
			// the next role…
			if len(required) > 1 {
				if _, err := s.onboardingUC.Approve(ctx, act.ActivationID, required[1], approverFor(role), "APPROVED", ""); !errors.Is(err, domonb.ErrApproverAlreadySigned) {
					t.Fatalf("one identity signed two roles: %v", err)
				}
			}
			// …and a decided role is final, so nobody can overwrite it.
			if _, err := s.onboardingUC.Approve(ctx, act.ActivationID, role, "someone-else@zoiko.com", "REJECTED", ""); !errors.Is(err, domonb.ErrRoleAlreadyDecided) {
				t.Fatalf("a decided role was overwritten: %v", err)
			}
		}
	}

	// The maker still cannot activate, even with every approval present.
	if _, err := s.onboardingUC.Activate(ctx, act.ActivationID, makerID); !errors.Is(err, domonb.ErrMakerCannotCheck) {
		t.Fatalf("the maker was allowed to activate: %v", err)
	}
	// Nor can an approver.
	if _, err := s.onboardingUC.Activate(ctx, act.ActivationID, approverFor(required[0])); !errors.Is(err, domonb.ErrMakerCannotCheck) {
		t.Fatalf("an approver was allowed to activate: %v", err)
	}

	final, err := s.onboardingUC.Activate(ctx, act.ActivationID, checkerID)
	if err != nil {
		t.Fatalf("checker activation: %v", err)
	}
	if final.State != domonb.ActActivated {
		t.Fatalf("expected ACTIVATED, got %s", final.State)
	}

	conn, _ = s.connectors.GetByID(ctx, connectorID)
	if conn.Status != domconn.StatusActive {
		t.Fatalf("the connector was not activated, status=%s", conn.Status)
	}

	// ── Step 5: call the provider through ZoikoNex ────────────────────────────
	res, err := s.invocationUC.Invoke(ctx, invocationUC.Request{
		ConnectorID:    connectorID,
		Operation:      "charge_card",
		Body:           []byte(`{"amount":4999,"currency":"usd"}`),
		IdempotencyKey: "idem-1",
	})
	if err != nil {
		t.Fatalf("step 5 invoke: %v", err)
	}
	if res.Status != 200 || res.Outcome != dominv.OutcomeSuccess {
		t.Fatalf("expected 200/SUCCESS, got %d/%s", res.Status, res.Outcome)
	}

	// The credential submitted in step 2 is the one that reached the provider.
	if gotAuth != "Bearer "+stripeKey {
		t.Fatalf("provider received %q — the submitted credential did not reach it", gotAuth)
	}
	if gotIdem != "idem-1" {
		t.Errorf("idempotency key was not forwarded, got %q", gotIdem)
	}
	if !strings.Contains(string(gotBody), "4999") {
		t.Errorf("the payload did not reach the provider: %s", gotBody)
	}

	// The provider's response is returned to the caller.
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil || body["id"] != "pi_123" {
		t.Errorf("provider response not returned: %s", res.Body)
	}

	// §7.2-equivalent for outbound calls: the ledger records the attempt, and the
	// stored URL carries no credential material.
	rec := s.invocations.last()
	if rec.Outcome != dominv.OutcomeSuccess || rec.OperationName != "charge_card" {
		t.Errorf("ledger row is wrong: %+v", rec)
	}
	if strings.Contains(rec.RequestURL, stripeKey) {
		t.Error("the ledger URL contains the credential")
	}

	// Evidence trail: every material transition emitted an event.
	events := s.outbox.types()
	for _, want := range []string{
		"ConnectorRegistered",
		"ConnectorCredentialSubmitted",
		"ConnectorOperationRegistered",
		"ConnectorOperationCertified",
		"ConnectorActivationRequested",
		"ConnectorQualificationRecorded",
		"ConnectorActivationApprovalRecorded",
		"ConnectorActivated",
	} {
		if !contains(events, want) {
			t.Errorf("no evidence event for %s — emitted: %v", want, events)
		}
	}
}

// A charge must be attempted exactly once. Retrying after an ambiguous timeout
// would charge the customer twice, which is why is_retryable exists.
func TestNonRetryableOperationIsNotRetriedOrDeadLettered(t *testing.T) {
	var calls int
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer provider.Close()

	s := newStack(t, provider.URL)
	ctx := context.Background()
	connectorID := activeConnectorWithOperation(t, s, provider.URL, false)

	res, _ := s.invocationUC.Invoke(ctx, invocationUC.Request{
		ConnectorID: connectorID, Operation: "charge_card",
	})
	if calls != 1 {
		t.Fatalf("a non-retryable operation was attempted %d times", calls)
	}
	if res.Outcome != dominv.OutcomeProviderError {
		t.Errorf("expected PROVIDER_ERROR, got %s", res.Outcome)
	}
	if len(s.dlq.enqueued) != 0 {
		t.Error("a non-retryable failure was queued for replay, which risks a double charge")
	}
}

// An uncertified operation must be refused even on an ACTIVE connector with a
// valid credential — the §11 gate is independent of the others.
func TestUncertifiedOperationIsRefused(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer provider.Close()

	s := newStack(t, provider.URL)
	ctx := context.Background()
	connectorID := activeConnectorWithOperation(t, s, provider.URL, false)

	// Revoke the certification that helper granted.
	op, _ := s.operations.GetByName(ctx, connectorID, "charge_card")
	if _, err := s.capabilityUC.Certify(ctx, op.OperationID, capability.CertRevoked, "secops@zoiko.com", "tested against the fake provider"); err != nil {
		t.Fatalf("revoke: %v", err)
	}

	if _, err := s.invocationUC.Invoke(ctx, invocationUC.Request{
		ConnectorID: connectorID, Operation: "charge_card",
	}); !errors.Is(err, capability.ErrOperationRevoked) {
		t.Fatalf("a revoked operation was invocable: %v", err)
	}
}

// Revoking a credential must actually stop provider calls.
func TestRevokedCredentialStopsInvocation(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer provider.Close()

	s := newStack(t, provider.URL)
	ctx := context.Background()
	connectorID := activeConnectorWithOperation(t, s, provider.URL, false)

	cred, _ := s.credentials.GetActive(ctx, connectorID, "PRODUCTION")
	if err := s.onboardingUC.RevokeCredential(ctx, cred.CredentialID, "secops@zoiko.com", "leaked", true); err != nil {
		t.Fatalf("revoke credential: %v", err)
	}

	_, err := s.invocationUC.Invoke(ctx, invocationUC.Request{
		ConnectorID: connectorID, Operation: "charge_card",
	})
	if err == nil {
		t.Fatal("a provider call succeeded after the credential was revoked")
	}
	if !strings.Contains(err.Error(), "credential") {
		t.Errorf("expected a credential-resolution failure, got %v", err)
	}
}

// A production activation request must be refused while the §4.1 topology is
// incomplete, because the conditional approver set is computed from it.
func TestIncompleteTopologyBlocksProductionActivation(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer provider.Close()

	s := newStack(t, provider.URL)
	ctx := context.Background()
	connectorID := nextID()

	if err := s.connectorUC.RegisterConnector(ctx, connectorUC.RegisterConnectorRequest{
		ConnectorID: connectorID, TenantID: tenantID,
		ConnectorName: "Half-configured", ProviderName: "acme",
		ConnectorType: "TAX_PROVIDER", AuthType: "API_KEY",
		VaultCredentialPath: "zoikonex/pending/acme", BaseURL: provider.URL,
		TenancyMode: "ZOIKO_MANAGED", // everything else left blank
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := s.onboardingUC.SubmitCredential(ctx, onboardingUC.SubmitCredentialRequest{
		ConnectorID: connectorID, Environment: "PRODUCTION",
		CredentialType: "API_KEY", Material: domcred.Material{Value: "k_test_123456789012"},
		SubmittedBy: makerID,
	}); err != nil {
		t.Fatalf("submit credential: %v", err)
	}

	_, err := s.onboardingUC.RequestActivation(ctx, connectorID, "PRODUCTION", "", makerID, "")
	if !errors.Is(err, onboardingUC.ErrTopologyIncomplete) {
		t.Fatalf("expected ErrTopologyIncomplete, got %v", err)
	}
}

// §4.2: a payment connector must not be able to acquire a payfac posture by
// configuration.
func TestPooledTenantReceiptsRefused(t *testing.T) {
	s := newStack(t, "https://provider.example.com")
	err := s.connectorUC.RegisterConnector(context.Background(), connectorUC.RegisterConnectorRequest{
		ConnectorID: nextID(), TenantID: tenantID,
		ConnectorName: "Pooled", ProviderName: "stripe",
		ConnectorType: "PAYMENT_GATEWAY", AuthType: "API_KEY",
		VaultCredentialPath: "zoikonex/pending/x", BaseURL: "https://api.stripe.com",
		TenancyMode: "ZOIKO_MANAGED", MerchantOrPayeeRole: "ZOIKO",
	})
	if !errors.Is(err, domconn.ErrPooledTenantReceipts) {
		t.Fatalf("expected ErrPooledTenantReceipts, got %v", err)
	}
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

// activeConnectorWithOperation drives the full flow and returns an ACTIVE
// connector with one CERTIFIED operation, so individual tests can start from a
// working connection.
func activeConnectorWithOperation(t *testing.T, s *stack, baseURL string, retryable bool) string {
	t.Helper()
	ctx := context.Background()
	connectorID := nextID()

	if err := s.connectorUC.RegisterConnector(ctx, connectorUC.RegisterConnectorRequest{
		ConnectorID: connectorID, TenantID: tenantID,
		ConnectorName: "Stripe", ProviderName: "stripe",
		ConnectorType: "PAYMENT_GATEWAY", AuthType: "API_KEY",
		VaultCredentialPath: "zoikonex/pending/stripe", BaseURL: baseURL,
		TenancyMode: "TENANT_MANAGED", ContractingEntity: "GoLite Mobile Inc",
		CredentialScope: "TENANT", FundsFlowMode: "direct-to-tenant",
		MerchantOrPayeeRole: "TENANT", RegulatedRole: "none",
		DataProcessingRole: "PROCESSOR", RevenuePresentation: "N-A",
		ArrangementVersion: "ARR-2026-014",
	}); err != nil {
		t.Fatalf("helper register: %v", err)
	}
	if _, err := s.onboardingUC.SubmitCredential(ctx, onboardingUC.SubmitCredentialRequest{
		ConnectorID: connectorID, Environment: "PRODUCTION",
		CredentialType: "API_KEY", Material: domcred.Material{Value: stripeKey},
		SubmittedBy: makerID,
	}); err != nil {
		t.Fatalf("helper credential: %v", err)
	}
	op, err := s.capabilityUC.Register(ctx, capabilityUC.RegisterRequest{
		ConnectorID: connectorID, OperationName: "charge_card",
		HTTPMethod: "POST", PathTemplate: "/v1/payment_intents", IsRetryable: retryable,
	})
	if err != nil {
		t.Fatalf("helper operation: %v", err)
	}
	if _, err := s.capabilityUC.Certify(ctx, op.OperationID, capability.CertSandboxPassed, approverID, "tested against the fake provider"); err != nil {
		t.Fatalf("helper sandbox: %v", err)
	}
	if _, err := s.capabilityUC.Certify(ctx, op.OperationID, capability.CertCertified, approverID, "tested against the fake provider"); err != nil {
		t.Fatalf("helper certify: %v", err)
	}

	act, err := s.onboardingUC.RequestActivation(ctx, connectorID, "PRODUCTION", "adapter-v1", makerID, "")
	if err != nil {
		t.Fatalf("helper activation request: %v", err)
	}
	if _, err := s.onboardingUC.RecordQualification(ctx, act.ActivationID, "qual-v1", "sha256:x", true, qualifierID); err != nil {
		t.Fatalf("helper qualification: %v", err)
	}
	required, _ := s.onboardingUC.RequiredApprovals(ctx, connectorID)
	for _, role := range required {
		if _, err := s.onboardingUC.Approve(ctx, act.ActivationID, role, approverFor(role), "APPROVED", ""); err != nil {
			t.Fatalf("helper approve %s: %v", role, err)
		}
	}
	if _, err := s.onboardingUC.Activate(ctx, act.ActivationID, checkerID); err != nil {
		t.Fatalf("helper activate: %v", err)
	}
	return connectorID
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// approverFor gives each approval role its own identity, as §10 requires.
func approverFor(role string) string { return strings.ToLower(role) + "-approver@zoiko.com" }
