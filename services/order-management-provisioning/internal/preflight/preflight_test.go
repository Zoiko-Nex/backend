package preflight

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// Issue #230 deployment gate: OMP preflight against fake identity, Product
// Catalogue and Integration Ecosystem services. Synthetic values only; every
// secret, client ID and token is a canary that must never be printed.

const (
	tenantA = "a1000000-0000-4000-8000-00000000000a"
	brandA  = "b1000000-0000-4000-8000-00000000000a"
	brandB  = "b1000000-0000-4000-8000-00000000000b"
	brandT  = "b1000000-0000-4000-8000-00000000000c" // a Transatel-served brand
	issuer  = "https://identity.example.test"
	aud     = "https://api.example.test"
)

func canary(kind, brand string) string { return "CANARY-" + kind + "-" + brand[len(brand)-2:] }

type brandSetup struct {
	brand string
	// readiness answer IE gives for this brand's provider token.
	activation string
	connector  string
	adapter    string
	store      string // backend; "vault" unless set
	secret     string // secret check status; "OK" unless set
	ready      *bool
}

// world is the set of fake services and their behaviour knobs.
type world struct {
	t  *testing.T
	mu sync.Mutex

	brands map[string]*brandSetup // by brand
	// tokens: client_id -> token; claims: token -> claims
	tokens map[string]string
	claims map[string]*Claims

	ieHealth                 string // credential_store status; "" = absent
	catalogueRouteGone       bool
	catalogueControlJSON     bool
	catalogueAcceptsProvider bool
	ieValidateGone           bool
	ieValidateResult         string
	ieControlStatus          int
	ieAcceptsCatalogue       bool

	requests []string
	idemKeys int
}

func newWorld(t *testing.T) *world {
	return &world{t: t, brands: map[string]*brandSetup{}, tokens: map[string]string{}, claims: map[string]*Claims{},
		ieHealth: "up", ieValidateResult: "UNMAPPED", ieControlStatus: 404}
}

func (w *world) record(r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.requests = append(w.requests, r.Method+" "+r.URL.Path)
	if r.Header.Get("Idempotency-Key") != "" {
		w.idemKeys++
	}
}

// addBrand registers a brand with a provider credential and, when catalogue
// is true, a catalogue credential.
func (w *world) addBrand(b *brandSetup, catalogue bool) {
	w.brands[b.brand] = b
	pt := canary("PTOKEN", b.brand)
	w.tokens[canary("PCLIENT", b.brand)] = pt
	w.claims[pt] = &Claims{Iss: issuer, Aud: aud, TenantID: tenantA, BrandID: b.brand, IdentityType: "Machine",
		Roles: []string{ProviderScope}}
	if catalogue {
		ct := canary("CTOKEN", b.brand)
		w.tokens[canary("CCLIENT", b.brand)] = ct
		w.claims[ct] = &Claims{Iss: issuer, Aud: aud, TenantID: tenantA, BrandID: b.brand, IdentityType: "Machine",
			Roles: []string{CatalogueScope}}
	}
}

func (w *world) isProvider(token string) (*brandSetup, bool) {
	c, ok := w.claims[token]
	if !ok || !strings.HasPrefix(token, "CANARY-PTOKEN") {
		return nil, false
	}
	return w.brands[c.BrandID], true
}

func (w *world) isCatalogue(token string) bool {
	_, ok := w.claims[token]
	return ok && strings.HasPrefix(token, "CANARY-CTOKEN")
}

func bearer(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

func jsonErr(rw http.ResponseWriter, status int, code string) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_, _ = fmt.Fprintf(rw, `{"code":%q,"message":"m","details":{},"correlation_id":"c","retryable":false}`, code)
}

func (w *world) identity() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.record(r)
		_ = r.ParseForm()
		if r.URL.Path != "/oauth/v1/token" || r.Form.Get("grant_type") != "client_credentials" {
			jsonErr(rw, 400, "INVALID_REQUEST")
			return
		}
		tok, ok := w.tokens[r.Form.Get("client_id")]
		if !ok || !strings.HasPrefix(r.Form.Get("client_secret"), "CANARY-SECRET") {
			jsonErr(rw, 401, "UNAUTHORIZED")
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(rw, `{"access_token":%q,"token_type":"Bearer","expires_in":900}`, tok)
	})
}

func (w *world) catalogue() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.record(r)
		if strings.HasSuffix(r.URL.Path, "/verified-carrier-codes") && r.Method == http.MethodGet && !w.catalogueRouteGone {
			tok := bearer(r)
			switch {
			case w.isCatalogue(tok):
				jsonErr(rw, 404, "NOT_FOUND")
			case w.catalogueAcceptsProvider:
				jsonErr(rw, 404, "NOT_FOUND")
			case w.claims[tok] != nil:
				jsonErr(rw, 403, "FORBIDDEN")
			default:
				jsonErr(rw, 401, "UNAUTHORIZED")
			}
			return
		}
		if w.catalogueControlJSON {
			jsonErr(rw, 401, "UNAUTHORIZED")
			return
		}
		http.NotFound(rw, r)
	})
}

func (w *world) integration() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.record(r)
		if r.URL.Path == "/health" {
			checks := map[string]any{"postgres": map[string]string{"status": "up"}}
			if w.ieHealth != "" {
				checks["credential_store"] = map[string]string{"status": w.ieHealth}
			}
			rw.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(rw).Encode(map[string]any{"status": "healthy", "checks": checks})
			return
		}
		tok := bearer(r)
		if w.claims[tok] == nil {
			jsonErr(rw, 401, "UNAUTHORIZED")
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == ieReadinessPath:
			b, ok := w.isProvider(tok)
			if !ok {
				jsonErr(rw, 403, "FORBIDDEN")
				return
			}
			rw.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(rw).Encode(readinessFor(b))
		case r.Method == http.MethodPost && r.URL.Path == ieValidatePath && !w.ieValidateGone:
			if _, ok := w.isProvider(tok); !ok && !w.ieAcceptsCatalogue {
				jsonErr(rw, 403, "FORBIDDEN")
				return
			}
			rw.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(rw, `{"result":%q,"mismatched_fields":[],"provider":"nexus","contract_version":"1"}`, w.ieValidateResult)
		case r.URL.Path == ieControlPath:
			rw.WriteHeader(w.ieControlStatus)
		default:
			http.NotFound(rw, r)
		}
	})
}

func readinessFor(b *brandSetup) map[string]any {
	def := func(v, d string) string {
		if v == "" {
			return d
		}
		return v
	}
	activation := def(b.activation, "SUPPORTED")
	connector, adapter := def(b.connector, "OK"), def(b.adapter, "OK")
	secret := def(b.secret, "OK")
	ready := activation == "SUPPORTED" && connector == "OK" && adapter == "OK" && secret == "OK" && def(b.store, "vault") == "vault"
	if b.ready != nil {
		ready = *b.ready
	}
	ok := map[string]string{"status": "OK"}
	provider := "nexus"
	if activation == "BILLING_CODE_UNVERIFIABLE" {
		provider = "transatel"
	}
	return map[string]any{
		"ready": ready, "connector": connector, "adapter": adapter, "activation": activation, "provider": provider,
		"credential_store": map[string]any{"backend": def(b.store, "vault"), "token": ok, "permission": ok,
			"secret": map[string]string{"status": secret}},
	}
}

// fakeVerifier stands in for the JWKS verifier: a token it does not know, or
// one marked BADSIG, does not verify.
type fakeVerifier struct{ w *world }

func (v fakeVerifier) Verify(token string) (*Claims, error) {
	c, ok := v.w.claims[token]
	if !ok || strings.Contains(token, "BADSIG") {
		return nil, errors.New("signature")
	}
	cp := *c
	return &cp, nil
}

type credEntry struct {
	TenantID     string `json:"tenant_id"`
	BrandID      string `json:"brand_id"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

func writeCreds(t *testing.T, dir, name string, entries []credEntry) string {
	t.Helper()
	b, _ := json.Marshal(entries)
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o400); err != nil {
		t.Fatal(err)
	}
	return p
}

// fixture builds a world with the given brands and returns a ready Config.
type fixture struct {
	w   *world
	cfg Config
	dir string
}

func newFixture(t *testing.T, w *world, providerBrands, catalogueBrands []string) *fixture {
	t.Helper()
	id := httptest.NewServer(w.identity())
	cat := httptest.NewServer(w.catalogue())
	ie := httptest.NewServer(w.integration())
	t.Cleanup(func() { id.Close(); cat.Close(); ie.Close() })
	dir := t.TempDir()
	var prov, cata []credEntry
	for _, b := range providerBrands {
		prov = append(prov, credEntry{tenantA, b, canary("PCLIENT", b), "CANARY-SECRET-P" + b[len(b)-2:]})
	}
	for _, b := range catalogueBrands {
		cata = append(cata, credEntry{tenantA, b, canary("CCLIENT", b), "CANARY-SECRET-C" + b[len(b)-2:]})
	}
	return &fixture{w: w, dir: dir, cfg: Config{
		TokenURL:           id.URL + "/oauth/v1/token",
		IntegrationURL:     ie.URL,
		CatalogueURL:       cat.URL,
		ProviderCredsFile:  writeCreds(t, dir, "provider-credentials.json", prov),
		CatalogueCredsFile: writeCreds(t, dir, "catalogue-credentials.json", cata),
		JWKSURL:            id.URL + "/oauth/v1/jwks",
		ExpectedIssuer:     issuer,
		ExpectedAudience:   aud,
		Verifier:           fakeVerifier{w},
	}}
}

func (f *fixture) run(t *testing.T) (*Report, string) {
	t.Helper()
	r := Run(context.Background(), f.cfg)
	var buf bytes.Buffer
	r.Write(&buf)
	out := buf.String()
	assertNoSecrets(t, out)
	if f.w.idemKeys != 0 {
		t.Errorf("the preflight sent %d Idempotency-Key header(s)", f.w.idemKeys)
	}
	for _, req := range f.w.requests {
		if strings.Contains(req, "/sims/activate") && !strings.Contains(req, "activation-") {
			t.Errorf("the preflight asked for an activation: %s", req)
		}
	}
	return r, out
}

func assertNoSecrets(t *testing.T, out string) {
	t.Helper()
	for _, marker := range []string{"CANARY", "SECRET", "client_secret"} {
		if strings.Contains(out, marker) {
			t.Fatalf("preflight output carries %q:\n%s", marker, out)
		}
	}
}

func hasLine(out, status, check, entryBrand, detailFragment string) bool {
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, status+" "+check) && (entryBrand == "" || strings.Contains(l, "brand="+entryBrand)) &&
			strings.Contains(l, detailFragment) {
			return true
		}
	}
	return false
}

func expectFail(t *testing.T, r *Report, out, check, brand, fragment string) {
	t.Helper()
	if !r.Failed() {
		t.Fatalf("preflight passed; want FAIL %s:\n%s", check, out)
	}
	if !hasLine(out, Fail, check, brand, fragment) {
		t.Fatalf("no FAIL %s line for brand %q containing %q:\n%s", check, brand, fragment, out)
	}
}

func standardWorld(t *testing.T) (*world, *fixture) {
	w := newWorld(t)
	w.addBrand(&brandSetup{brand: brandA}, true)
	w.addBrand(&brandSetup{brand: brandB}, true)
	w.addBrand(&brandSetup{brand: brandT, activation: "BILLING_CODE_UNVERIFIABLE"}, false)
	f := newFixture(t, w, []string{brandA, brandB, brandT}, []string{brandA, brandB})
	f.cfg.ExcludedBrands = tenantA + ":" + brandT + ":BILLING_CODE_UNVERIFIABLE"
	return w, f
}

func TestPreflightPassesWithEnabledAndExcludedBrands(t *testing.T) {
	_, f := standardWorld(t)
	r, out := f.run(t)
	if r.Failed() {
		t.Fatalf("preflight failed:\n%s", out)
	}
	for _, want := range []struct{ status, check, brand, frag string }{
		{Pass, "ie-credential-store", "", "up"},
		{Pass, "distinct-clients", "", ""},
		{Pass, "catalogue-route", brandA, "NOT_FOUND"},
		{Pass, "catalogue-control", brandA, "plain 404"},
		{Pass, "catalogue-scope", brandA, "403"},
		{Pass, "ie-validate", brandB, "UNMAPPED"},
		{Pass, "ie-control", brandB, "404"},
		{Pass, "ie-scope", brandB, "403"},
		{Pass, "ie-credential", brandA, "OK"},
		{Excluded, "brand", brandT, "reason=BILLING_CODE_UNVERIFIABLE"},
	} {
		if !hasLine(out, want.status, want.check, want.brand, want.frag) {
			t.Errorf("missing %s %s %s %q:\n%s", want.status, want.check, want.brand, want.frag, out)
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(out), "PREFLIGHT PASSED") {
		t.Errorf("no verdict line:\n%s", out)
	}
}

func TestPreflightRequiresEverySetting(t *testing.T) {
	for _, name := range []string{"ORDERING_IDENTITY_TOKEN_URL", "ORDERING_INTEGRATION_ECOSYSTEM_URL", "CATALOGUE_URL",
		"ORDERING_PROVIDER_CREDENTIALS_FILE", "ORDERING_CATALOGUE_CREDENTIALS_FILE", "IDENTITY_JWKS_URL",
		"JWT_EXPECTED_ISSUER", "JWT_EXPECTED_AUDIENCE"} {
		t.Run(name, func(t *testing.T) {
			w, f := standardWorld(t)
			fields := map[string]*string{
				"ORDERING_IDENTITY_TOKEN_URL": &f.cfg.TokenURL, "ORDERING_INTEGRATION_ECOSYSTEM_URL": &f.cfg.IntegrationURL,
				"CATALOGUE_URL": &f.cfg.CatalogueURL, "ORDERING_PROVIDER_CREDENTIALS_FILE": &f.cfg.ProviderCredsFile,
				"ORDERING_CATALOGUE_CREDENTIALS_FILE": &f.cfg.CatalogueCredsFile, "IDENTITY_JWKS_URL": &f.cfg.JWKSURL,
				"JWT_EXPECTED_ISSUER": &f.cfg.ExpectedIssuer, "JWT_EXPECTED_AUDIENCE": &f.cfg.ExpectedAudience,
			}
			*fields[name] = ""
			r, out := f.run(t)
			expectFail(t, r, out, "setting", "", name+" is not set")
			if len(w.requests) != 0 {
				t.Errorf("services were contacted with a setting missing: %v", w.requests)
			}
		})
	}
}

func TestPreflightRefusesURLsWithCredentialsOrNoScheme(t *testing.T) {
	_, f := standardWorld(t)
	f.cfg.TokenURL = "http://user:pass@identity.example.test/oauth/v1/token"
	r, out := f.run(t)
	expectFail(t, r, out, "setting", "", "ORDERING_IDENTITY_TOKEN_URL is not an absolute")
	if strings.Contains(out, "pass@") {
		t.Fatal("the URL's credentials were printed")
	}
	_, f = standardWorld(t)
	f.cfg.CatalogueURL = "product-catalogue-commercial:8082"
	r, out = f.run(t)
	expectFail(t, r, out, "setting", "", "CATALOGUE_URL is not an absolute")
}

func TestPreflightCredentialFileFailures(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(t *testing.T, f *fixture)
		fragment string
	}{
		{"missing file", func(t *testing.T, f *fixture) { f.cfg.ProviderCredsFile = filepath.Join(f.dir, "absent.json") }, "not readable"},
		{"a directory", func(t *testing.T, f *fixture) { f.cfg.ProviderCredsFile = f.dir }, "not a regular file"},
		{"malformed JSON", func(t *testing.T, f *fixture) {
			f.cfg.ProviderCredsFile = filepath.Join(f.dir, "bad.json")
			_ = os.WriteFile(f.cfg.ProviderCredsFile, []byte(`{"CANARY-SECRET": `), 0o400)
		}, "not a JSON array"},
		{"entry missing a field", func(t *testing.T, f *fixture) {
			f.cfg.ProviderCredsFile = writeCreds(t, f.dir, "nofield.json", []credEntry{{TenantID: tenantA, BrandID: brandA, ClientID: "CANARY-X"}})
		}, "missing a required field"},
		{"duplicate brand", func(t *testing.T, f *fixture) {
			e := credEntry{tenantA, brandA, "CANARY-C1", "CANARY-SECRET-1"}
			e2 := credEntry{tenantA, brandA, "CANARY-C2", "CANARY-SECRET-2"}
			f.cfg.ProviderCredsFile = writeCreds(t, f.dir, "dup.json", []credEntry{e, e2})
		}, "same brand"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, f := standardWorld(t)
			tc.mutate(t, f)
			r, out := f.run(t)
			expectFail(t, r, out, "provider-credentials", "", tc.fragment)
		})
	}
}

func TestPreflightRefusesGroupOrOtherAccess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits are synthesised on Windows; this runs on Linux (CI and the production image)")
	}
	for _, mode := range []os.FileMode{0o644, 0o604, 0o460, 0o440 | 0o020} {
		t.Run(fmt.Sprintf("%04o", mode), func(t *testing.T) {
			_, f := standardWorld(t)
			if err := os.Chmod(f.cfg.CatalogueCredsFile, mode); err != nil {
				t.Fatal(err)
			}
			r, out := f.run(t)
			expectFail(t, r, out, "catalogue-credentials", "", "allows group write or other access")
		})
	}
	// 0440 (group read only) is accepted.
	_, f := standardWorld(t)
	_ = os.Chmod(f.cfg.CatalogueCredsFile, 0o440)
	if r, out := f.run(t); r.Failed() {
		t.Fatalf("0440 refused:\n%s", out)
	}
}

func TestPreflightRefusesASharedClient(t *testing.T) {
	_, f := standardWorld(t)
	// Brand A's catalogue entry reuses brand A's provider client.
	f.cfg.CatalogueCredsFile = writeCreds(t, f.dir, "shared.json", []credEntry{
		{tenantA, brandA, canary("PCLIENT", brandA), "CANARY-SECRET-X"},
		{tenantA, brandB, canary("CCLIENT", brandB), "CANARY-SECRET-Y"},
	})
	r, out := f.run(t)
	expectFail(t, r, out, "distinct-clients", "", "reuse a provider client")
}

func TestPreflightBrandCoverage(t *testing.T) {
	cases := []struct {
		name     string
		setup    func(w *world, f *fixture)
		check    string
		brand    string
		fragment string
	}{
		{"enabled brand without a catalogue credential", func(w *world, f *fixture) {
			f.cfg.CatalogueCredsFile = writeCreds(t, f.dir, "onlyA.json", []credEntry{{tenantA, brandA, canary("CCLIENT", brandA), "CANARY-SECRET-1"}})
		}, "catalogue-credentials", brandB, "MISSING"},
		{"unsupported brand not declared", func(w *world, f *fixture) { f.cfg.ExcludedBrands = "" }, "brand", brandT, "UNDECLARED"},
		{"declared with the wrong reason", func(w *world, f *fixture) {
			f.cfg.ExcludedBrands = tenantA + ":" + brandT + ":ACTIVATION_UNSUPPORTED"
		}, "exclusion", brandT, "declared ACTIVATION_UNSUPPORTED but IE reports BILLING_CODE_UNVERIFIABLE"},
		{"supported brand declared excluded", func(w *world, f *fixture) {
			f.cfg.ExcludedBrands += "," + tenantA + ":" + brandA + ":BILLING_CODE_UNVERIFIABLE"
		}, "exclusion", brandA, "STALE"},
		{"excluded brand with no connector", func(w *world, f *fixture) { w.brands[brandT].connector = "NO_CONNECTOR" }, "ie-readiness", brandT, "connector=NO_CONNECTOR"},
		{"excluded brand with no adapter", func(w *world, f *fixture) { w.brands[brandT].adapter = "NO_ADAPTER" }, "ie-readiness", brandT, "adapter=NO_ADAPTER"},
		{"undeclared verification", func(w *world, f *fixture) { w.brands[brandB].activation = "CODE_VERIFICATION_UNDECLARED" }, "ie-readiness", brandB, "activation=CODE_VERIFICATION_UNDECLARED"},
		{"exclusion for a brand with no provider credential", func(w *world, f *fixture) {
			f.cfg.ExcludedBrands += "," + tenantA + ":b1000000-0000-4000-8000-0000000000ff:ACTIVATION_UNSUPPORTED"
		}, "exclusion", "b1000000-0000-4000-8000-0000000000ff", "STALE"},
		{"malformed exclusion", func(w *world, f *fixture) { f.cfg.ExcludedBrands = tenantA + ":" + brandT }, "exclusions", "", "not tenant:brand:REASON"},
		{"exclusion with an unknown reason", func(w *world, f *fixture) {
			f.cfg.ExcludedBrands = tenantA + ":" + brandT + ":NOT_WANTED"
		}, "exclusions", "", "not tenant:brand:REASON"},
		{"exclusion declared twice", func(w *world, f *fixture) {
			f.cfg.ExcludedBrands += "," + tenantA + ":" + brandT + ":BILLING_CODE_UNVERIFIABLE"
		}, "exclusions", brandT, "declared twice"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, f := standardWorld(t)
			tc.setup(w, f)
			r, out := f.run(t)
			expectFail(t, r, out, tc.check, tc.brand, tc.fragment)
			if tc.brand != "" && hasLine(out, Excluded, "brand", tc.brand, "") && tc.check != "exclusion" {
				t.Errorf("a misconfigured brand was reported EXCLUDED:\n%s", out)
			}
		})
	}
}

func TestPreflightUnusedCatalogueCredentialWarns(t *testing.T) {
	_, f := standardWorld(t)
	extra := "b1000000-0000-4000-8000-0000000000ee"
	f.cfg.CatalogueCredsFile = writeCreds(t, f.dir, "extra.json", []credEntry{
		{tenantA, brandA, canary("CCLIENT", brandA), "CANARY-SECRET-1"},
		{tenantA, brandB, canary("CCLIENT", brandB), "CANARY-SECRET-2"},
		{tenantA, extra, "CANARY-CCLIENT-ee", "CANARY-SECRET-3"},
	})
	r, out := f.run(t)
	if r.Failed() || !hasLine(out, Warn, "catalogue-credentials", extra, "UNUSED") {
		t.Fatalf("want a WARN and a pass:\n%s", out)
	}
}

func TestPreflightTokenFailures(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(w *world)
		check    string
		fragment string
	}{
		{"token refused", func(w *world) { delete(w.tokens, canary("PCLIENT", brandA)) }, "provider-token", "token refused (HTTP 401)"},
		{"signature does not verify", func(w *world) {
			old := w.tokens[canary("PCLIENT", brandA)]
			bad := old + "-BADSIG"
			w.tokens[canary("PCLIENT", brandA)] = bad
			w.claims[bad] = w.claims[old]
		}, "provider-token", "signature or expiry did not verify"},
		{"wrong issuer", func(w *world) { w.claims[canary("PTOKEN", brandA)].Iss = "https://elsewhere.test" }, "provider-token", "issuer"},
		{"wrong audience", func(w *world) { w.claims[canary("PTOKEN", brandA)].Aud = "other" }, "provider-token", "audience"},
		{"tenant mismatch", func(w *world) { w.claims[canary("PTOKEN", brandA)].TenantID = "a1000000-0000-4000-8000-0000000000ff" }, "provider-token", "tenant claim"},
		{"brand mismatch", func(w *world) { w.claims[canary("PTOKEN", brandA)].BrandID = brandB }, "provider-token", "brand claim"},
		{"provider without its scope", func(w *world) { w.claims[canary("PTOKEN", brandA)].Roles = []string{"other"} }, "provider-token", "lacks the " + ProviderScope},
		{"catalogue with an extra scope", func(w *world) {
			w.claims[canary("CTOKEN", brandA)].Roles = []string{CatalogueScope, ProviderScope}
		}, "catalogue-token", "exactly the " + CatalogueScope},
		{"catalogue not a machine identity", func(w *world) { w.claims[canary("CTOKEN", brandA)].IdentityType = "Human" }, "catalogue-token", "machine identity"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, f := standardWorld(t)
			tc.mutate(w)
			r, out := f.run(t)
			expectFail(t, r, out, tc.check, brandA, tc.fragment)
		})
	}
}

func TestPreflightCredentialStoreFailures(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(w *world)
		check    string
		brand    string
		fragment string
	}{
		{"IE has no Vault", func(w *world) { w.ieHealth = "" }, "ie-credential-store", "", "absent"},
		{"Vault sealed or down", func(w *world) { w.ieHealth = "down" }, "ie-credential-store", "", "status down"},
		{"secret missing for a brand", func(w *world) { w.brands[brandA].secret = "FAILED" }, "ie-credential", brandA, "secret=FAILED"},
		{"development backend", func(w *world) { w.brands[brandB].store = "dev" }, "ie-credential", brandB, "backend=dev"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, f := standardWorld(t)
			tc.mutate(w)
			r, out := f.run(t)
			expectFail(t, r, out, tc.check, tc.brand, tc.fragment)
		})
	}
}

func TestPreflightRouteProbesDiscriminate(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(w *world)
		check    string
		fragment string
	}{
		{"catalogue route not registered", func(w *world) { w.catalogueRouteGone = true }, "catalogue-route", "want JSON 404 NOT_FOUND"},
		{"catalogue authenticates every path", func(w *world) { w.catalogueControlJSON = true }, "catalogue-control", "want a plain 404"},
		{"catalogue accepts the provider credential", func(w *world) { w.catalogueAcceptsProvider = true }, "catalogue-scope", "want 403"},
		{"IE validate not registered", func(w *world) { w.ieValidateGone = true }, "ie-validate", "HTTP 404"},
		{"IE validate matches dummy values", func(w *world) { w.ieValidateResult = "MATCH" }, "ie-validate", "result MATCH"},
		{"IE control not a 404", func(w *world) { w.ieControlStatus = 401 }, "ie-control", "want 404"},
		{"IE accepts the catalogue credential", func(w *world) { w.ieAcceptsCatalogue = true }, "ie-scope", "want 403"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, f := standardWorld(t)
			tc.mutate(w)
			r, out := f.run(t)
			expectFail(t, r, out, tc.check, brandA, tc.fragment)
		})
	}
}

func TestPreflightUnreachableServicesFail(t *testing.T) {
	_, f := standardWorld(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	dead := srv.URL
	srv.Close()
	f.cfg.IntegrationURL = dead
	r, out := f.run(t)
	expectFail(t, r, out, "ie-credential-store", "", "unreachable")
	expectFail(t, r, out, "ie-readiness", brandA, "IE unreachable")
}

func TestPreflightNeedsAtLeastOneActivationBrand(t *testing.T) {
	w := newWorld(t)
	f := newFixture(t, w, nil, nil)
	r, out := f.run(t)
	expectFail(t, r, out, "provider-credentials", "", "no activation brand")
}

func TestActivationConfigured(t *testing.T) {
	if err := ActivationConfigured("http://ie", "http://id/token", "http://cat", 1, 1); err != nil {
		t.Fatalf("configured: %v", err)
	}
	for name, err := range map[string]error{
		"no IE URL":         ActivationConfigured("", "http://id/token", "http://cat", 1, 1),
		"no token URL":      ActivationConfigured("http://ie", "", "http://cat", 1, 1),
		"no provider creds": ActivationConfigured("http://ie", "http://id/token", "http://cat", 0, 1),
	} {
		if err == nil || err.Error() != "provider gateway not configured" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := ActivationConfigured("http://ie", "http://id/token", "http://cat", 1, 0); err == nil ||
		err.Error() != "carrier verification not configured" {
		t.Errorf("no catalogue creds: %v", err)
	}
}
