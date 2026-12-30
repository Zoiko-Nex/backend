package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	"zoikonex/order-management-provisioning/internal/domain/sim"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

// Tests for GET /v1/orders/{id}/provisioning.
//
// The route exists because provisioning is one-to-one with an order but carries
// its own id, returned only once at creation. Anyone who lost that id previously
// had no way back to a record that plainly exists, so the network-side state of an
// order was unreachable. These tests pin the three behaviours a caller depends on:
// the record is found by order, a missing record is a 404 rather than an error,
// and the lookup is tenant-scoped.

// stubProvUC implements ProvisioningUsecase. Only the methods these tests exercise
// do anything; the rest exist to satisfy the interface.
type stubProvUC struct {
	// byOrder is keyed "tenant|order" so a test can prove the tenant is part of the
	// lookup rather than ignored.
	byOrder map[string]*provisioning.ProvisioningRecord
	err     error
	// gotTenant and gotOrder record what the handler actually asked for.
	gotTenant, gotOrder string
}

func (s *stubProvUC) GetProvisioningByOrder(_ context.Context, tenantID, orderID string) (*provisioning.ProvisioningRecord, error) {
	s.gotTenant, s.gotOrder = tenantID, orderID
	if s.err != nil {
		return nil, s.err
	}
	return s.byOrder[tenantID+"|"+orderID], nil
}

func (s *stubProvUC) CreateProvisioningRecord(context.Context, string, string, string, string, string, string, string, string, string, string, string, string, string) (*provisioning.ProvisioningRecord, error) {
	return nil, nil
}
func (s *stubProvUC) CreateProvisioningRecordWithRoute(context.Context, string, string, string, string, string, string, string, string, string, string, string, string, string, string, string) (*provisioning.ProvisioningRecord, error) {
	return nil, nil
}
func (s *stubProvUC) GetProvisioningRecord(context.Context, string, string) (*provisioning.ProvisioningRecord, error) {
	return nil, nil
}
func (s *stubProvUC) ListProvisioningByCustomer(context.Context, string, string, int, int) ([]*provisioning.ProvisioningRecord, error) {
	return nil, nil
}
func (s *stubProvUC) StartProvisioning(context.Context, string, string) error { return nil }
func (s *stubProvUC) ActivateProvisioning(context.Context, string, string, string, string) error {
	return nil
}
func (s *stubProvUC) SuspendProvisioning(context.Context, string, string, string) error { return nil }
func (s *stubProvUC) ReactivateProvisioning(context.Context, string, string) error      { return nil }
func (s *stubProvUC) DeactivateProvisioning(context.Context, string, string, string) error {
	return nil
}
func (s *stubProvUC) FailProvisioning(context.Context, string, string, string) error { return nil }
func (s *stubProvUC) AddSIMToInventory(context.Context, string, string, string, string, string, string, string, string, string, string, string) (*sim.SIMRecord, error) {
	return nil, nil
}
func (s *stubProvUC) GetSIM(context.Context, string, string) (*sim.SIMRecord, error) { return nil, nil }
func (s *stubProvUC) GetSIMByICCID(context.Context, string, string) (*sim.SIMRecord, error) {
	return nil, nil
}
func (s *stubProvUC) ListSIMsByCustomer(context.Context, string, string, int, int) ([]*sim.SIMRecord, error) {
	return nil, nil
}
func (s *stubProvUC) Holders(context.Context, string, string, string) ([]string, error) {
	return nil, nil
}
func (s *stubProvUC) AssignSIM(context.Context, string, string, string, string, string, string) error {
	return nil
}
func (s *stubProvUC) ActivateSIM(context.Context, string, string, string) error  { return nil }
func (s *stubProvUC) SuspendSIM(context.Context, string, string, string) error   { return nil }
func (s *stubProvUC) ReactivateSIM(context.Context, string, string) error        { return nil }
func (s *stubProvUC) TerminateSIM(context.Context, string, string, string) error { return nil }
func (s *stubProvUC) ReplaceSIM(context.Context, string, string, string) error   { return nil }

// callByOrder invokes the handler with a tenant already on the context, the way
// the tenant middleware would have left it.
func callByOrder(h *HTTPHandler, tenantID, orderID string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/v1/orders/"+orderID+"/provisioning", nil)
	req.SetPathValue("id", orderID)
	req = req.WithContext(context.WithValue(req.Context(), pgstore.TenantIDKey, tenantID))
	rec := httptest.NewRecorder()
	h.GetProvisioningByOrder(rec, req)
	return rec
}

func TestGetProvisioningByOrderReturnsTheRecord(t *testing.T) {
	now := time.Now().UTC()
	stub := &stubProvUC{byOrder: map[string]*provisioning.ProvisioningRecord{
		"tn_1|ord_1": {
			ProvisioningID:   "prov_1",
			OrderID:          "ord_1",
			TenantID:         "tn_1",
			BrandID:          "br_1",
			CustomerID:       "cust_1",
			AccountID:        "acc_1",
			ProductID:        "prod_1",
			Status:           provisioning.StatusInProgress,
			NetworkIdentity:  "8944000000000000001",
			ServiceType:      "MOBILE_DATA",
			JurisdictionCode: "GB",
			ProviderRef:      "rsp_abc",
			CorrelationID:    "cor_1",
			TraceID:          "trc_1",
			CreatedAt:        now,
			UpdatedAt:        now,
		},
	}}
	h := NewHTTPHandler(nil, stub)

	rec := callByOrder(h, "tn_1", "ord_1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("response is not JSON: %v", err)
	}
	for field, want := range map[string]string{
		"id":                "prov_1",
		"order_id":          "ord_1",
		"status":            provisioning.StatusInProgress,
		"network_identity":  "8944000000000000001",
		"provider_ref":      "rsp_abc",
		"jurisdiction_code": "GB",
	} {
		if got[field] != want {
			t.Errorf("%s = %v, want %q", field, got[field], want)
		}
	}
	// The provisioning id is the whole point of the route: without it a caller
	// cannot drive any PATCH action on the record.
	if got["id"] == nil || got["id"] == "" {
		t.Error("response carries no provisioning id, so the caller still cannot act on the record")
	}
}

// No provisioning record for an order is a legitimate state — the commercial order
// exists and network work has not started. It must read as 404, not 500.
func TestGetProvisioningByOrderReturns404WhenNoneStarted(t *testing.T) {
	h := NewHTTPHandler(nil, &stubProvUC{byOrder: map[string]*provisioning.ProvisioningRecord{}})

	rec := callByOrder(h, "tn_1", "ord_nothing_yet")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body: %s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "NOT_FOUND") {
		t.Errorf("body %q should carry the NOT_FOUND code so a client can distinguish it from a fault", rec.Body.String())
	}
}

// Tenancy is not optional: one tenant's order id must never resolve another
// tenant's provisioning record.
func TestGetProvisioningByOrderIsTenantScoped(t *testing.T) {
	stub := &stubProvUC{byOrder: map[string]*provisioning.ProvisioningRecord{
		"tn_1|ord_1": {ProvisioningID: "prov_1", OrderID: "ord_1", TenantID: "tn_1"},
	}}
	h := NewHTTPHandler(nil, stub)

	rec := callByOrder(h, "tn_2", "ord_1")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("a foreign tenant got status %d for another tenant's order; want 404", rec.Code)
	}
	if stub.gotTenant != "tn_2" {
		t.Errorf("handler passed tenant %q to the usecase, want the caller's own %q", stub.gotTenant, "tn_2")
	}
	if stub.gotOrder != "ord_1" {
		t.Errorf("handler passed order %q, want %q", stub.gotOrder, "ord_1")
	}
}

func TestGetProvisioningByOrderSurfacesABackendFailureAs500(t *testing.T) {
	h := NewHTTPHandler(nil, &stubProvUC{err: errors.New("database unreachable")})

	rec := callByOrder(h, "tn_1", "ord_1")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	// A real fault must not be reported as "no provisioning yet" — that would read
	// as an empty state and hide an outage.
	if strings.Contains(rec.Body.String(), "NOT_FOUND") {
		t.Errorf("a backend failure was reported as NOT_FOUND: %s", rec.Body.String())
	}
}

// ZN-ADR-018: internal tenancy and tracing fields must not reach the wire, even
// though the handler populates them on the response struct.
func TestGetProvisioningByOrderDoesNotLeakInternalFields(t *testing.T) {
	stub := &stubProvUC{byOrder: map[string]*provisioning.ProvisioningRecord{
		"forbidden_tenant|ord_1": {
			ProvisioningID: "prov_1",
			OrderID:        "ord_1",
			TenantID:       "forbidden_tenant",
			BrandID:        "forbidden_brand",
			CorrelationID:  "forbidden_correlation",
			TraceID:        "forbidden_trace",
			Status:         provisioning.StatusPending,
		},
	}}
	h := NewHTTPHandler(nil, stub)

	body := callByOrder(h, "forbidden_tenant", "ord_1").Body.String()
	for _, field := range []string{"forbidden", "tenant_id", "brand_id", "correlation_id", "trace_id"} {
		if strings.Contains(body, field) {
			t.Errorf("ZN-ADR-018 violation: %q reached the wire: %s", field, body)
		}
	}
}
