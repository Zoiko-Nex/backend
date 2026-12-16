package http

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/idempotency"

	"zoikonex/integration-ecosystem/internal/config"
)

// POST /v1/dlq writes a record into the tenant's DLQ. Like replay, write-off and
// approve beside it, it needs its own scope, integration:dlq:write. These run
// through the real router, so they prove the route is mounted with the scope.
func TestDLQEnqueueRequiresTheWriteScope(t *testing.T) {
	v := isoVerifier(t)
	conns := &isoConnectors{owner: map[string]string{isoNexusB: isoOtherTenant, isoNexusOwn: isoTokenTenant}}
	dlq := &isoDLQ{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := NewHTTPServer(config.Config{HTTPAddr: ":0"}, logger,
		&HTTPHandler{logger: logger, connectorUsecase: conns, dlqUsecase: dlq}, v, idempotency.NewMemoryStore(time.Hour),
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))

	enqueue := func(token, connectorID string) *httptest.ResponseRecorder {
		body := `{"connector_id":"` + connectorID + `","event_type":"SyntheticFailure","payload_json":"{\"synthetic\":true}","failure_reason":"synthetic"}`
		req := httptest.NewRequest(http.MethodPost, "/v1/dlq", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(rec, req)
		return rec
	}

	for _, tc := range []struct {
		name  string
		token string
	}{
		{"missing scope", isoToken(t, v)},
		{"insufficient scope (replay)", isoToken(t, v, "integration:dlq:replay")},
		{"insufficient scope (write-off, approve)", isoToken(t, v, "integration:dlq:writeoff", "integration:dlq:approve")},
		{"insufficient scope (connector write)", isoToken(t, v, "integration:connector:write")},
		{"tenant-issued platform role", isoToken(t, v, "role_platform_admin", "Platform Owner")},
	} {
		rec := enqueue(tc.token, isoNexusOwn)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "INSUFFICIENT_SCOPE") {
			t.Errorf("%s: %d %s, want 403 INSUFFICIENT_SCOPE", tc.name, rec.Code, rec.Body)
		}
	}
	if len(dlq.enqueued) != 0 {
		t.Fatalf("refused requests reached the DLQ: %+v", dlq.enqueued)
	}

	// Valid scope, another tenant's connector: 404, exactly like a missing one.
	scopedToken := isoToken(t, v, "integration:dlq:write")
	for _, id := range []string{isoNexusB, isoMissing} {
		if rec := enqueue(scopedToken, id); rec.Code != http.StatusNotFound {
			t.Errorf("valid scope, connector %s: %d %s, want 404", id, rec.Code, rec.Body)
		}
	}
	if len(dlq.enqueued) != 0 {
		t.Fatalf("a cross-tenant connector reached the DLQ: %+v", dlq.enqueued)
	}

	// Valid scope, own connector; and the admin roles that legitimately hold it.
	for _, tc := range []struct {
		name  string
		token string
	}{
		{"integration:dlq:write", scopedToken},
		{"tenant admin", isoToken(t, v, "role_tenant_admin")},
		{"platform admin", isoTokenAs(t, v, true, "role_platform_admin")},
	} {
		before := len(dlq.enqueued)
		rec := enqueue(tc.token, isoNexusOwn)
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s, own connector: %d %s, want 201", tc.name, rec.Code, rec.Body)
		}
		if len(dlq.enqueued) != before+1 || dlq.enqueued[before].TenantID != isoTokenTenant || dlq.enqueued[before].ConnectorID != isoNexusOwn {
			t.Fatalf("%s: enqueued as %+v", tc.name, dlq.enqueued)
		}
	}
}
