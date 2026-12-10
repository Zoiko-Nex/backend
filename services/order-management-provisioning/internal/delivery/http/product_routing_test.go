package http

// Product fulfilment routing (issue #70) at the HTTP boundary: typed error
// responses through the real router and middleware chain, and idempotent
// replay of POST /v1/provisioning. The routing decision itself is tested
// against the real usecases in internal/usecase/manualtask. Synthetic data only.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/idempotency"

	"zoikonex/order-management-provisioning/internal/domain/fulfilmentroute"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	"zoikonex/order-management-provisioning/internal/usecase/fulfilmentgate"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

// stubRoutedProvs records what the provisioning handlers pass down. Methods
// not overridden panic via the nil embedded interface.
type stubRoutedProvs struct {
	ucprov.ProvisioningUsecase
	mu                   sync.Mutex
	creates              int
	tenant, brand        string
	route, supplier      string
	createErr, updateErr error
}

func (s *stubRoutedProvs) CreateProvisioningRecordWithRoute(_ context.Context, route, supplier string,
	_, orderID, tenantID, brandID, customerID, accountID, subscriberID, productID, _, serviceType, jurisdiction, correlationID, _ string,
) (*provisioning.ProvisioningRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.creates++
	s.tenant, s.brand, s.route, s.supplier = tenantID, brandID, route, supplier
	if s.createErr != nil {
		return nil, s.createErr
	}
	return &provisioning.ProvisioningRecord{
		ProvisioningID: "c0000000-0000-4000-8000-000000000001", OrderID: orderID, TenantID: tenantID, BrandID: brandID,
		CustomerID: customerID, AccountID: accountID, SubscriberID: subscriberID, ProductID: productID,
		ServiceType: serviceType, JurisdictionCode: jurisdiction, Status: provisioning.StatusPending,
		FulfilmentRoute: provisioning.RouteManual, SupplierCode: "SYNTH_OPS",
		RoutingPolicyID: "f0000000-0000-4000-8000-000000000001", CorrelationID: correlationID, CreatedAt: time.Now(),
	}, nil
}

func (s *stubRoutedProvs) StartProvisioning(context.Context, string, string) error {
	return s.updateErr
}
func (s *stubRoutedProvs) ActivateProvisioning(context.Context, string, string, string, string) error {
	return s.updateErr
}

const (
	rtTenant = "11111111-1111-4111-8111-111111111111"
	rtBrand  = "22222222-2222-4222-8222-222222222222"
	rtProv   = "c0000000-0000-4000-8000-000000000001"
)

func newRoutingRouter(t *testing.T, uc *stubRoutedProvs) (http.Handler, string) {
	t.Helper()
	v := devVerifier(t)
	tok, err := v.SignToken(JWTClaims{
		Sub: "usr-synthetic", TenantID: rtTenant, BrandID: rtBrand, Roles: []string{"order:write"},
		Exp: time.Now().Add(5 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), NewHTTPHandler(nil, uc), v,
		http.NotFoundHandler(), idempotency.NewMemoryStore(time.Hour))
	return router, tok
}

const routedCreateBody = `{"order_id":"44444444-4444-4444-8444-444444444444","customer_id":"55555555-5555-4555-8555-555555555555",` +
	`"account_id":"66666666-6666-4666-8666-666666666666","product_id":"a0000000-0000-4000-8000-0000000000a2","service_type":"SYNTHETIC"}`

func TestProvisioningRoutingErrorsAreTypedResponses(t *testing.T) {
	createCases := []struct {
		err    error
		status int
		code   string
	}{
		{fulfilmentroute.ErrProductNotClassified, http.StatusUnprocessableEntity, "PRODUCT_NOT_CLASSIFIED"},
		{fulfilmentroute.ErrProductRequired, http.StatusBadRequest, "INVALID_INPUT"},
		{fulfilmentroute.ErrProductNotOnOrder, http.StatusUnprocessableEntity, "PRODUCT_NOT_ON_ORDER"},
		{fulfilmentroute.ErrRoutingConflict, http.StatusUnprocessableEntity, "FULFILMENT_ROUTE_CONFLICT"},
		{errors.Join(fulfilmentroute.ErrRoutingUnavailable, errors.New("synthetic-internal-detail")), http.StatusServiceUnavailable, "FULFILMENT_ROUTING_UNAVAILABLE"},
		{errors.Join(fulfilmentroute.ErrInvalidPolicy, errors.New("synthetic-internal-detail")), http.StatusServiceUnavailable, "FULFILMENT_ROUTE_MISCONFIGURED"},
		{provisioning.ErrDuplicateProvisioning, http.StatusConflict, "DUPLICATE_PROVISIONING"},
		{ucprov.ErrOrderNotFound, http.StatusNotFound, "NOT_FOUND"},
	}
	for i, c := range createCases {
		uc := &stubRoutedProvs{createErr: c.err}
		router, tok := newRoutingRouter(t, uc)
		rec := doJSON(router, "POST", "/v1/provisioning", tok, "rt-create-"+string(rune('a'+i)), routedCreateBody)
		if rec.Code != c.status || bodyCode(rec.Body.String()) != c.code {
			t.Errorf("%v: %d %s, want %d %s", c.err, rec.Code, rec.Body.String(), c.status, c.code)
		}
		if strings.Contains(rec.Body.String(), "synthetic-internal-detail") {
			t.Errorf("%v: response echoed the internal cause: %s", c.err, rec.Body.String())
		}
	}

	updateCases := []struct {
		action string
		err    error
		status int
		code   string
	}{
		{"START", ucprov.ErrAPIFulfilmentUnavailable, http.StatusServiceUnavailable, "API_FULFILMENT_UNAVAILABLE"},
		{"START", errors.Join(ucprov.ErrAPIFulfilmentFailed, errors.New("synthetic-internal-detail")), http.StatusBadGateway, "API_FULFILMENT_FAILED"},
		{"ACTIVATE", ucprov.ErrAPIFulfilmentRequired, http.StatusConflict, "API_FULFILMENT_REQUIRED"},
	}
	for i, c := range updateCases {
		uc := &stubRoutedProvs{updateErr: c.err}
		router, tok := newRoutingRouter(t, uc)
		rec := doJSON(router, "PATCH", "/v1/provisioning/"+rtProv, tok, "rt-update-"+string(rune('a'+i)),
			`{"action":"`+c.action+`","provider_ref":"CALLER-REF"}`)
		if rec.Code != c.status || bodyCode(rec.Body.String()) != c.code {
			t.Errorf("%s %v: %d %s, want %d %s", c.action, c.err, rec.Code, rec.Body.String(), c.status, c.code)
		}
		if strings.Contains(rec.Body.String(), "synthetic-internal-detail") {
			t.Errorf("%s: response echoed the internal cause", c.action)
		}
	}
}

// A replayed create returns the stored response and reaches the usecase once.
// The tenant and brand come from the token; the caller's route fields are
// passed to the usecase only to be checked against the policy.
func TestRoutedProvisioningCreateReplayIsIdempotent(t *testing.T) {
	uc := &stubRoutedProvs{}
	router, tok := newRoutingRouter(t, uc)
	body := strings.TrimSuffix(routedCreateBody, "}") + `,"fulfilment_route":"MANUAL","supplier_code":"SYNTH_OPS","tenant_id":"99999999-9999-4999-8999-999999999999"}`

	first := doJSON(router, "POST", "/v1/provisioning", tok, "rt-replay-1", body)
	second := doJSON(router, "POST", "/v1/provisioning", tok, "rt-replay-1", body)
	if first.Code != http.StatusCreated || second.Code != http.StatusCreated {
		t.Fatalf("statuses %d/%d: %s", first.Code, second.Code, second.Body.String())
	}
	if first.Body.String() != second.Body.String() {
		t.Fatalf("replay body differs:\n%s\n%s", first.Body.String(), second.Body.String())
	}
	if uc.creates != 1 {
		t.Fatalf("usecase creates = %d, want 1", uc.creates)
	}
	if uc.tenant != rtTenant || uc.brand != rtBrand || uc.route != "MANUAL" || uc.supplier != "SYNTH_OPS" {
		t.Fatalf("usecase got tenant=%q brand=%q route=%q supplier=%q", uc.tenant, uc.brand, uc.route, uc.supplier)
	}
	// The same key with a different body is refused, not re-executed.
	other := doJSON(router, "POST", "/v1/provisioning", tok, "rt-replay-1", routedCreateBody)
	if other.Code < 400 || uc.creates != 1 {
		t.Fatalf("same key, different body: %d, creates=%d", other.Code, uc.creates)
	}
}

func doJSON(router http.Handler, method, path, token, idemKey, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// bodyCode returns the error code of either envelope this service writes
// ("code" from writeErrorReq, "error" from respondError).
func bodyCode(body string) string {
	var m map[string]any
	_ = json.Unmarshal([]byte(body), &m)
	if c, ok := m["code"].(string); ok {
		return c
	}
	c, _ := m["error"].(string)
	return c
}

// stubActivateOrders returns err from ActivateOrder. Other methods panic via
// the nil embedded interface.
type stubActivateOrders struct {
	ucorder.OrderUsecase
	err   error
	calls int
}

func (s *stubActivateOrders) ActivateOrder(context.Context, string, string) error {
	s.calls++
	return s.err
}

func TestOrderActivationGateErrorsAreTypedResponses(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{fmt.Errorf("%w: product a0000000-0000-4000-8000-0000000000a1 has no provisioning record", fulfilmentgate.ErrFulfilmentIncomplete), http.StatusConflict, "FULFILMENT_INCOMPLETE"},
		{errors.Join(fulfilmentroute.ErrRoutingUnavailable, errors.New("synthetic-internal-detail")), http.StatusServiceUnavailable, "FULFILMENT_ROUTING_UNAVAILABLE"},
	}
	for i, c := range cases {
		orders := &stubActivateOrders{err: c.err}
		v := devVerifier(t)
		tok, err := v.SignToken(JWTClaims{Sub: "usr-synthetic", TenantID: rtTenant, BrandID: rtBrand,
			Roles: []string{"order:write"}, Exp: time.Now().Add(5 * time.Minute).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		router := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), NewHTTPHandler(orders, nil), v,
			http.NotFoundHandler(), idempotency.NewMemoryStore(time.Hour))
		rec := doJSON(router, "PATCH", "/v1/orders/44444444-4444-4444-8444-444444444444", tok,
			fmt.Sprintf("rt-activate-%d", i), `{"action":"ACTIVATE","provider_ref":"CALLER-REF"}`)
		if rec.Code != c.status || bodyCode(rec.Body.String()) != c.code || orders.calls != 1 {
			t.Errorf("%v: %d %s (calls %d), want %d %s", c.err, rec.Code, rec.Body.String(), orders.calls, c.status, c.code)
		}
		if strings.Contains(rec.Body.String(), "synthetic-internal-detail") {
			t.Errorf("response echoed the internal cause: %s", rec.Body.String())
		}
	}
}

// stubAddItemOrders returns err from AddOrderItem. Other methods panic via the
// nil embedded interface.
type stubAddItemOrders struct {
	ucorder.OrderUsecase
	err   error
	calls int
}

func (s *stubAddItemOrders) AddOrderItem(context.Context, string, string, string, string, string, string,
	string, string, string, int, int64) (*orderitem.OrderItem, error) {
	s.calls++
	return nil, s.err
}

func TestOrderItemAdditionGateErrorsAreTypedResponses(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{fmt.Errorf("%w (order 44444444-4444-4444-8444-444444444444 is ACTIVE)", fulfilmentgate.ErrOrderItemsClosed), http.StatusConflict, "ORDER_ITEMS_CLOSED"},
		{errors.Join(fulfilmentroute.ErrRoutingUnavailable, errors.New("synthetic-internal-detail")), http.StatusServiceUnavailable, "FULFILMENT_ROUTING_UNAVAILABLE"},
		{ucorder.ErrOrderNotFound, http.StatusNotFound, "NOT_FOUND"},
	}
	for i, c := range cases {
		orders := &stubAddItemOrders{err: c.err}
		v := devVerifier(t)
		tok, err := v.SignToken(JWTClaims{Sub: "usr-synthetic", TenantID: rtTenant, BrandID: rtBrand,
			Roles: []string{"order:write"}, Exp: time.Now().Add(5 * time.Minute).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		router := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), NewHTTPHandler(orders, nil), v,
			http.NotFoundHandler(), idempotency.NewMemoryStore(time.Hour))
		rec := doJSON(router, "POST", "/v1/orders/44444444-4444-4444-8444-444444444444/items", tok,
			fmt.Sprintf("rt-add-item-%d", i),
			`{"product_id":"a0000000-0000-4000-8000-0000000000a9","catalog_version_id":"cat","quantity":1,"amount_minor_units":100,"currency_code":"GBP"}`)
		if rec.Code != c.status || bodyCode(rec.Body.String()) != c.code || orders.calls != 1 {
			t.Errorf("%v: %d %s (calls %d), want %d %s", c.err, rec.Code, rec.Body.String(), orders.calls, c.status, c.code)
		}
		if strings.Contains(rec.Body.String(), "synthetic-internal-detail") {
			t.Errorf("response echoed the internal cause: %s", rec.Body.String())
		}
	}
}
