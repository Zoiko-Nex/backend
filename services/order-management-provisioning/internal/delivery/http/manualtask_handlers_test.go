package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/idempotency"

	"zoikonex/order-management-provisioning/internal/domain/manualtask"
	"zoikonex/order-management-provisioning/internal/domain/order"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucmanual "zoikonex/order-management-provisioning/internal/usecase/manualtask"
)

const (
	mtTenant = "11111111-1111-4111-8111-111111111111"
	mtBrand  = "22222222-2222-4222-8222-222222222222"
	mtTask   = "0000000a-0000-4000-8000-000000000001"
)

// stubQueue records what the handlers pass to the queue usecase.
type stubQueue struct {
	mu        sync.Mutex
	calls     int
	operator  string
	scope     ucmanual.Scope
	input     ucmanual.CompleteInput
	reason    string
	err       error
	listCalls int
}

func (s *stubQueue) record(scope ucmanual.Scope, operator string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.scope, s.operator = scope, operator
}

func (s *stubQueue) task(status string) *manualtask.Task {
	return &manualtask.Task{TaskID: mtTask, TenantID: s.scope.TenantID, BrandID: mtBrand, Status: status,
		AssignedTo: s.operator, SupplierCode: "BT_OPS", TaskType: manualtask.TypeMobileActivation, Version: 2}
}

func (s *stubQueue) List(_ context.Context, scope ucmanual.Scope, _, _ string, _, _ int) ([]*manualtask.Task, error) {
	s.mu.Lock()
	s.listCalls++
	s.scope = scope
	s.mu.Unlock()
	return []*manualtask.Task{s.task(manualtask.StatusOpen)}, s.err
}
func (s *stubQueue) Get(_ context.Context, scope ucmanual.Scope, _ string) (*ucmanual.TaskDetail, error) {
	s.record(scope, "")
	if s.err != nil {
		return nil, s.err
	}
	return &ucmanual.TaskDetail{Task: s.task(manualtask.StatusOpen)}, nil
}
func (s *stubQueue) ListByOrder(_ context.Context, scope ucmanual.Scope, _ string) ([]*manualtask.Task, error) {
	s.record(scope, "")
	return nil, s.err
}
func (s *stubQueue) Claim(_ context.Context, scope ucmanual.Scope, _, operator string) (*manualtask.Task, error) {
	s.record(scope, operator)
	if s.err != nil {
		return nil, s.err
	}
	return s.task(manualtask.StatusClaimed), nil
}
func (s *stubQueue) Release(_ context.Context, scope ucmanual.Scope, _, operator, reason string) (*manualtask.Task, error) {
	s.record(scope, operator)
	s.reason = reason
	if s.err != nil {
		return nil, s.err
	}
	return s.task(manualtask.StatusOpen), nil
}
func (s *stubQueue) Complete(_ context.Context, scope ucmanual.Scope, _, operator string, in ucmanual.CompleteInput) (*manualtask.Task, error) {
	s.record(scope, operator)
	s.input = in
	if s.err != nil {
		return nil, s.err
	}
	return s.task(manualtask.StatusCompleted), nil
}
func (s *stubQueue) Fail(_ context.Context, scope ucmanual.Scope, _, operator, reason, _ string) (*manualtask.Task, error) {
	s.record(scope, operator)
	s.reason = reason
	if s.err != nil {
		return nil, s.err
	}
	return s.task(manualtask.StatusFailed), nil
}

type manualRig struct {
	router   http.Handler
	verifier *JWTVerifier
	queue    *stubQueue
}

func newManualRig(t *testing.T) *manualRig {
	t.Helper()
	v := devVerifier(t)
	q := &stubQueue{}
	h := NewHTTPHandler(nil, nil).WithManualTasks(q)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return &manualRig{
		router:   NewRouter(logger, h, v, http.NotFoundHandler(), idempotency.NewMemoryStore(time.Hour)),
		verifier: v, queue: q,
	}
}

func (rig *manualRig) token(t *testing.T, sub, identityType string, roles ...string) string {
	t.Helper()
	tok, err := rig.verifier.SignToken(JWTClaims{
		Sub: sub, TenantID: mtTenant, BrandID: mtBrand, IdentityType: identityType,
		Roles: roles, Exp: time.Now().Add(5 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (rig *manualRig) do(t *testing.T, method, path, token, idemKey, body string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	rig.router.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	code, _ := body["code"].(string)
	return code
}

// ─── Authorization ───────────────────────────────────────────────────────────

func TestManualQueueRequiresTheExactPermission(t *testing.T) {
	rig := newManualRig(t)
	denied := map[string]string{
		"no permission":            rig.token(t, "usr-1", "Human", "order:read"),
		"order-ish role names":     rig.token(t, "usr-1", "Human", "role_order_manager", "orders:fulfil", "orders:fulfil_manual_viewer", "ORDERS:FULFIL_MANUAL"),
		"tenant admin":             rig.token(t, "usr-1", "Human", "role_tenant_admin", "Tenant Admin"),
		"platform admin":           rig.token(t, "usr-1", "Human", "role_platform_admin", "Platform Owner"),
		"machine with permission":  rig.token(t, "svc-1", "Machine", PermissionFulfilManual),
		"no subject":               rig.token(t, "", "Human", PermissionFulfilManual),
		"no identity type claimed": rig.token(t, "usr-1", "", PermissionFulfilManual),
	}
	routes := []struct{ method, path string }{
		{"GET", "/v1/manual-tasks"},
		{"GET", "/v1/manual-tasks/" + mtTask},
		{"GET", "/v1/orders/" + mtTask + "/manual-tasks"},
		{"POST", "/v1/manual-tasks/" + mtTask + "/claim"},
		{"POST", "/v1/manual-tasks/" + mtTask + "/release"},
		{"POST", "/v1/manual-tasks/" + mtTask + "/complete"},
		{"POST", "/v1/manual-tasks/" + mtTask + "/fail"},
	}
	for name, tok := range denied {
		for _, rt := range routes {
			rec := rig.do(t, rt.method, rt.path, tok, "k-"+name+rt.path, "{}")
			if rec.Code != http.StatusForbidden || errorCode(t, rec) != "FORBIDDEN" {
				t.Errorf("%s %s %s: status %d %s", name, rt.method, rt.path, rec.Code, rec.Body.String())
			}
		}
	}
	if rec := rig.do(t, "GET", "/v1/manual-tasks", "", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no token: %d", rec.Code)
	}
	if rig.queue.calls != 0 || rig.queue.listCalls != 0 {
		t.Fatalf("a denied caller reached the queue (%d calls)", rig.queue.calls+rig.queue.listCalls)
	}

	// The exact permission on a human token with a subject is enough, without
	// any admin role and without the "order" scope.
	ok := rig.token(t, "usr-1", "Human", PermissionFulfilManual)
	if rec := rig.do(t, "GET", "/v1/manual-tasks", ok, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("permitted caller: %d %s", rec.Code, rec.Body.String())
	}
}

func TestOperatorAndScopeComeFromTheVerifiedToken(t *testing.T) {
	rig := newManualRig(t)
	tok := rig.token(t, "usr-alice", "Human", PermissionFulfilManual)
	rec := rig.do(t, "POST", "/v1/manual-tasks/"+mtTask+"/claim", tok, "claim-1", "",
		"X-Tenant-ID", "99999999-9999-4999-8999-999999999999", "X-Brand-ID", "33333333-3333-4333-8333-333333333333")
	if rec.Code != http.StatusOK {
		t.Fatalf("claim: %d %s", rec.Code, rec.Body.String())
	}
	if rig.queue.operator != "usr-alice" {
		t.Errorf("operator = %q, want the JWT subject", rig.queue.operator)
	}
	if rig.queue.scope.TenantID != mtTenant || rig.queue.scope.BrandID != mtBrand {
		t.Errorf("scope = %+v: headers must not override a non-platform token", rig.queue.scope)
	}
}

func TestAuthMiddlewareBindsTheSubjectAsActor(t *testing.T) {
	v := devVerifier(t)
	tok, _ := v.SignToken(JWTClaims{Sub: "usr-bob", TenantID: mtTenant, Exp: time.Now().Add(time.Minute).Unix()})
	var actor string
	h := AuthMiddleware(v)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor = pgstore.GetActorID(r.Context())
	}))
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if actor != "usr-bob" {
		t.Fatalf("actor = %q, want usr-bob", actor)
	}
}

// ─── Idempotency ─────────────────────────────────────────────────────────────

func TestManualTaskMutationsRequireAnIdempotencyKey(t *testing.T) {
	rig := newManualRig(t)
	tok := rig.token(t, "usr-1", "Human", PermissionFulfilManual)
	for _, action := range []string{"claim", "release", "complete", "fail"} {
		rec := rig.do(t, "POST", "/v1/manual-tasks/"+mtTask+"/"+action, tok, "", "{}")
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "MISSING_IDEMPOTENCY_KEY" {
			t.Errorf("%s without key: %d %s", action, rec.Code, rec.Body.String())
		}
	}
	if rig.queue.calls != 0 {
		t.Fatal("a keyless mutation reached the queue")
	}
}

func TestCompletionReplayAndKeyReuse(t *testing.T) {
	rig := newManualRig(t)
	tok := rig.token(t, "usr-1", "Human", PermissionFulfilManual)
	body := `{"provider_reference":"BTOPS-1","network_identity":"447700900123"}`
	path := "/v1/manual-tasks/" + mtTask + "/complete"

	first := rig.do(t, "POST", path, tok, "complete-1", body)
	if first.Code != http.StatusOK {
		t.Fatalf("complete: %d %s", first.Code, first.Body.String())
	}
	replay := rig.do(t, "POST", path, tok, "complete-1", body)
	if replay.Code != http.StatusOK || replay.Header().Get("Idempotent-Replay") != "true" || replay.Body.String() != first.Body.String() {
		t.Fatalf("replay: %d %q %s", replay.Code, replay.Header().Get("Idempotent-Replay"), replay.Body.String())
	}
	if rig.queue.calls != 1 {
		t.Fatalf("queue called %d times, want 1: the replay must not complete again", rig.queue.calls)
	}
	reused := rig.do(t, "POST", path, tok, "complete-1", `{"provider_reference":"OTHER","network_identity":"447700900123"}`)
	if reused.Code != http.StatusUnprocessableEntity || errorCode(t, reused) != "IDEMPOTENCY_KEY_REUSED" {
		t.Fatalf("key reuse: %d %s", reused.Code, reused.Body.String())
	}
	if rig.queue.calls != 1 {
		t.Fatal("a reused key with a different payload reached the queue")
	}
	if rig.queue.input.ProviderReference != "BTOPS-1" || rig.queue.input.NetworkIdentity != "447700900123" {
		t.Errorf("input passed = %+v", rig.queue.input)
	}
}

// ─── Error mapping ───────────────────────────────────────────────────────────

func TestManualTaskErrorsMapToTheEnvelope(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{ucmanual.ErrTaskNotFound, 404, "NOT_FOUND"},
		{manualtask.ErrNotAssignee, 403, "TASK_ASSIGNED_TO_ANOTHER_OPERATOR"},
		{manualtask.ErrInvalidTransition, 409, "TASK_STATE_CONFLICT"},
		{order.ErrVersionConflict, 409, "CONCURRENT_MODIFICATION"},
		{ucmanual.ErrOrderNotProvisioning, 409, "FULFILMENT_STATE_CONFLICT"},
		{ucmanual.ErrEvidenceUnavailable, 503, "EVIDENCE_UNAVAILABLE"},
		{manualtask.ErrInvalidNetworkID, 422, "VALIDATION_FAILED"},
		{errors.New("db exploded: password=secret"), 500, "INTERNAL_ERROR"},
	}
	for i, c := range cases {
		rig := newManualRig(t)
		rig.queue.err = c.err
		tok := rig.token(t, "usr-1", "Human", PermissionFulfilManual)
		rec := rig.do(t, "POST", "/v1/manual-tasks/"+mtTask+"/complete", tok, "k", `{}`)
		if rec.Code != c.status || errorCode(t, rec) != c.code {
			t.Errorf("case %d (%v): %d %s", i, c.err, rec.Code, rec.Body.String())
		}
		var env map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		for _, field := range []string{"code", "message", "details", "correlation_id", "retryable"} {
			if _, ok := env[field]; !ok {
				t.Errorf("case %d: envelope lacks %s", i, field)
			}
		}
		if strings.Contains(rec.Body.String(), "secret") {
			t.Errorf("internal error detail leaked: %s", rec.Body.String())
		}
	}
}

func TestListValidatesItsFilters(t *testing.T) {
	rig := newManualRig(t)
	tok := rig.token(t, "usr-1", "Human", PermissionFulfilManual)
	for _, q := range []string{"?status=DONE", "?supplier_code=bt%20ops"} {
		if rec := rig.do(t, "GET", "/v1/manual-tasks"+q, tok, "", ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", q, rec.Code)
		}
	}
	if rec := rig.do(t, "GET", "/v1/manual-tasks?status=OPEN&supplier_code=BT_OPS", tok, "", ""); rec.Code != http.StatusOK {
		t.Errorf("valid filters: %d %s", rec.Code, rec.Body.String())
	}
}

func TestManualQueueAnswers503WhenNotConfigured(t *testing.T) {
	v := devVerifier(t)
	router := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), NewHTTPHandler(nil, nil), v,
		http.NotFoundHandler(), idempotency.NewMemoryStore(time.Hour))
	tok, _ := v.SignToken(JWTClaims{Sub: "usr-1", TenantID: mtTenant, IdentityType: "Human",
		Roles: []string{PermissionFulfilManual}, Exp: time.Now().Add(time.Minute).Unix()})
	req := httptest.NewRequest("GET", "/v1/manual-tasks", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestGenericTransitionsReportTheManualQueueAs409(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{manualtask.ErrManualFulfilmentRequired, 409, "MANUAL_FULFILMENT_REQUIRED"},
		{order.ErrVersionConflict, 409, "CONCURRENT_MODIFICATION"},
		{manualtask.ErrManualQueueUnavailable, 503, "MANUAL_QUEUE_UNAVAILABLE"},
	} {
		rec := httptest.NewRecorder()
		if !respondTransitionError(rec, httptest.NewRequest("PATCH", "/", nil), c.err) {
			t.Fatalf("%v not handled", c.err)
		}
		if rec.Code != c.status || errorCode(t, rec) != c.code {
			t.Errorf("%v: %d %s", c.err, rec.Code, rec.Body.String())
		}
	}
	if respondTransitionError(httptest.NewRecorder(), httptest.NewRequest("PATCH", "/", nil), errors.New("other")) {
		t.Error("an unrelated error was claimed; it must keep the existing 422")
	}
}
