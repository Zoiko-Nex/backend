package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"zoikonex/order-management-provisioning/internal/catalogue"
)

// Issue #226: catalogue refusals reach callers of POST /v1/orders/{id}/items,
// POST /v1/provisioning and POST /v1/order-activations with stable codes and
// fixed messages (no wrapped cause is echoed).
func TestCatalogueRefusalsAreMapped(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{catalogue.ErrNotSellable, http.StatusUnprocessableEntity, "PRODUCT_NOT_SELLABLE"},
		{catalogue.ErrNotInCatalogue, http.StatusUnprocessableEntity, "PRODUCT_NOT_IN_CATALOGUE"},
		{fmt.Errorf("%w: catalogue returned HTTP 500", catalogue.ErrSellabilityUnavailable), http.StatusServiceUnavailable, "CATALOGUE_UNAVAILABLE"},
	} {
		rec := httptest.NewRecorder()
		if !respondRoutingError(rec, httptest.NewRequest(http.MethodPost, "/v1/orders/x/items", nil), tc.err) {
			t.Fatalf("%v not handled", tc.err)
		}
		var body struct{ Code, Message string }
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != tc.status || body.Code != tc.code {
			t.Errorf("%v: %d %s, want %d %s", tc.err, rec.Code, body.Code, tc.status, tc.code)
		}
		if body.Message == tc.err.Error() && tc.code == "CATALOGUE_UNAVAILABLE" {
			t.Error("the wrapped cause must not be echoed")
		}
	}
}
