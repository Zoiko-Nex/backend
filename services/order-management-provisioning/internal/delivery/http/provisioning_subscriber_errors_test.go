package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

// Tests for how POST /v1/provisioning reports subscriber-ownership outcomes.
//
// No service in ZoikoNex yet owns subscriber records or exposes an ownership
// lookup, so OMP refuses provisioning that carries a subscriber_id. That refusal
// is a dependency outage (503 SUBSCRIBER_OWNERSHIP_UNAVAILABLE), and it must stay
// distinguishable from a subscriber that was checked and rejected (422) and from
// a missing order (404).

// createErrProvUC returns a fixed error from CreateProvisioningRecord.
type createErrProvUC struct {
	stubProvUC
	err error
}

func (s *createErrProvUC) CreateProvisioningRecord(context.Context, string, string, string, string, string, string, string, string, string, string, string, string, string) (*provisioning.ProvisioningRecord, error) {
	return nil, s.err
}
func (s *createErrProvUC) CreateProvisioningRecordWithRoute(context.Context, string, string, string, string, string, string, string, string, string, string, string, string, string, string, string) (*provisioning.ProvisioningRecord, error) {
	return nil, s.err
}

func callCreateProvisioning(h *HTTPHandler) *httptest.ResponseRecorder {
	body := `{"order_id":"ord_1","customer_id":"cust_1","account_id":"acc_1","subscriber_id":"sub_1",` +
		`"product_id":"prod_1","network_identity":"net","service_type":"MOBILE_VOICE","jurisdiction_code":"US"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/provisioning", strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), pgstore.TenantIDKey, "tn_1"))
	rec := httptest.NewRecorder()
	h.CreateProvisioning(rec, req)
	return rec
}

func decodeErrorBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("response is not JSON: %v (%s)", err, rec.Body.String())
	}
	return got
}

func TestCreateProvisioningSubscriberOwnershipUnavailableIs503(t *testing.T) {
	cases := map[string]error{
		"no lookup configured": ucprov.ErrNoSubscriberOwnershipLookup,
		// The usecase joins the lookup's own failure; its text must not reach the caller.
		"lookup failed": errors.Join(ucprov.ErrNoSubscriberOwnershipLookup,
			errors.New("dial tcp 10.0.0.9:443: connection refused (internal-host.example)")),
	}
	for name, err := range cases {
		t.Run(name, func(t *testing.T) {
			rec := callCreateProvisioning(NewHTTPHandler(nil, &createErrProvUC{err: err}))
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503 (body: %s)", rec.Code, rec.Body.String())
			}
			got := decodeErrorBody(t, rec)
			if got["error"] != "SUBSCRIBER_OWNERSHIP_UNAVAILABLE" {
				t.Errorf("error = %v, want SUBSCRIBER_OWNERSHIP_UNAVAILABLE", got["error"])
			}
			msg, _ := got["message"].(string)
			if !strings.Contains(msg, "Subscriber ownership validation is currently unavailable") {
				t.Errorf("message = %q, want the fixed unavailability message", msg)
			}
			for _, leak := range []string{"10.0.0.9", "internal-host", "no subscriber lookup configured"} {
				if strings.Contains(rec.Body.String(), leak) {
					t.Errorf("response leaks internal detail %q: %s", leak, rec.Body.String())
				}
			}
		})
	}
}

// Existing mappings are unchanged: a subscriber that was checked and rejected is
// still 422, a missing order is still 404, and neither is reported as 503.
func TestCreateProvisioningOtherErrorMappingsAreUnchanged(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode int
		wantErr  string
	}{
		{"subscriber not owned", ucprov.ErrSubscriberNotOwned, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION"},
		{"subscriber does not match order", ucprov.ErrSubscriberOrderMismatch, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION"},
		{"customer/account mismatch", ucprov.ErrOrderPartyMismatch, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION"},
		{"order not found", ucprov.ErrOrderNotFound, http.StatusNotFound, "NOT_FOUND"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := callCreateProvisioning(NewHTTPHandler(nil, &createErrProvUC{err: tc.err}))
			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantCode, rec.Body.String())
			}
			if got := decodeErrorBody(t, rec); got["error"] != tc.wantErr {
				t.Errorf("error = %v, want %s", got["error"], tc.wantErr)
			}
		})
	}
}

// assignErrProvUC returns a fixed error from AssignSIM.
type assignErrProvUC struct {
	stubProvUC
	err error
}

func (s *assignErrProvUC) AssignSIM(context.Context, string, string, string, string, string, string) error {
	return s.err
}

// PATCH /v1/sims/{id} ASSIGN uses the same ownership mapping as CreateProvisioning.
func TestUpdateSIMAssignOwnershipErrorMapping(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode int
		wantErr  string
	}{
		{"order missing or another tenant's", ucprov.ErrOrderNotFound, http.StatusNotFound, "NOT_FOUND"},
		{"no order id", ucprov.ErrSIMAssignmentRequiresOrder, http.StatusBadRequest, "INVALID_INPUT"},
		{"subscriber ownership unavailable", errors.Join(ucprov.ErrNoSubscriberOwnershipLookup, errors.New("dial internal-host")),
			http.StatusServiceUnavailable, "SUBSCRIBER_OWNERSHIP_UNAVAILABLE"},
		{"customer/account mismatch", ucprov.ErrOrderPartyMismatch, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION"},
		{"subscriber mismatch", ucprov.ErrSubscriberOrderMismatch, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION"},
		{"subscriber not owned", ucprov.ErrSubscriberNotOwned, http.StatusUnprocessableEntity, "BUSINESS_RULE_VIOLATION"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHTTPHandler(nil, &assignErrProvUC{err: tc.err})
			body := `{"action":"ASSIGN","customer_id":"cust_1","account_id":"acc_1","subscriber_id":"sub_1","order_id":"ord_1"}`
			req := httptest.NewRequest(http.MethodPatch, "/v1/sims/sim_1", strings.NewReader(body))
			req.SetPathValue("id", "sim_1")
			req = req.WithContext(context.WithValue(req.Context(), pgstore.TenantIDKey, "tn_1"))
			rec := httptest.NewRecorder()
			h.UpdateSIM(rec, req)

			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantCode, rec.Body.String())
			}
			if got := decodeErrorBody(t, rec); got["error"] != tc.wantErr {
				t.Errorf("error = %v, want %s", got["error"], tc.wantErr)
			}
			if strings.Contains(rec.Body.String(), "internal-host") {
				t.Errorf("response leaks the lookup cause: %s", rec.Body.String())
			}
		})
	}
}
