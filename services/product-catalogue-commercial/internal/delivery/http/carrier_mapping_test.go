package http

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zoikonex/product-catalogue-commercial/internal/domain/product"
	pgstore "zoikonex/product-catalogue-commercial/internal/repository/postgres"
	productUC "zoikonex/product-catalogue-commercial/internal/usecase/product"
)

// Issue #226 HTTP tests. Synthetic identifiers and codes only.

type stubMappingUC struct {
	calls int
	err   error
	p     *product.Product
}

func (s *stubMappingUC) ret() (*product.Product, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.p, nil
}
func (s *stubMappingUC) RecordCarrierMapping(context.Context, string, string, string, string, string) (*product.Product, error) {
	return s.ret()
}
func (s *stubMappingUC) RecordCarrierProof(context.Context, string, string, string, string) (*product.Product, error) {
	return s.ret()
}
func (s *stubMappingUC) VerifyCarrierMapping(context.Context, string, string, string) (*product.Product, error) {
	return s.ret()
}
func (s *stubMappingUC) RecordEndToEndTest(context.Context, string, string, string, string, string) (*product.Product, error) {
	return s.ret()
}
func (s *stubMappingUC) RecordCommercialApproval(context.Context, string, string, string, string) (*product.Product, error) {
	return s.ret()
}

func unmappedProduct() *product.Product {
	return &product.Product{ProductID: "prod_1", TenantID: "tn_1", Status: "ACTIVE", ProductType: "ADDON", Mapping: product.NewCarrierMapping()}
}

func newMappingHandler(puc *stubProductUC, muc productUC.CarrierMappingUsecase) *HTTPHandler {
	h := NewHTTPHandler(slog.New(slog.NewTextHandler(io.Discard, nil)), puc, nil, nil)
	if muc != nil {
		h.WithCarrierMapping(muc)
	}
	return h
}

func mappingReq(method, path, tenant, body string) *http.Request {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	req.SetPathValue("id", "prod_1")
	ctx := context.WithValue(req.Context(), pgstore.TenantIDKey, tenant)
	ctx = context.WithValue(ctx, claimsContextKey, &JWTClaims{Sub: "user_synthetic", Roles: []string{"catalogue:write"}})
	return req.WithContext(ctx)
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return body.Code
}

func TestSellableTrueIsRefusedOnEveryMappingRoute(t *testing.T) {
	routes := []struct {
		path string
		call func(h *HTTPHandler) http.HandlerFunc
		body string
	}{
		{"/v1/products/prod_1/carrier-mapping", func(h *HTTPHandler) http.HandlerFunc { return h.PutCarrierMapping },
			`{"carrier_code":"SYN-C","billing_code":"SYN-B","sellable":true}`},
		{"/carrier-proof", func(h *HTTPHandler) http.HandlerFunc { return h.RecordCarrierProof }, `{"reference":"p","sellable":true}`},
		{"/verification", func(h *HTTPHandler) http.HandlerFunc { return h.VerifyCarrierMapping }, `{"sellable":true}`},
		{"/end-to-end-test", func(h *HTTPHandler) http.HandlerFunc { return h.RecordEndToEndTest }, `{"result":"PASSED","reference":"e","sellable":true}`},
		{"/commercial-approval", func(h *HTTPHandler) http.HandlerFunc { return h.RecordCommercialApproval }, `{"reference":"a","sellable":true}`},
		{"/commercial-approval", func(h *HTTPHandler) http.HandlerFunc { return h.RecordCommercialApproval }, `{"reference":"a","carrier_mapping_state":"VERIFIED"}`},
	}
	for _, rt := range routes {
		muc := &stubMappingUC{p: unmappedProduct()}
		h := newMappingHandler(&stubProductUC{}, muc)
		rec := httptest.NewRecorder()
		rt.call(h)(rec, mappingReq(http.MethodPost, rt.path, "tn_1", rt.body))
		if rec.Code != http.StatusBadRequest || errCode(t, rec) != "SELLABILITY_NOT_SETTABLE" {
			t.Errorf("%s: status=%d code=%s, want 400 SELLABILITY_NOT_SETTABLE", rt.path, rec.Code, errCode(t, rec))
		}
		if muc.calls != 0 {
			t.Errorf("%s: usecase called despite sellable in body", rt.path)
		}
	}
}

func TestMappingRoutesRefuseUnknownFields(t *testing.T) {
	muc := &stubMappingUC{p: unmappedProduct()}
	h := newMappingHandler(&stubProductUC{}, muc)
	rec := httptest.NewRecorder()
	h.VerifyCarrierMapping(rec, mappingReq(http.MethodPost, "/verification", "tn_1", `{"approved":true}`))
	if rec.Code != http.StatusBadRequest || muc.calls != 0 {
		t.Fatalf("status=%d calls=%d", rec.Code, muc.calls)
	}
}

func TestProductCreateAndUpdateRefuseSellabilityFields(t *testing.T) {
	for _, body := range []string{
		`{"product_name":"X","product_type":"ADDON","currency_code":"GBP","sellable":true}`,
		`{"product_name":"X","product_type":"ADDON","currency_code":"GBP","carrier_code":"SYN-C"}`,
		`{"product_name":"X","product_type":"ADDON","currency_code":"GBP","internal_sku":"DXT0001"}`,
		`{"product_name":"X","product_type":"ADDON","currency_code":"GBP","carrier_mapping_state":"VERIFIED"}`,
	} {
		h := newMappingHandler(&stubProductUC{}, nil)
		rec := httptest.NewRecorder()
		h.CreateProduct(rec, mappingReq(http.MethodPost, "/v1/products", "tn_1", body))
		if rec.Code != http.StatusBadRequest || errCode(t, rec) != "SELLABILITY_NOT_SETTABLE" {
			t.Errorf("create %s: status=%d code=%s", body, rec.Code, errCode(t, rec))
		}
	}
	h := newMappingHandler(&stubProductUC{}, nil)
	rec := httptest.NewRecorder()
	h.UpdateProduct(rec, mappingReq(http.MethodPatch, "/v1/products/prod_1", "tn_1", `{"action":"ACTIVATE","sellable":true}`))
	if rec.Code != http.StatusBadRequest || errCode(t, rec) != "SELLABILITY_NOT_SETTABLE" {
		t.Fatalf("update: status=%d code=%s", rec.Code, errCode(t, rec))
	}
}

// Backward compatibility: existing create/update bodies are accepted unchanged.
func TestExistingProductBodiesStillAccepted(t *testing.T) {
	h := newMappingHandler(&stubProductUC{}, nil)
	rec := httptest.NewRecorder()
	h.CreateProduct(rec, mappingReq(http.MethodPost, "/v1/products", "tn_1",
		`{"product_name":"Synthetic","product_type":"PLAN","currency_code":"GBP","charging_model":"PREPAID","unknown_legacy_field":1}`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.UpdateProduct(rec, mappingReq(http.MethodPatch, "/v1/products/prod_1", "tn_1", `{"action":"ACTIVATE"}`))
	if rec.Code >= 400 {
		t.Fatalf("update: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSellabilityOfUnmappedProductIsFalse(t *testing.T) {
	puc := &stubProductUC{products: map[string]*product.Product{"tn_1|prod_1": unmappedProduct()}}
	h := newMappingHandler(puc, nil)
	rec := httptest.NewRecorder()
	h.GetSellability(rec, mappingReq(http.MethodGet, "/v1/products/prod_1/sellability", "tn_1", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var got struct {
		Sellable          *bool    `json:"sellable"`
		State             string   `json:"carrier_mapping_state"`
		MissingConditions []string `json:"missing_conditions"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Sellable == nil || *got.Sellable || got.State != "UNMAPPED" || len(got.MissingConditions) != 5 {
		t.Fatalf("got %s", rec.Body.String())
	}
}

func TestSellabilityOfLegacyProductIsTrue(t *testing.T) {
	p := unmappedProduct()
	p.ProductType, p.Mapping.State = "PLAN", product.MappingExemptLegacy
	puc := &stubProductUC{products: map[string]*product.Product{"tn_1|prod_1": p}}
	rec := httptest.NewRecorder()
	newMappingHandler(puc, nil).GetSellability(rec, mappingReq(http.MethodGet, "/x", "tn_1", ""))
	if !strings.Contains(rec.Body.String(), `"sellable":true`) || !strings.Contains(rec.Body.String(), `"missing_conditions":[]`) {
		t.Fatalf("got %s", rec.Body.String())
	}
}

func TestSellabilityAndMappingAreTenantScoped(t *testing.T) {
	puc := &stubProductUC{products: map[string]*product.Product{"tn_1|prod_1": unmappedProduct()}}
	h := newMappingHandler(puc, nil)
	for name, fn := range map[string]http.HandlerFunc{"sellability": h.GetSellability, "mapping": h.GetCarrierMapping} {
		rec := httptest.NewRecorder()
		fn(rec, mappingReq(http.MethodGet, "/x", "tn_OTHER", ""))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: cross-tenant status=%d, want 404", name, rec.Code)
		}
		if puc.gotTenant != "tn_OTHER" {
			t.Errorf("%s: looked up tenant %q, want the caller's", name, puc.gotTenant)
		}
	}
	muc := &stubMappingUC{err: productUC.ErrProductNotFound}
	rec := httptest.NewRecorder()
	newMappingHandler(puc, muc).PutCarrierMapping(rec, mappingReq(http.MethodPut, "/x", "tn_OTHER", `{"carrier_code":"SYN-C","billing_code":"SYN-B"}`))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant mapping write status=%d, want 404", rec.Code)
	}
}

func TestMappingErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{product.ErrBlockedManualReference, 422, "BLOCKED_INTERNAL_SKU"},
		{product.ErrCodeIsInternalSKU, 422, "CODE_IS_INTERNAL_SKU"},
		{product.ErrMappingCodesRequired, 400, "INVALID_INPUT"},
		{product.ErrCarrierProofRequired, 409, "MAPPING_PREREQUISITE_MISSING"},
		{product.ErrNoMappingRecorded, 409, "MAPPING_PREREQUISITE_MISSING"},
		{product.ErrDuplicateInternalSKU, 409, "DUPLICATE_INTERNAL_SKU"},
		{product.ErrMappingRejected, 422, "MAPPING_REJECTED"},
		{product.ErrMissingActor, 403, "UNAUTHORIZED"},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		newMappingHandler(&stubProductUC{}, &stubMappingUC{err: c.err}).PutCarrierMapping(rec,
			mappingReq(http.MethodPut, "/x", "tn_1", `{"carrier_code":"DXT0001","billing_code":"SYN-B"}`))
		if rec.Code != c.status || errCode(t, rec) != c.code {
			t.Errorf("%v: status=%d code=%s, want %d %s", c.err, rec.Code, errCode(t, rec), c.status, c.code)
		}
	}
}

func TestMappingRoutesWithoutUsecaseAre503(t *testing.T) {
	rec := httptest.NewRecorder()
	newMappingHandler(&stubProductUC{}, nil).PutCarrierMapping(rec, mappingReq(http.MethodPut, "/x", "tn_1", `{}`))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d", rec.Code)
	}
}

func TestProductResponseCarriesSellability(t *testing.T) {
	puc := &stubProductUC{products: map[string]*product.Product{"tn_1|prod_1": unmappedProduct()}}
	rec := httptest.NewRecorder()
	newMappingHandler(puc, nil).GetProduct(rec, mappingReq(http.MethodGet, "/v1/products/prod_1", "tn_1", ""))
	if !strings.Contains(rec.Body.String(), `"sellable":false`) || !strings.Contains(rec.Body.String(), `"carrier_mapping_state":"UNMAPPED"`) {
		t.Fatalf("got %s", rec.Body.String())
	}
}

func TestCarrierMappingResponseDenylist(t *testing.T) {
	p := unmappedProduct()
	p.TenantID, p.BrandID, p.EvidenceID, p.TraceID = "forbidden_t", "forbidden_b", "forbidden_e", "forbidden_tr"
	puc := &stubProductUC{products: map[string]*product.Product{"tn_1|prod_1": p}}
	h := newMappingHandler(puc, nil)
	for _, fn := range []http.HandlerFunc{h.GetCarrierMapping, h.GetSellability} {
		rec := httptest.NewRecorder()
		fn(rec, mappingReq(http.MethodGet, "/x", "tn_1", ""))
		body := rec.Body.String()
		for _, bad := range []string{"tenant_id", "brand_id", "trace_id", "evidence_id", "forbidden"} {
			if strings.Contains(body, bad) {
				t.Errorf("response leaks %q: %s", bad, body)
			}
		}
	}
}

func TestRequireAnyScope(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mw := RequireAnyScope("catalogue:read", "order:write")
	for _, tc := range []struct {
		roles []string
		want  int
	}{
		{[]string{"catalogue:read"}, 204},
		{[]string{"order:write"}, 204},
		{[]string{"catalogue:*"}, 204},
		{[]string{"order:read"}, 403},
		{[]string{"billing:write"}, 403},
		{nil, 403},
	} {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req = req.WithContext(context.WithValue(req.Context(), claimsContextKey, &JWTClaims{Roles: tc.roles}))
		rec := httptest.NewRecorder()
		mw(ok).ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("roles %v: status=%d, want %d", tc.roles, rec.Code, tc.want)
		}
	}
	rec := httptest.NewRecorder()
	mw(ok).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("no claims: status=%d", rec.Code)
	}
}
