package catalogueclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	domain "zoikonex/order-management-provisioning/internal/domain/activation"
)

// Synthetic dev-seed ids; secrets and codes are synthetic.
const (
	zmTenant  = "a1000000-0000-4000-8000-000000000001"
	zmBrand   = "b2000000-0000-4000-8000-000000000001"
	dxTenant  = "a1000000-0000-4000-8000-000000000002"
	dxBrand   = "b2000000-0000-4000-8000-000000000002"
	zmProduct = "d1000000-0000-4000-8000-000000000001"
	fp        = "sha256:21ee87596b8b901215b41cfdd498711b396c2195e2ad58e4acb8df6dd41472ed"
)

func token(claims map[string]any) string {
	enc := base64.RawURLEncoding
	b, _ := json.Marshal(claims)
	return enc.EncodeToString([]byte(`{"alg":"RS256"}`)) + "." + enc.EncodeToString(b) + ".sig"
}

func machine(tenant, brand string, roles ...string) string {
	return token(map[string]any{"tenant_id": tenant, "brand_id": brand, "identity_type": "Machine", "roles": roles})
}

type fakeCatalogue struct {
	mu         sync.Mutex
	issue      string
	tokenCalls int
	reads      []string // Authorization of every product read
	status     int
	body       string
}

func newFakeCatalogue(t *testing.T) (*fakeCatalogue, *httptest.Server) {
	f := &fakeCatalogue{issue: machine("ten_"+zmTenant, zmBrand, Scope), status: http.StatusOK, body: okBody(1)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.URL.Path == "/oauth/v1/token":
			_ = r.ParseForm()
			if r.PostForm.Get("grant_type") != "client_credentials" || r.PostForm.Get("client_id") != "zm-catalogue" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.tokenCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": f.issue, "expires_in": 900})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/products/"+zmProduct+"/verified-carrier-codes":
			f.reads = append(f.reads, r.Header.Get("Authorization"))
			w.WriteHeader(f.status)
			_, _ = w.Write([]byte(f.body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func okBody(version int) string {
	b, _ := json.Marshal(map[string]any{
		"product_id": zmProduct, "brand_id": zmBrand, "status": "ACTIVE", "carrier_mapping_state": "VERIFIED",
		"carrier_code": "SYN-PLAN-1", "billing_code": "SYN-BILL-1", "mapping_verified_at": "2026-12-01T09:00:00.123456Z",
		"mapping_fingerprint": fp, "fingerprint_version": version,
	})
	return string(b)
}

func creds() []Credential {
	return []Credential{{TenantID: zmTenant, BrandID: zmBrand, ClientID: "zm-catalogue", ClientSecret: "synthetic-secret"}}
}

func TestReadsVerifiedCodesWithItsOwnToken(t *testing.T) {
	f, srv := newFakeCatalogue(t)
	c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())
	// A caller's token in the context is irrelevant: the client never reads it.
	got, err := c.VerifiedCarrierCodes(context.Background(), zmTenant, zmBrand, zmProduct)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 1, 9, 0, 0, 123456000, time.UTC)
	if got.CarrierCode != "SYN-PLAN-1" || got.BillingCode != "SYN-BILL-1" || got.MappingFingerprint != fp ||
		got.CarrierMappingState != "VERIFIED" || got.ProductID != zmProduct || got.BrandID != zmBrand || !got.MappingVerifiedAt.Equal(want) {
		t.Fatalf("codes = %+v", got)
	}
	if _, err := c.VerifiedCarrierCodes(context.Background(), zmTenant, zmBrand, zmProduct); err != nil {
		t.Fatal(err)
	}
	if f.tokenCalls != 1 || len(f.reads) != 2 || f.reads[0] != "Bearer "+f.issue {
		t.Fatalf("token calls %d, reads %v", f.tokenCalls, f.reads)
	}
}

func TestOnlyALeastPrivilegeMachineTokenOfTheBrandIsUsed(t *testing.T) {
	cases := map[string]string{
		"the provider-gateway scope":    machine(zmTenant, zmBrand, "integration:provider:invoke"),
		"an extra role":                 machine(zmTenant, zmBrand, Scope, "catalogue:read"),
		"a wildcard":                    machine(zmTenant, zmBrand, "*"),
		"no roles":                      machine(zmTenant, zmBrand),
		"another brand":                 machine(dxTenant, dxBrand, Scope),
		"another brand of the tenant":   machine(zmTenant, dxBrand, Scope),
		"a human":                       token(map[string]any{"tenant_id": zmTenant, "brand_id": zmBrand, "identity_type": "Human", "roles": []string{Scope}}),
		"no identity type":              token(map[string]any{"tenant_id": zmTenant, "brand_id": zmBrand, "roles": []string{Scope}}),
		"not a JWT":                     "opaque-token",
		"undecodable claims":            "a.%%%.c",
		"a role differing only in case": machine(zmTenant, zmBrand, "Catalogue:Carrier_Codes:Read"),
	}
	for name, tok := range cases {
		t.Run(name, func(t *testing.T) {
			f, srv := newFakeCatalogue(t)
			f.issue = tok
			c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())
			_, err := c.VerifiedCarrierCodes(context.Background(), zmTenant, zmBrand, zmProduct)
			if !errors.Is(err, ErrCredentialNotLeastPrivilege) || !errors.Is(err, domain.ErrCarrierVerificationUnavailable) {
				t.Fatalf("err = %v", err)
			}
			if len(f.reads) != 0 {
				t.Fatal("an unsuitable token was used to read codes")
			}
		})
	}
}

func TestAnswersMapToRefusals(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"not found", http.StatusNotFound, `{"code":"NOT_FOUND"}`, domain.ErrCarrierCodesNotVerified},
		{"not verified", http.StatusUnprocessableEntity, `{"code":"CARRIER_CODES_NOT_VERIFIED"}`, domain.ErrCarrierCodesNotVerified},
		{"forbidden", http.StatusForbidden, `{"code":"UNAUTHORIZED"}`, domain.ErrCarrierVerificationUnavailable},
		{"server error", http.StatusInternalServerError, `{}`, domain.ErrCarrierVerificationUnavailable},
		{"unknown fingerprint version", http.StatusOK, okBody(2), domain.ErrCarrierVerificationUnavailable},
		{"no fingerprint version", http.StatusOK, okBody(0), domain.ErrCarrierVerificationUnavailable},
		{"unreadable body", http.StatusOK, `not json`, domain.ErrCarrierVerificationUnavailable},
		{"unreadable verification time", http.StatusOK, `{"fingerprint_version":1,"mapping_verified_at":"yesterday"}`, domain.ErrCarrierVerificationUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeCatalogue(t)
			f.status, f.body = tc.status, tc.body
			c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())
			if _, err := c.VerifiedCarrierCodes(context.Background(), zmTenant, zmBrand, zmProduct); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestA401ForgetsTheToken(t *testing.T) {
	f, srv := newFakeCatalogue(t)
	c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())
	f.status = http.StatusUnauthorized
	if _, err := c.VerifiedCarrierCodes(context.Background(), zmTenant, zmBrand, zmProduct); !errors.Is(err, domain.ErrCarrierVerificationUnavailable) {
		t.Fatalf("err = %v", err)
	}
	f.status = http.StatusOK
	if _, err := c.VerifiedCarrierCodes(context.Background(), zmTenant, zmBrand, zmProduct); err != nil {
		t.Fatal(err)
	}
	if f.tokenCalls != 2 {
		t.Fatalf("token not renewed after 401: %d requests", f.tokenCalls)
	}
}

func TestUnconfiguredBrandIsUnavailableWithoutACall(t *testing.T) {
	f, srv := newFakeCatalogue(t)
	c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())
	if c.Configured(dxTenant, dxBrand) {
		t.Fatal("DriverX configured without a credential")
	}
	if _, err := c.VerifiedCarrierCodes(context.Background(), dxTenant, dxBrand, zmProduct); !errors.Is(err, domain.ErrCarrierVerificationUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if f.tokenCalls != 0 || len(f.reads) != 0 {
		t.Fatal("an unconfigured brand called out")
	}
	if New("", srv.URL, creds(), nil).Configured(zmTenant, zmBrand) || New(srv.URL, "", creds(), nil).Configured(zmTenant, zmBrand) {
		t.Fatal("configured without a URL")
	}
	var nilClient *Client
	if nilClient.Configured(zmTenant, zmBrand) {
		t.Fatal("a nil client is configured")
	}
}

func TestLoadCredentials(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ok := write("ok.json", `[{"tenant_id":"`+zmTenant+`","brand_id":"`+zmBrand+`","client_id":"zm-catalogue","client_secret":"synthetic"}]`)
	if got, err := LoadCredentials(ok); err != nil || len(got) != 1 {
		t.Fatalf("load = %v, %v", got, err)
	}
	for name, body := range map[string]string{
		"incomplete": `[{"tenant_id":"` + zmTenant + `","brand_id":"` + zmBrand + `","client_id":"zm-catalogue"}]`,
		"duplicate": `[{"tenant_id":"` + zmTenant + `","brand_id":"` + zmBrand + `","client_id":"a","client_secret":"s"},` +
			`{"tenant_id":"` + zmTenant + `","brand_id":"` + zmBrand + `","client_id":"b","client_secret":"s"}]`,
		"not json": `{`,
	} {
		if _, err := LoadCredentials(write(name+".json", body)); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	if _, err := LoadCredentials(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("a missing file was accepted")
	}
}
