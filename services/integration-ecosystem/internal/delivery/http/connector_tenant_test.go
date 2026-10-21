package http

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

const (
	callerTenant = "11111111-1111-4111-8111-111111111111"
	otherTenant  = "99999999-9999-4999-8999-999999999999"
)

func registerRequest(ctx context.Context, body string) *http.Request {
	return httptest.NewRequest(http.MethodPost, "/v1/connectors", strings.NewReader(body)).WithContext(ctx)
}

// A tenant admin must not be able to create a connector inside another tenant
// by naming it in the body. Before this was fixed the body tenant_id won over
// the authenticated one.
func TestRegisterConnectorRefusesAnotherTenantInTheBody(t *testing.T) {
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx := context.WithValue(context.Background(), postgres.TenantIDKey, callerTenant)

	rec := httptest.NewRecorder()
	h.RegisterConnector(rec, registerRequest(ctx,
		`{"tenant_id":"`+otherTenant+`","connector_name":"x","provider_name":"nexus","connector_type":"MVNE_PLATFORM","auth_type":"JWT_PASSWORD_GRANT"}`))

	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "TENANT_MISMATCH") {
		t.Fatalf("status %d body %s, want 403 TENANT_MISMATCH", rec.Code, rec.Body)
	}
}

// Without an authenticated tenant there is nothing to register under. This used
// to fall through to the all-zero tenant.
func TestRegisterConnectorRequiresAnAuthenticatedTenant(t *testing.T) {
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}

	rec := httptest.NewRecorder()
	h.RegisterConnector(rec, registerRequest(context.Background(),
		`{"tenant_id":"`+otherTenant+`","connector_name":"x","provider_name":"nexus"}`))

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", rec.Code)
	}
}

func TestRegisterConnectorRefusesAMalformedBrand(t *testing.T) {
	h := &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx := context.WithValue(context.Background(), postgres.TenantIDKey, callerTenant)

	rec := httptest.NewRecorder()
	h.RegisterConnector(rec, registerRequest(ctx, `{"brand_id":"not-a-uuid","connector_name":"x","provider_name":"nexus"}`))

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d, want 422", rec.Code)
	}
}
