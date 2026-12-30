package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/payments/internal/repository/postgres"
)

func TestBillRefundIsForBillingOnly(t *testing.T) {
	v := devVerifier(t)
	const asked, platform = "10000000-0000-0000-0000-000000000001", "90000000-0000-0000-0000-000000000009"
	for name, c := range map[string]struct {
		platform     bool
		role, tenant string
		want         int
		saw          string
	}{
		"billing":         {true, ScopeBillRefund, asked, 201, asked + asked},
		"no tenant named": {true, ScopeBillRefund, "", 400, ""},
		"a tenant's own":  {false, ScopeBillRefund, asked, 403, ""},
		"another scope":   {true, "payments:write", asked, 403, ""},
		"platform admin":  {true, "role_platform_admin", asked, 403, ""},
	} {
		var saw string
		h := forServices(v, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			db, _ := r.Context().Value(postgres.TenantIDKey).(string)
			saw = getTenantIDFromCtx(r.Context()) + db
			w.WriteHeader(201)
		}), http.NotFoundHandler(), http.NotFoundHandler())
		tok, err := v.SignToken(JWTClaims{Sub: "svc", TenantID: platform, IdentityType: "Machine", PlatformTenant: c.platform,
			Roles: []string{c.role}, Iat: time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/v1/payment-intents/x/bill-refunds", strings.NewReader("{}"))
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("X-Tenant-ID", c.tenant)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != c.want || saw != c.saw {
			t.Errorf("%s: %d, tenant %q", name, rec.Code, saw)
		}
	}
	rec := httptest.NewRecorder()
	forServices(v, http.NotFoundHandler(), http.NotFoundHandler(), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })).
		ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/payment-intents/x/refunds", nil))
	if rec.Code != 204 {
		t.Errorf("the other routes changed: %d", rec.Code)
	}
}

func TestCustomerPaymentsAreForCustomerAccountOnly(t *testing.T) {
	v := devVerifier(t)
	const asked = "10000000-0000-0000-0000-000000000001"
	for name, c := range map[string]struct {
		role, query string
		want        int
	}{
		"customer-account": {ScopeCustomerRecord, "?account_id=a", 200},
		"no account":       {ScopeCustomerRecord, "", 400},
		"another scope":    {ScopeBillRefund, "?account_id=a", 403},
		"platform admin":   {"role_platform_admin", "?account_id=a", 403},
	} {
		h := forServices(v, http.NotFoundHandler(), http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			if getTenantIDFromCtx(r.Context()) != asked {
				t.Errorf("%s: wrong tenant", name)
			}
		}), http.NotFoundHandler())
		tok, err := v.SignToken(JWTClaims{Sub: "svc", TenantID: "p", IdentityType: "Machine", PlatformTenant: true,
			Roles: []string{c.role}, Iat: time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "/v1/customer-records/payments"+c.query, nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("X-Tenant-ID", asked)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != c.want {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
}
