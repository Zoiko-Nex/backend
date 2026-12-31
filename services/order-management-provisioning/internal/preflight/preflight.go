// Package preflight is Order Management's retail-activation deployment gate
// (issue #230). `server preflight` runs it before the old OMP is stopped (G1,
// in a one-shot container on the new image) and again inside the new
// container (G2). Any failure exits non-zero and stops the deployment.
//
// It proves, with the real configuration, mounts and credentials:
//
//   - every activation setting is present;
//   - both credential files are readable, private, well-formed, and use
//     distinct clients;
//   - every brand's tokens are issued, verify against the identity JWKS, and
//     carry the expected issuer, audience, tenant, brand and scopes;
//   - Product Catalogue authorises the catalogue credential on the
//     verified-carrier-codes route, and the route is registered;
//   - Integration Ecosystem authorises the provider credential, can serve
//     activations for the brand (connector, adapter, code verification,
//     credential store), and its validate route is registered;
//   - every activation brand is either fully ready or explicitly excluded with
//     the reason IE reports.
//
// It never opens the ordering database, never prints a secret, token or
// client ID, never sends an Idempotency-Key and never asks IE to activate
// anything.
package preflight

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"zoikonex/order-management-provisioning/internal/integration/catalogueclient"
	"zoikonex/order-management-provisioning/internal/integration/ieclient"
)

// Scopes the two credentials must carry.
const (
	CatalogueScope = catalogueclient.Scope
	ProviderScope  = "integration:provider:invoke"
)

// Exclusion reasons: the IE activation results that describe a provider which
// cannot take a verified retail activation. Nothing else may be excluded.
var exclusionReasons = []string{
	"ACTIVATION_UNSUPPORTED",
	"CODE_VERIFICATION_UNSUPPORTED",
	"BILLING_CODE_UNVERIFIABLE",
}

// Validation results that dummy values may legitimately produce. MATCH on
// dummy values would mean the comparison is broken.
var dummyValidateResults = []string{"UNMAPPED", "MISMATCH", "BILLING_UNVERIFIABLE"}

// Route paths.
const (
	catalogueCodesPath   = "/v1/products/%s/verified-carrier-codes"
	catalogueControlPath = "/v1/products/%s/zn-preflight-no-such-route"
	ieReadinessPath      = "/v1/providers/provisioning/sims/activation-readiness"
	ieValidatePath       = "/v1/providers/provisioning/sims/activation-mapping/validate"
	ieControlPath        = "/v1/providers/provisioning/sims/zn-preflight-no-such-route"
	ieHealthPath         = "/health"
)

// Claims is what the preflight needs of a verified token.
type Claims struct {
	Iss          string
	Aud          string
	TenantID     string
	BrandID      string
	IdentityType string
	Roles        []string
}

// Verifier verifies a token's signature against the identity JWKS and returns
// its claims. Expiry is part of verification.
type Verifier interface {
	Verify(token string) (*Claims, error)
}

// Config is the preflight's input. The setting names are the environment
// variables OMP reads.
type Config struct {
	TokenURL           string // ORDERING_IDENTITY_TOKEN_URL
	IntegrationURL     string // ORDERING_INTEGRATION_ECOSYSTEM_URL
	CatalogueURL       string // CATALOGUE_URL
	ProviderCredsFile  string // ORDERING_PROVIDER_CREDENTIALS_FILE
	CatalogueCredsFile string // ORDERING_CATALOGUE_CREDENTIALS_FILE
	JWKSURL            string // IDENTITY_JWKS_URL
	ExpectedIssuer     string // JWT_EXPECTED_ISSUER
	ExpectedAudience   string // JWT_EXPECTED_AUDIENCE
	ExcludedBrands     string // ORDERING_PREFLIGHT_EXCLUDED_BRANDS
	HTTP               *http.Client
	Verifier           Verifier
	// NewVerifier builds the verifier once the JWKS URL is known to be set.
	// Used when Verifier is nil.
	NewVerifier func(jwksURL string) (Verifier, error)
}

// Status of one report line.
const (
	Pass     = "PASS"
	Fail     = "FAIL"
	Warn     = "WARN"
	Excluded = "EXCLUDED"
)

// Line is one reported result. Detail carries statuses and codes only.
type Line struct {
	Status string
	Check  string
	Entry  string // "tenant=<id> brand=<id>" or empty
	Detail string
}

// Report is the preflight's outcome.
type Report struct {
	Lines []Line
}

// Failed is true when any line failed.
func (r *Report) Failed() bool {
	return slices.ContainsFunc(r.Lines, func(l Line) bool { return l.Status == Fail })
}

func (r *Report) add(status, check, entry, detail string) {
	r.Lines = append(r.Lines, Line{Status: status, Check: check, Entry: entry, Detail: detail})
}

// Write prints the report, one line per result, and a verdict.
func (r *Report) Write(w io.Writer) {
	for _, l := range r.Lines {
		parts := []string{l.Status, l.Check}
		if l.Entry != "" {
			parts = append(parts, l.Entry)
		}
		if l.Detail != "" {
			parts = append(parts, l.Detail)
		}
		_, _ = fmt.Fprintln(w, strings.Join(parts, " "))
	}
	if r.Failed() {
		_, _ = fmt.Fprintln(w, "PREFLIGHT FAILED")
	} else {
		_, _ = fmt.Fprintln(w, "PREFLIGHT PASSED")
	}
}

type brandKey struct{ tenant, brand string }

func keyOf(tenant, brand string) brandKey {
	return brandKey{strings.ToLower(strings.TrimSpace(tenant)), strings.ToLower(strings.TrimSpace(brand))}
}

func (k brandKey) entry() string { return "tenant=" + k.tenant + " brand=" + k.brand }

// Run executes every check and returns the report. It never returns early on
// a brand failure, so one run lists every problem.
func Run(ctx context.Context, cfg Config) *Report {
	r := &Report{}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	// Redirects are never followed: a probe must see the answer of the
	// service it names.
	client := *cfg.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	p := &prober{cfg: cfg, http: &client, report: r}

	if !p.checkSettings() {
		return r
	}
	if cfg.Verifier == nil {
		if cfg.NewVerifier == nil {
			r.add(Fail, "token-verifier", "", "no verifier configured")
			return r
		}
		v, err := cfg.NewVerifier(cfg.JWKSURL)
		if err != nil {
			r.add(Fail, "token-verifier", "", "could not be built")
			return r
		}
		p.cfg.Verifier = v
	}

	providers, okP := loadFile(r, "provider-credentials", cfg.ProviderCredsFile, func(path string) ([]cred, error) {
		c, err := ieclient.LoadCredentials(path)
		out := make([]cred, len(c))
		for i, x := range c {
			out[i] = cred{x.TenantID, x.BrandID, x.ClientID, x.ClientSecret}
		}
		return out, err
	})
	catalogue, okC := loadFile(r, "catalogue-credentials", cfg.CatalogueCredsFile, func(path string) ([]cred, error) {
		c, err := catalogueclient.LoadCredentials(path)
		out := make([]cred, len(c))
		for i, x := range c {
			out[i] = cred{x.TenantID, x.BrandID, x.ClientID, x.ClientSecret}
		}
		return out, err
	})
	exclusions, okX := parseExclusions(r, cfg.ExcludedBrands)
	if !okP || !okC || !okX {
		return r
	}
	if len(providers) == 0 {
		r.add(Fail, "provider-credentials", "", "no activation brand is configured")
		return r
	}

	p.checkDistinctClients(providers, catalogue)
	p.checkIEHealth(ctx)

	catalogueByBrand := map[brandKey]cred{}
	for _, c := range catalogue {
		catalogueByBrand[keyOf(c.tenant, c.brand)] = c
	}
	providerBrands := map[brandKey]bool{}
	for _, c := range providers {
		k := keyOf(c.tenant, c.brand)
		providerBrands[k] = true
		p.checkBrand(ctx, k, c, catalogueByBrand, exclusions)
	}
	for k := range exclusions {
		if !providerBrands[k] {
			r.add(Fail, "exclusion", k.entry(), "STALE: excluded brand has no provider credential")
		}
	}
	for k := range catalogueByBrand {
		if !providerBrands[k] {
			r.add(Warn, "catalogue-credentials", k.entry(), "UNUSED: no provider credential for this brand")
		}
	}
	return r
}

type cred struct{ tenant, brand, clientID, secret string }

type prober struct {
	cfg    Config
	http   *http.Client
	report *Report
}

func (p *prober) checkSettings() bool {
	settings := []struct{ name, value string }{
		{"ORDERING_IDENTITY_TOKEN_URL", p.cfg.TokenURL},
		{"ORDERING_INTEGRATION_ECOSYSTEM_URL", p.cfg.IntegrationURL},
		{"CATALOGUE_URL", p.cfg.CatalogueURL},
		{"ORDERING_PROVIDER_CREDENTIALS_FILE", p.cfg.ProviderCredsFile},
		{"ORDERING_CATALOGUE_CREDENTIALS_FILE", p.cfg.CatalogueCredsFile},
		{"IDENTITY_JWKS_URL", p.cfg.JWKSURL},
		{"JWT_EXPECTED_ISSUER", p.cfg.ExpectedIssuer},
		{"JWT_EXPECTED_AUDIENCE", p.cfg.ExpectedAudience},
	}
	ok := true
	for _, s := range settings {
		if strings.TrimSpace(s.value) == "" {
			p.report.add(Fail, "setting", "", s.name+" is not set")
			ok = false
			continue
		}
		p.report.add(Pass, "setting", "", s.name+" is set")
	}
	for _, s := range []struct{ name, value string }{
		{"ORDERING_IDENTITY_TOKEN_URL", p.cfg.TokenURL},
		{"ORDERING_INTEGRATION_ECOSYSTEM_URL", p.cfg.IntegrationURL},
		{"CATALOGUE_URL", p.cfg.CatalogueURL},
		{"IDENTITY_JWKS_URL", p.cfg.JWKSURL},
	} {
		if strings.TrimSpace(s.value) == "" {
			continue
		}
		if u, err := url.Parse(s.value); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			p.report.add(Fail, "setting", "", s.name+" is not an absolute http(s) URL without credentials")
			ok = false
		}
	}
	return ok
}

// loadFile checks a credential file's type and permissions, then parses it
// with the same loader OMP uses. Errors name the check, never a value.
func loadFile(r *Report, check, path string, load func(string) ([]cred, error)) ([]cred, bool) {
	info, err := os.Stat(path)
	if err != nil {
		r.add(Fail, check, "", "not readable")
		return nil, false
	}
	if !info.Mode().IsRegular() {
		r.add(Fail, check, "", "not a regular file")
		return nil, false
	}
	// Windows synthesises permission bits from the read-only attribute, so
	// they say nothing there; production runs on Linux, where they are real.
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm&0o027 != 0 {
		r.add(Fail, check, "", fmt.Sprintf("mode %04o allows group write or other access", perm))
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		r.add(Fail, check, "", "not readable by this process")
		return nil, false
	}
	_ = f.Close()
	creds, err := load(path)
	if err != nil {
		r.add(Fail, check, "", "malformed: "+loaderReason(err))
		return nil, false
	}
	r.add(Pass, check, "", fmt.Sprintf("%d entr%s, mode %04o", len(creds), plural(len(creds)), info.Mode().Perm()))
	return creds, true
}

// loaderReason keeps a loader error's index-and-rule text and drops anything
// that could quote file content (JSON syntax errors quote nothing secret, but
// they are reduced to a fixed phrase anyway).
func loaderReason(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "are required"):
		return "an entry is missing a required field"
	case strings.Contains(msg, "same brand"):
		return "two entries for the same brand"
	case strings.Contains(msg, "parse"):
		return "not a JSON array of credentials"
	default:
		return "could not be read"
	}
}

func plural(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}

func (p *prober) checkDistinctClients(providers, catalogue []cred) {
	providerClients := map[string]bool{}
	for _, c := range providers {
		providerClients[c.clientID] = true
	}
	shared := 0
	for _, c := range catalogue {
		if providerClients[c.clientID] {
			shared++
		}
	}
	if shared > 0 {
		p.report.add(Fail, "distinct-clients", "", fmt.Sprintf("%d catalogue credential(s) reuse a provider client", shared))
		return
	}
	p.report.add(Pass, "distinct-clients", "", "no catalogue credential reuses a provider client")
}

// parseExclusions reads tenant:brand:REASON entries, comma separated.
func parseExclusions(r *Report, raw string) (map[brandKey]string, bool) {
	out := map[brandKey]string{}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		r.add(Pass, "exclusions", "", "none declared")
		return out, true
	}
	ok := true
	for i, item := range strings.Split(raw, ",") {
		parts := strings.Split(strings.TrimSpace(item), ":")
		if len(parts) != 3 || !isID(parts[0]) || !isID(parts[1]) || !slices.Contains(exclusionReasons, parts[2]) {
			r.add(Fail, "exclusions", "", fmt.Sprintf("entry %d is not tenant:brand:REASON with REASON one of %s", i, strings.Join(exclusionReasons, "|")))
			ok = false
			continue
		}
		k := keyOf(parts[0], parts[1])
		if _, dup := out[k]; dup {
			r.add(Fail, "exclusions", k.entry(), "declared twice")
			ok = false
			continue
		}
		out[k] = parts[2]
	}
	if ok {
		r.add(Pass, "exclusions", "", fmt.Sprintf("%d declared", len(out)))
	}
	return out, ok
}

// isID accepts the identifier shapes used for tenants and brands: UUIDs, with
// an optional ten_ prefix on tenants. No separators beyond '-' and '_'.
func isID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// checkIEHealth requires IE's credential store to be up: Vault configured,
// initialised and unsealed. An absent check means VAULT_ADDR is unset.
func (p *prober) checkIEHealth(ctx context.Context) {
	status, body, _, err := p.do(ctx, http.MethodGet, p.cfg.IntegrationURL+ieHealthPath, "", nil)
	if err != nil {
		p.report.add(Fail, "ie-credential-store", "", "IE health unreachable")
		return
	}
	var h struct {
		Checks map[string]struct {
			Status string `json:"status"`
		} `json:"checks"`
	}
	if json.Unmarshal(body, &h) != nil {
		p.report.add(Fail, "ie-credential-store", "", fmt.Sprintf("IE health answer unreadable (HTTP %d)", status))
		return
	}
	cs, ok := h.Checks["credential_store"]
	switch {
	case !ok:
		p.report.add(Fail, "ie-credential-store", "", "absent: IE has no Vault configured")
	case cs.Status != "up":
		p.report.add(Fail, "ie-credential-store", "", "status "+safeWord(cs.Status)+": Vault unreachable, sealed or uninitialised")
	default:
		p.report.add(Pass, "ie-credential-store", "", "up")
	}
}

func (p *prober) checkBrand(ctx context.Context, k brandKey, provider cred, catalogueByBrand map[brandKey]cred, exclusions map[brandKey]string) {
	entry := k.entry()
	providerToken, ok := p.token(ctx, "provider-token", entry, provider, func(c *Claims) string {
		if !slices.Contains(c.Roles, ProviderScope) {
			return "lacks the " + ProviderScope + " scope"
		}
		return ""
	})
	if !ok {
		return
	}

	readiness, ok := p.readiness(ctx, entry, providerToken)
	if !ok {
		return
	}
	if readiness.Connector != "OK" || readiness.Adapter != "OK" {
		// A missing or misconfigured connector is never an exclusion.
		p.report.add(Fail, "ie-readiness", entry, fmt.Sprintf("connector=%s adapter=%s", safeWord(readiness.Connector), safeWord(readiness.Adapter)))
		return
	}
	declared, isExcluded := exclusions[k]
	switch {
	case readiness.Activation == "SUPPORTED" && isExcluded:
		p.report.add(Fail, "exclusion", entry, "STALE: provider supports verified activation but the brand is declared excluded ("+declared+")")
		return
	case readiness.Activation == "SUPPORTED":
		// Enabled for retail activation: every check below must pass.
	case slices.Contains(exclusionReasons, readiness.Activation) && isExcluded && declared == readiness.Activation:
		p.report.add(Excluded, "brand", entry, "provider="+safeWord(readiness.Provider)+" reason="+declared)
		return
	case slices.Contains(exclusionReasons, readiness.Activation) && isExcluded:
		p.report.add(Fail, "exclusion", entry, "declared "+declared+" but IE reports "+readiness.Activation)
		return
	case slices.Contains(exclusionReasons, readiness.Activation):
		p.report.add(Fail, "brand", entry, "UNDECLARED: provider "+safeWord(readiness.Provider)+" reports "+readiness.Activation+"; declare it in ORDERING_PREFLIGHT_EXCLUDED_BRANDS or fix the connector")
		return
	default:
		p.report.add(Fail, "ie-readiness", entry, "activation="+safeWord(readiness.Activation))
		return
	}

	store := readiness.CredentialStore
	if store.Backend != "vault" || store.Token.Status != "OK" || store.Permission.Status != "OK" || store.Secret.Status != "OK" {
		p.report.add(Fail, "ie-credential", entry, fmt.Sprintf("backend=%s token=%s permission=%s secret=%s",
			safeWord(store.Backend), store.Token.describe(), store.Permission.describe(), store.Secret.describe()))
	} else {
		p.report.add(Pass, "ie-credential", entry, "token, read permission and secret metadata OK")
	}
	if !readiness.Ready {
		p.report.add(Fail, "ie-readiness", entry, "IE does not report the brand ready")
	} else {
		p.report.add(Pass, "ie-readiness", entry, "provider="+safeWord(readiness.Provider)+" activation=SUPPORTED")
	}

	catalogue, hasCatalogue := catalogueByBrand[k]
	if !hasCatalogue {
		p.report.add(Fail, "catalogue-credentials", entry, "MISSING: an activation brand has no catalogue credential")
		p.probeIEValidate(ctx, entry, providerToken, "")
		return
	}
	catalogueToken, ok := p.token(ctx, "catalogue-token", entry, catalogue, func(c *Claims) string {
		if !strings.EqualFold(c.IdentityType, "Machine") {
			return "is not a machine identity"
		}
		if len(c.Roles) != 1 || c.Roles[0] != CatalogueScope {
			return "does not carry exactly the " + CatalogueScope + " scope"
		}
		return ""
	})
	if !ok {
		p.probeIEValidate(ctx, entry, providerToken, "")
		return
	}
	p.probeCatalogue(ctx, entry, catalogueToken, providerToken)
	p.probeIEValidate(ctx, entry, providerToken, catalogueToken)
}

// token obtains and verifies one credential's token. extra checks claims
// beyond issuer, audience, tenant and brand; it returns a reason or "".
func (p *prober) token(ctx context.Context, check, entry string, c cred, extra func(*Claims) string) (string, bool) {
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {c.clientID}, "client_secret": {c.secret}}
	status, body, _, err := p.do(ctx, http.MethodPost, p.cfg.TokenURL, "", []byte(form.Encode()))
	if err != nil {
		p.report.add(Fail, check, entry, "token endpoint unreachable")
		return "", false
	}
	if status != http.StatusOK {
		p.report.add(Fail, check, entry, fmt.Sprintf("token refused (HTTP %d)", status))
		return "", false
	}
	var tr struct {
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal(body, &tr) != nil || tr.AccessToken == "" {
		p.report.add(Fail, check, entry, "token answer unreadable")
		return "", false
	}
	claims, err := p.cfg.Verifier.Verify(tr.AccessToken)
	if err != nil {
		p.report.add(Fail, check, entry, "signature or expiry did not verify against IDENTITY_JWKS_URL")
		return "", false
	}
	var reason string
	switch {
	case claims.Iss != p.cfg.ExpectedIssuer:
		reason = "issuer is not JWT_EXPECTED_ISSUER"
	case claims.Aud != p.cfg.ExpectedAudience:
		reason = "audience is not JWT_EXPECTED_AUDIENCE"
	case !strings.EqualFold(strings.TrimPrefix(claims.TenantID, "ten_"), strings.TrimPrefix(c.tenant, "ten_")):
		reason = "tenant claim does not match the entry"
	case !strings.EqualFold(claims.BrandID, c.brand):
		reason = "brand claim does not match the entry"
	default:
		reason = extra(claims)
	}
	if reason != "" {
		p.report.add(Fail, check, entry, "token "+reason)
		return "", false
	}
	p.report.add(Pass, check, entry, "issued; signature, issuer, audience, tenant, brand and scope verified")
	return tr.AccessToken, true
}

type storeCheck struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
}

func (s storeCheck) describe() string {
	if s.Reason == "" {
		return safeWord(s.Status)
	}
	return safeWord(s.Status) + ":" + safeWord(s.Reason)
}

type readinessAnswer struct {
	Ready           bool   `json:"ready"`
	Connector       string `json:"connector"`
	Adapter         string `json:"adapter"`
	Activation      string `json:"activation"`
	Provider        string `json:"provider"`
	CredentialStore struct {
		Backend    string     `json:"backend"`
		Token      storeCheck `json:"token"`
		Permission storeCheck `json:"permission"`
		Secret     storeCheck `json:"secret"`
	} `json:"credential_store"`
}

func (p *prober) readiness(ctx context.Context, entry, providerToken string) (*readinessAnswer, bool) {
	status, body, _, err := p.do(ctx, http.MethodGet, p.cfg.IntegrationURL+ieReadinessPath, providerToken, nil)
	if err != nil {
		p.report.add(Fail, "ie-readiness", entry, "IE unreachable")
		return nil, false
	}
	if status != http.StatusOK {
		p.report.add(Fail, "ie-readiness", entry, fmt.Sprintf("HTTP %d%s", status, errorCode(body)))
		return nil, false
	}
	var a readinessAnswer
	if json.Unmarshal(body, &a) != nil || a.Connector == "" {
		p.report.add(Fail, "ie-readiness", entry, "answer unreadable")
		return nil, false
	}
	return &a, true
}

// probeCatalogue proves the verified-carrier-codes route is registered and
// authorises the catalogue credential, and only it.
func (p *prober) probeCatalogue(ctx context.Context, entry, catalogueToken, providerToken string) {
	product := randomUUID()
	target := p.cfg.CatalogueURL + fmt.Sprintf(catalogueCodesPath, product)
	control := p.cfg.CatalogueURL + fmt.Sprintf(catalogueControlPath, product)

	status, body, ctype, err := p.do(ctx, http.MethodGet, target, catalogueToken, nil)
	switch {
	case err != nil:
		p.report.add(Fail, "catalogue-route", entry, "catalogue unreachable")
		return
	case status == http.StatusNotFound && isJSON(ctype) && errorCodeIs(body, "NOT_FOUND"):
		p.report.add(Pass, "catalogue-route", entry, "authorised; unknown product answers JSON 404 NOT_FOUND")
	default:
		p.report.add(Fail, "catalogue-route", entry, fmt.Sprintf("unknown product answered HTTP %d%s, want JSON 404 NOT_FOUND", status, errorCode(body)))
	}

	status, body, ctype, err = p.do(ctx, http.MethodGet, control, catalogueToken, nil)
	if err != nil || status != http.StatusNotFound || isJSON(ctype) {
		p.report.add(Fail, "catalogue-control", entry, fmt.Sprintf("unregistered path answered HTTP %d%s, want a plain 404", status, errorCode(body)))
	} else {
		p.report.add(Pass, "catalogue-control", entry, "unregistered path answers a plain 404")
	}

	status, _, _, err = p.do(ctx, http.MethodGet, target, providerToken, nil)
	if err != nil || status != http.StatusForbidden {
		p.report.add(Fail, "catalogue-scope", entry, fmt.Sprintf("provider credential answered HTTP %d, want 403", status))
	} else {
		p.report.add(Pass, "catalogue-scope", entry, "provider credential refused (403)")
	}
}

// probeIEValidate proves the validate route is registered and authorises the
// provider credential, with dummy values that name no carrier code. No
// Idempotency-Key is sent; the route claims none and sends nothing.
func (p *prober) probeIEValidate(ctx context.Context, entry, providerToken, catalogueToken string) {
	tag := "zn-preflight-" + randomUUID()
	body, _ := json.Marshal(map[string]string{
		"plan_reference":                 tag + "-plan",
		"billing_reference":              tag + "-billing",
		"expected_provider_plan":         "zn-preflight-not-a-carrier-code",
		"expected_provider_billing_code": "zn-preflight-not-a-carrier-code",
	})
	status, answer, _, err := p.do(ctx, http.MethodPost, p.cfg.IntegrationURL+ieValidatePath, providerToken, body)
	var res struct {
		Result string `json:"result"`
	}
	switch {
	case err != nil:
		p.report.add(Fail, "ie-validate", entry, "IE unreachable")
	case status != http.StatusOK:
		p.report.add(Fail, "ie-validate", entry, fmt.Sprintf("HTTP %d%s, want 200", status, errorCode(answer)))
	case json.Unmarshal(answer, &res) != nil || !slices.Contains(dummyValidateResults, res.Result):
		p.report.add(Fail, "ie-validate", entry, "result "+safeWord(res.Result)+" on dummy values, want UNMAPPED, MISMATCH or BILLING_UNVERIFIABLE")
	default:
		p.report.add(Pass, "ie-validate", entry, "authorised; dummy values answer "+res.Result)
	}

	status, answer, _, err = p.do(ctx, http.MethodPost, p.cfg.IntegrationURL+ieControlPath, providerToken, []byte("{}"))
	if err != nil || status != http.StatusNotFound {
		p.report.add(Fail, "ie-control", entry, fmt.Sprintf("unregistered path answered HTTP %d%s, want 404", status, errorCode(answer)))
	} else {
		p.report.add(Pass, "ie-control", entry, "unregistered path answers 404")
	}

	if catalogueToken == "" {
		return
	}
	status, _, _, err = p.do(ctx, http.MethodPost, p.cfg.IntegrationURL+ieValidatePath, catalogueToken, body)
	if err != nil || status != http.StatusForbidden {
		p.report.add(Fail, "ie-scope", entry, fmt.Sprintf("catalogue credential answered HTTP %d, want 403", status))
	} else {
		p.report.add(Pass, "ie-scope", entry, "catalogue credential refused (403)")
	}
}

// do sends one request. A token goes in the Authorization header only; a body
// with no token is the form-encoded token request.
func (p *prober) do(ctx context.Context, method, target, token string, body []byte) (int, []byte, string, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rdr)
	if err != nil {
		return 0, nil, "", err
	}
	switch {
	case token != "":
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
	case body != nil:
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("X-Correlation-Id", randomUUID())
	resp, err := p.http.Do(req)
	if err != nil {
		return 0, nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	return resp.StatusCode, b, resp.Header.Get("Content-Type"), nil
}

func isJSON(contentType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "application/json")
}

func errorCodeIs(body []byte, code string) bool {
	var e struct {
		Code string `json:"code"`
	}
	return json.Unmarshal(body, &e) == nil && e.Code == code
}

// errorCode renders an error envelope's code, if any, for a FAIL line.
func errorCode(body []byte) string {
	var e struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(body, &e) != nil || e.Code == "" {
		return ""
	}
	return " " + safeWord(e.Code)
}

// safeWord passes through status and code words and replaces anything else,
// so a FAIL line can never carry free text from a remote answer.
func safeWord(s string) string {
	if s == "" {
		return "-"
	}
	if len(s) > 64 {
		return "?"
	}
	for _, c := range s {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return "?"
		}
	}
	return s
}

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// ActivationConfigured reports, from configuration alone, whether OMP can
// accept retail activations. It backs the retail_activation Soft health check:
// a failure reports the service "degraded" without stopping it. The messages
// are fixed and carry no value.
func ActivationConfigured(integrationURL, tokenURL, catalogueURL string, providerCreds, catalogueCreds int) error {
	if integrationURL == "" || tokenURL == "" || providerCreds == 0 {
		return errProviderGatewayNotConfigured
	}
	if catalogueURL == "" || catalogueCreds == 0 {
		return errCarrierVerificationNotConfigured
	}
	return nil
}

type fixedError string

func (e fixedError) Error() string { return string(e) }

const (
	errProviderGatewayNotConfigured     = fixedError("provider gateway not configured")
	errCarrierVerificationNotConfigured = fixedError("carrier verification not configured")
)
