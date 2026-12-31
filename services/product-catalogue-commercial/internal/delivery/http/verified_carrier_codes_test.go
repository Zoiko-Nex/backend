package http

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/product-catalogue-commercial/internal/config"
	"zoikonex/product-catalogue-commercial/internal/domain/product"
)

// Issue #230: GET /v1/products/{id}/verified-carrier-codes. Synthetic
// identifiers and codes only.

const (
	vccTenant  = "a1000000-0000-4000-8000-000000000001"
	vccBrand   = "b1000000-0000-4000-8000-000000000001"
	vccOther   = "b1000000-0000-4000-8000-000000000009"
	vccProduct = "c1000000-0000-4000-8000-000000000001"
)

func verifiedProduct() *product.Product {
	at := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	sellable := true
	return &product.Product{
		ProductID: vccProduct, TenantID: vccTenant, BrandID: vccBrand, Status: "ACTIVE", ProductType: "ADDON",
		Mapping: product.CarrierMapping{
			InternalSKU: "SYN-SKU-1", CarrierCode: "SYN-CARRIER-1", BillingCode: "SYN-BILL-1",
			State:           product.MappingVerified,
			CarrierProofRef: "proof-1", CarrierProofRecordedAt: &at, CarrierProofRecordedBy: "user-a",
			VerifiedAt: &at, VerifiedBy: "user-b",
			EndToEndResult: product.EndToEndPassed, EndToEndRef: "e2e-1", EndToEndRecordedAt: &at, EndToEndRecordedBy: "user-c",
			CommercialApprovalRef: "approval-1", CommercialApprovedAt: &at, CommercialApprovedBy: "user-d",
			StoredSellable: &sellable,
		},
	}
}

// vccServer wires the real routes with a dev-mode verifier, so the route's
// middleware chain is what is tested.
func vccServer(t *testing.T, products map[string]*product.Product) (http.Handler, *JWTVerifier, *stubProductUC) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	v := &JWTVerifier{privateKey: key, kid: "test", cache: map[string]*rsa.PublicKey{}}
	puc := &stubProductUC{products: products}
	h := NewHTTPHandler(slog.New(slog.NewTextHandler(io.Discard, nil)), puc, nil, nil)
	srv := NewHTTPServer(config.Config{HTTPAddr: ":0"}, slog.New(slog.NewTextHandler(io.Discard, nil)), h, v, http.NotFoundHandler())
	return srv.server.Handler, v, puc
}

func vccToken(t *testing.T, v *JWTVerifier, identityType, brand string, roles ...string) string {
	t.Helper()
	tok, err := v.SignToken(JWTClaims{
		Sub: "svc-synthetic", Exp: time.Now().Add(5 * time.Minute).Unix(),
		TenantID: vccTenant, BrandID: brand, IdentityType: identityType, Roles: roles,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func vccGet(h http.Handler, token, productID string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/v1/products/"+productID+"/verified-carrier-codes", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestVerifiedCarrierCodesReturnsVerifiedMapping(t *testing.T) {
	p := verifiedProduct()
	h, v, puc := vccServer(t, map[string]*product.Product{vccTenant + "|" + vccProduct: p})
	rec := vccGet(h, vccToken(t, v, "Machine", vccBrand, CarrierCodesReadScope), vccProduct)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if puc.gotTenant != vccTenant {
		t.Fatalf("looked up tenant %q, want the token's", puc.gotTenant)
	}
	var got struct {
		ProductID, BrandID, Status, CarrierMappingState string
		CarrierCode                                     string `json:"carrier_code"`
		BillingCode                                     string `json:"billing_code"`
		MappingVerifiedAt                               string `json:"mapping_verified_at"`
		MappingFingerprint                              string `json:"mapping_fingerprint"`
		FingerprintVersion                              int    `json:"fingerprint_version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want, _ := p.MappingFingerprint()
	if got.CarrierCode != "SYN-CARRIER-1" || got.BillingCode != "SYN-BILL-1" || got.MappingFingerprint != want ||
		got.FingerprintVersion != 1 || got.MappingVerifiedAt != "2026-03-01T10:00:00Z" {
		t.Fatalf("got %s", rec.Body.String())
	}
}

func TestVerifiedCarrierCodesAuthorization(t *testing.T) {
	h, v, _ := vccServer(t, map[string]*product.Product{vccTenant + "|" + vccProduct: verifiedProduct()})
	cases := []struct {
		name, identity string
		roles          []string
		want           int
	}{
		{"human with exact scope", "Human", []string{CarrierCodesReadScope}, http.StatusForbidden},
		{"no identity type", "", []string{CarrierCodesReadScope}, http.StatusForbidden},
		{"machine with catalogue:read", "Machine", []string{"catalogue:read"}, http.StatusForbidden},
		{"machine with catalogue:*", "Machine", []string{"catalogue:*"}, http.StatusForbidden},
		{"machine with *", "Machine", []string{"*"}, http.StatusForbidden},
		{"machine with order:write", "Machine", []string{"order:write"}, http.StatusForbidden},
		{"machine tenant admin", "Machine", []string{"role_tenant_admin"}, http.StatusForbidden},
		{"machine platform admin", "Machine", []string{"role_platform_admin"}, http.StatusForbidden},
		{"machine with exact scope", "Machine", []string{CarrierCodesReadScope}, http.StatusOK},
		{"machine, identity type in other case", "machine", []string{CarrierCodesReadScope}, http.StatusOK},
	}
	for _, c := range cases {
		rec := vccGet(h, vccToken(t, v, c.identity, vccBrand, c.roles...), vccProduct)
		if rec.Code != c.want {
			t.Errorf("%s: status=%d, want %d (%s)", c.name, rec.Code, c.want, rec.Body.String())
		}
		if c.want != http.StatusOK && strings.Contains(rec.Body.String(), "SYN-CARRIER-1") {
			t.Errorf("%s: refused response disclosed a code", c.name)
		}
	}
	// No token at all.
	req := httptest.NewRequest(http.MethodGet, "/v1/products/"+vccProduct+"/verified-carrier-codes", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status=%d", rec.Code)
	}
}

func TestVerifiedCarrierCodesTenantAndBrandIsolation(t *testing.T) {
	h, v, _ := vccServer(t, map[string]*product.Product{vccTenant + "|" + vccProduct: verifiedProduct()})
	// A sibling brand of the same tenant.
	if rec := vccGet(h, vccToken(t, v, "Machine", vccOther, CarrierCodesReadScope), vccProduct); rec.Code != http.StatusNotFound {
		t.Fatalf("other brand: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// A token without a brand.
	if rec := vccGet(h, vccToken(t, v, "Machine", "", CarrierCodesReadScope), vccProduct); rec.Code != http.StatusForbidden {
		t.Fatalf("no brand: status=%d", rec.Code)
	}
	// Another tenant's product is not found: the stub only holds vccTenant's,
	// keyed by the tenant the handler asked for.
	h2, v2, _ := vccServer(t, map[string]*product.Product{"a1000000-0000-4000-8000-000000000099|" + vccProduct: verifiedProduct()})
	if rec := vccGet(h2, vccToken(t, v2, "Machine", vccBrand, CarrierCodesReadScope), vccProduct); rec.Code != http.StatusNotFound {
		t.Fatalf("other tenant: status=%d", rec.Code)
	}
}

func TestVerifiedCarrierCodesRefusesUnverifiedMappings(t *testing.T) {
	notSellable := false
	cases := map[string]func(p *product.Product){
		"UNMAPPED":      func(p *product.Product) { p.Mapping.State = product.MappingUnmapped },
		"EXEMPT_LEGACY": func(p *product.Product) { p.Mapping = product.CarrierMapping{State: product.MappingExemptLegacy} },
		// Not reachable through the database (recording codes ends an
		// exemption), but the state alone must refuse it: an exempt product is
		// sellable without verification.
		"EXEMPT_LEGACY with codes": func(p *product.Product) { p.Mapping.State = product.MappingExemptLegacy },
		"database says unsellable": func(p *product.Product) { p.Mapping.StoredSellable = &notSellable },
		"not read from database":   func(p *product.Product) { p.Mapping.StoredSellable = nil },
		"end-to-end test failed":   func(p *product.Product) { p.Mapping.EndToEndResult = product.EndToEndFailed },
		"no commercial approval":   func(p *product.Product) { p.Mapping.CommercialApprovalRef = "" },
	}
	for name, mutate := range cases {
		p := verifiedProduct()
		mutate(p)
		h, v, _ := vccServer(t, map[string]*product.Product{vccTenant + "|" + vccProduct: p})
		rec := vccGet(h, vccToken(t, v, "Machine", vccBrand, CarrierCodesReadScope), vccProduct)
		if rec.Code != http.StatusUnprocessableEntity || errCode(t, rec) != "CARRIER_CODES_NOT_VERIFIED" {
			t.Errorf("%s: status=%d body=%s", name, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "SYN-CARRIER-1") {
			t.Errorf("%s: refusal disclosed a code", name)
		}
	}
}

// The order:write grant that reads sellability does not read codes.
func TestSellabilityRouteDoesNotDiscloseCodes(t *testing.T) {
	h, v, _ := vccServer(t, map[string]*product.Product{vccTenant + "|" + vccProduct: verifiedProduct()})
	req := httptest.NewRequest(http.MethodGet, "/v1/products/"+vccProduct+"/sellability", nil)
	req.Header.Set("Authorization", "Bearer "+vccToken(t, v, "Human", vccBrand, "order:write"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "SYN-CARRIER-1") || strings.Contains(rec.Body.String(), "SYN-BILL-1") {
		t.Fatalf("sellability disclosed codes: %s", rec.Body.String())
	}
}
