package http

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/authz"
	"github.com/zoiko/zoikonex/packages/platform/idempotency"

	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
)

// stubItemsUC records the tenant the order-item handlers pass down. Methods not
// overridden panic via the nil embedded interface.
type stubItemsUC struct {
	ucorder.OrderUsecase
	gotTenant string
	err       error
}

func (s *stubItemsUC) AddOrderItem(_ context.Context, tenantID, _, orderID, _, _, _, _, _, _ string, qty int, _ int64) (*orderitem.OrderItem, error) {
	s.gotTenant = tenantID
	if s.err != nil {
		return nil, s.err
	}
	return &orderitem.OrderItem{OrderItemID: "item_1", OrderID: orderID, TenantID: tenantID, Quantity: qty, CreatedAt: time.Now()}, nil
}

func (s *stubItemsUC) ListOrderItems(_ context.Context, tenantID, _ string) ([]*orderitem.OrderItem, error) {
	s.gotTenant = tenantID
	return nil, s.err
}

// itemRequest builds a request with the tenant AuthMiddleware would have bound
// from the verified token. The body and X-Tenant-ID header both name another
// tenant, to prove neither is used.
func itemRequest(method, tenantID string) *http.Request {
	body := `{"tenant_id":"tn_b","product_id":"p","catalog_version_id":"c","quantity":1,"currency_code":"USD"}`
	r := httptest.NewRequest(method, "/v1/orders/ord_a/items", strings.NewReader(body))
	r.Header.Set("X-Tenant-ID", "tn_b")
	r.SetPathValue("id", "ord_a")
	return r.WithContext(context.WithValue(r.Context(), pgstore.TenantIDKey, tenantID))
}

func TestOrderItemHandlersUseTheTokenTenantNotBodyOrHeader(t *testing.T) {
	uc := &stubItemsUC{}
	h := NewHTTPHandler(uc, nil)

	rec := httptest.NewRecorder()
	h.AddOrderItem(rec, itemRequest(http.MethodPost, "tn_a"))
	if rec.Code != http.StatusCreated || uc.gotTenant != "tn_a" {
		t.Fatalf("AddOrderItem: status %d, tenant %q; want 201 with tn_a", rec.Code, uc.gotTenant)
	}

	rec = httptest.NewRecorder()
	h.ListOrderItems(rec, itemRequest(http.MethodGet, "tn_a"))
	if rec.Code != http.StatusOK || uc.gotTenant != "tn_a" {
		t.Fatalf("ListOrderItems: status %d, tenant %q; want 200 with tn_a", rec.Code, uc.gotTenant)
	}
}

func TestOrderItemHandlersReturn404ForAnotherTenantsOrder(t *testing.T) {
	h := NewHTTPHandler(&stubItemsUC{err: ucorder.ErrOrderNotFound}, nil)

	for name, call := range map[string]func(http.ResponseWriter, *http.Request){
		"AddOrderItem": h.AddOrderItem, "ListOrderItems": h.ListOrderItems,
	} {
		rec := httptest.NewRecorder()
		call(rec, itemRequest(http.MethodPost, "tn_b"))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: expected 404, got %d (%s)", name, rec.Code, rec.Body.String())
		}
	}
}

func TestOrderItemHandlersRefuseAMissingTenant(t *testing.T) {
	h := NewHTTPHandler(&stubItemsUC{err: ucorder.ErrMissingTenant}, nil)

	for name, call := range map[string]func(http.ResponseWriter, *http.Request){
		"AddOrderItem": h.AddOrderItem, "ListOrderItems": h.ListOrderItems,
	} {
		rec := httptest.NewRecorder()
		call(rec, itemRequest(http.MethodPost, ""))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: expected 400, got %d", name, rec.Code)
		}
	}
}

// ─── AuthenticateBearer (the gRPC entry to the same JWT rules) ────────────────

func devVerifier(t *testing.T) *JWTVerifier {
	t.Helper()
	t.Setenv("ALLOW_DEV_JWT", "true")
	t.Setenv("JWT_EXPECTED_ISSUER", "")
	t.Setenv("JWT_EXPECTED_AUDIENCE", "")
	v, err := NewJWTVerifier("")
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	return v
}

func sign(t *testing.T, v *JWTVerifier, tenant string, roles ...string) string {
	t.Helper()
	tok, err := v.SignToken(JWTClaims{
		Sub: "usr_1", TenantID: tenant, BrandID: "brnd_x",
		Roles: roles, Exp: time.Now().Add(5 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return tok
}

// Orders and lines are customers' records: support staff see them on the
// customer page only, over gRPC as over HTTP.
func TestRecordsNeedTheBackOfficePermission(t *testing.T) {
	v := devVerifier(t)
	router := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), NewHTTPHandler(nil, nil), v, http.NotFoundHandler(), idempotency.NewMemoryStore(time.Hour))
	const id = "525b678e-4930-46aa-ad31-fbb0863402a6"
	token := sign(t, v, "ten_"+id, "order:*", "customer:record:read")
	for _, path := range []string{"/v1/orders", "/v1/orders/" + id, "/v1/customers/" + id + "/sims", "/v1/order-activations/active", "/v1/provisioning/" + id} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), authz.RecordRefused) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if _, _, err := AuthenticateBearer(v, token, "order:read", "", ""); !errors.Is(err, ErrMissingScope) {
		t.Errorf("gRPC read: %v", err)
	}
	if _, _, err := AuthenticateBearer(v, token, "order:write", "", ""); err != nil {
		t.Errorf("gRPC write: %v", err)
	}
}

func TestAuthenticateBearerResolvesTheTenantFromTheVerifiedClaim(t *testing.T) {
	v := devVerifier(t)

	tenant, brand, err := AuthenticateBearer(v, sign(t, v, "ten_a", "order:*", authz.RecordWork), "order:read", "tn_b", "br_b")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tenant != "a" || brand != "x" {
		t.Fatalf("expected the claim's tenant/brand a/x (header ignored for a non-platform role), got %q/%q", tenant, brand)
	}
}

func TestAuthenticateBearerKeepsThePlatformAdminOverride(t *testing.T) {
	v := devVerifier(t)

	tenant, _, err := AuthenticateBearer(v, sign(t, v, "ten_a", "role_platform_admin"), "order:read", "ten_b", "")
	if err != nil || tenant != "b" {
		t.Fatalf("expected the platform-admin override to tenant b, got %q, %v", tenant, err)
	}
}

func TestAuthenticateBearerRefusals(t *testing.T) {
	v := devVerifier(t)
	other := devVerifier(t) // a different signing key

	cases := map[string]struct {
		verifier *JWTVerifier
		token    string
		want     error
	}{
		"no verifier":         {nil, sign(t, v, "ten_a", "order:*"), nil},
		"garbage token":       {v, "not-a-jwt", ErrMalformed},
		"wrong signing key":   {v, sign(t, other, "ten_a", "order:*"), ErrInvalidSig},
		"missing order scope": {v, sign(t, v, "ten_a", "billing_viewer"), ErrMissingScope},
		"no tenant claim":     {v, sign(t, v, "", "order:*"), ErrMissingTenantClaim},
		// A role whose name only mentions the domain no longer passes (#117).
		"role name only": {v, sign(t, v, "ten_a", "order_manager"), ErrMissingScope},
		// A read grant does not pass a call that needs order:write.
		"read grant on a write": {v, sign(t, v, "ten_a", "order:read"), ErrMissingScope},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tenant, _, err := AuthenticateBearer(tc.verifier, tc.token, "order:write", "tn_b", "")
			if err == nil || tenant != "" {
				t.Fatalf("expected a refusal, got tenant %q, err %v", tenant, err)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("expected %v, got %v", tc.want, err)
			}
		})
	}
}
