package http

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	domconn "zoikonex/integration-ecosystem/internal/domain/connector"
	connectorUC "zoikonex/integration-ecosystem/internal/usecase/connector"
)

type suspendedConnector struct{ connectorUC.ConnectorUsecase }

func (suspendedConnector) conn() *domconn.Connector {
	return &domconn.Connector{ConnectorID: "c1", TenantID: "tenant-secret", VaultCredentialPath: "vault-secret",
		Status: domconn.StatusSuspended, SuspendedFrom: domconn.StatusSandbox}
}
func (s suspendedConnector) GetConnector(context.Context, string) (*domconn.Connector, error) {
	return s.conn(), nil
}
func (s suspendedConnector) SetTimeout(context.Context, string, int, string) (*domconn.Connector, error) {
	return s.conn(), nil
}

// The console tells the operator where resuming leads, so the state must be in
// the answer; the tenant and the Vault path must not be (ZN-ADR-018).
func TestConnectorAnswersCarrySuspendedFromAndNothingInternal(t *testing.T) {
	h := &HTTPHandler{connectorUsecase: suspendedConnector{}, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for name, call := range map[string]http.HandlerFunc{"get": h.GetConnector, "timeout": h.SetConnectorTimeout} {
		r := httptest.NewRequest(http.MethodPatch, "/v1/connectors/c1", bytes.NewBufferString(`{"timeout_ms":30000}`))
		r.SetPathValue("id", "c1")
		w := httptest.NewRecorder()
		call(w, r)
		body := w.Body.String()
		if w.Code != http.StatusOK || !json.Valid([]byte(body)) || !strings.Contains(body, `"suspended_from":"SANDBOX"`) {
			t.Errorf("%s: %d %s", name, w.Code, body)
		}
		if strings.Contains(body, "tenant-secret") || strings.Contains(body, "vault-secret") {
			t.Errorf("%s: internal fields returned: %s", name, body)
		}
	}
}
