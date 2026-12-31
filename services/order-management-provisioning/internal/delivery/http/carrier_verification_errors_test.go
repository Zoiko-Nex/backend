package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zoikonex/order-management-provisioning/internal/catalogue"
	domain "zoikonex/order-management-provisioning/internal/domain/activation"
)

// Issue #230: the carrier-code verification refusals of POST
// /v1/order-activations and the ACTIVE-only refusal of a new order item reach
// callers with stable codes and fixed messages (no cause is echoed).
func TestCarrierVerificationRefusalsAreMapped(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{domain.ErrCarrierCodesNotVerified, http.StatusUnprocessableEntity, "PRODUCT_CARRIER_CODES_NOT_VERIFIED"},
		{domain.ErrProviderMappingMismatch, http.StatusUnprocessableEntity, "PROVIDER_MAPPING_MISMATCH"},
		{domain.ErrProviderBillingUnverifiable, http.StatusUnprocessableEntity, "PROVIDER_BILLING_UNVERIFIABLE"},
		{fmt.Errorf("%w: provider gateway: 404 NOT_FOUND: SYN-PLAN-1", domain.ErrCarrierVerificationUnavailable), http.StatusServiceUnavailable, "CARRIER_VERIFICATION_UNAVAILABLE"},
		{catalogue.ErrNotActive, http.StatusUnprocessableEntity, "PRODUCT_NOT_ACTIVE"},
	} {
		rec := httptest.NewRecorder()
		(&HTTPHandler{}).respondActivationError(rec, httptest.NewRequest(http.MethodPost, "/v1/order-activations", nil), tc.err)
		var body struct{ Code, Message string }
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != tc.status || body.Code != tc.code {
			t.Errorf("%v: %d %s, want %d %s", tc.err, rec.Code, body.Code, tc.status, tc.code)
		}
		if strings.Contains(rec.Body.String(), "SYN-PLAN-1") {
			t.Errorf("%v: the wrapped cause was echoed", tc.err)
		}
	}
	rec := httptest.NewRecorder()
	if !respondRoutingError(rec, httptest.NewRequest(http.MethodPost, "/v1/orders/x/items", nil), catalogue.ErrNotActive) ||
		rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "PRODUCT_NOT_ACTIVE") {
		t.Fatalf("order item ErrNotActive: %d %s", rec.Code, rec.Body)
	}
}
