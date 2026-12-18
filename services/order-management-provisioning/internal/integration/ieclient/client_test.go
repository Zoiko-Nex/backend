package ieclient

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
	activationUC "zoikonex/order-management-provisioning/internal/usecase/activation"
)

// Seed ids for the two brands (dev seed); credentials are synthetic.
const (
	zmTenant = "a1000000-0000-4000-8000-000000000001"
	zmBrand  = "b2000000-0000-4000-8000-000000000001"
	dxTenant = "a1000000-0000-4000-8000-000000000002"
	dxBrand  = "b2000000-0000-4000-8000-000000000002"
)

func jwtFor(tenant, brand string) string {
	enc := base64.RawURLEncoding
	claims, _ := json.Marshal(map[string]string{"tenant_id": tenant, "brand_id": brand})
	return enc.EncodeToString([]byte(`{"alg":"RS256"}`)) + "." + enc.EncodeToString(claims) + ".sig"
}

type fakeIE struct {
	mu          sync.Mutex
	tokenCalls  map[string]int    // client_id → token requests
	issue       map[string]string // client_id → token to issue
	seenAuth    []string
	seenIdem    []string
	seenPaths   []string
	status      string
	activateErr int
}

func newFakeIE(t *testing.T) (*fakeIE, *httptest.Server) {
	f := &fakeIE{tokenCalls: map[string]int{}, issue: map[string]string{
		"zm-client": jwtFor("ten_"+zmTenant, zmBrand),
		"dx-client": jwtFor(dxTenant, dxBrand),
	}, status: domain.ProviderPending}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/oauth/v1/token":
			_ = r.ParseForm()
			id := r.PostForm.Get("client_id")
			if r.PostForm.Get("grant_type") != "client_credentials" || r.PostForm.Get("client_secret") == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.tokenCalls[id]++
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": f.issue[id], "expires_in": 900})
		case "/v1/providers/provisioning/sims/activate":
			f.seenAuth = append(f.seenAuth, r.Header.Get("Authorization"))
			f.seenIdem = append(f.seenIdem, r.Header.Get("Idempotency-Key"))
			f.seenPaths = append(f.seenPaths, r.URL.Path)
			if f.activateErr != 0 {
				w.WriteHeader(f.activateErr)
				_, _ = w.Write([]byte(`{"code":"INVALID_REQUEST","message":"no registered plan mapping","retryable":false}`))
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"response":{"state":"PENDING","confirmed":false,"provider_reference":"ZN0001"},"invocation_id":"inv-1"}`))
		case "/v1/providers/provisioning/sims/activation-status":
			f.seenAuth = append(f.seenAuth, r.Header.Get("Authorization"))
			f.seenPaths = append(f.seenPaths, r.URL.Path)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": f.status, "msisdn": "2065550100"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func creds() []Credential {
	return []Credential{
		{TenantID: zmTenant, BrandID: zmBrand, ClientID: "zm-client", ClientSecret: "synthetic-zm"},
		{TenantID: dxTenant, BrandID: dxBrand, ClientID: "dx-client", ClientSecret: "synthetic-dx"},
	}
}

func activation() activationUC.ActivationRequest {
	return activationUC.ActivationRequest{ICCID: "8901260000000000017", PlanReference: "zm-plan", BillingReference: "zm-billing",
		PostalCode: "98101", IdempotencyKey: "prov-1", CorrelationID: "cor-1"}
}

func TestEachBrandCallsWithItsOwnTokenAndTheProvisioningKey(t *testing.T) {
	f, srv := newFakeIE(t)
	c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())
	ctx := context.Background()

	acc, err := c.ActivateSIM(ctx, zmTenant, zmBrand, activation())
	if err != nil || acc.ProviderReference != "ZN0001" || acc.InvocationID != "inv-1" {
		t.Fatalf("activate = %+v, %v", acc, err)
	}
	if _, err := c.ActivationStatus(ctx, dxTenant, dxBrand, "prov-2", "8901260000000000025"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ActivationStatus(ctx, zmTenant, zmBrand, "prov-1", "8901260000000000017"); err != nil {
		t.Fatal(err)
	}
	if f.seenAuth[0] != "Bearer "+f.issue["zm-client"] || f.seenAuth[1] != "Bearer "+f.issue["dx-client"] {
		t.Fatalf("brands' tokens crossed: %v", f.seenAuth)
	}
	if f.seenIdem[0] != "prov-1" {
		t.Fatalf("Idempotency-Key = %q", f.seenIdem[0])
	}
	// Cached: one token per brand for three calls.
	if f.tokenCalls["zm-client"] != 1 || f.tokenCalls["dx-client"] != 1 {
		t.Fatalf("token requests = %v", f.tokenCalls)
	}
}

func TestATokenForAnotherBrandIsRefusedBeforeAnyCall(t *testing.T) {
	f, srv := newFakeIE(t)
	f.issue["zm-client"] = jwtFor(dxTenant, dxBrand) // misconfigured: ZM's client id is DriverX's account
	c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())
	_, err := c.ActivateSIM(context.Background(), zmTenant, zmBrand, activation())
	if !errors.Is(err, ErrCredentialMismatch) {
		t.Fatalf("err = %v, want ErrCredentialMismatch", err)
	}
	if len(f.seenPaths) != 0 {
		t.Fatalf("a mismatched credential reached the gateway: %v", f.seenPaths)
	}
}

func TestAnUnconfiguredBrandIsUnavailable(t *testing.T) {
	_, srv := newFakeIE(t)
	c := New(srv.URL, srv.URL+"/oauth/v1/token", creds()[:1], srv.Client())
	if c.Configured(dxTenant, dxBrand) {
		t.Fatal("DriverX configured without a credential")
	}
	if _, err := c.ActivateSIM(context.Background(), dxTenant, dxBrand, activation()); !errors.Is(err, activationUC.ErrGatewayUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if New("", srv.URL, creds(), nil).Configured(zmTenant, zmBrand) {
		t.Fatal("configured without a gateway URL")
	}
}

func TestGatewayRefusalCarriesTheCanonicalCodeAnd401ForgetsTheToken(t *testing.T) {
	f, srv := newFakeIE(t)
	c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())
	f.activateErr = http.StatusBadRequest
	_, err := c.ActivateSIM(context.Background(), zmTenant, zmBrand, activation())
	var gerr *activationUC.GatewayError
	if !errors.As(err, &gerr) || gerr.HTTPStatus != 400 || gerr.Code != "INVALID_REQUEST" || gerr.Retryable {
		t.Fatalf("err = %#v", err)
	}
	f.activateErr = http.StatusUnauthorized
	_, _ = c.ActivateSIM(context.Background(), zmTenant, zmBrand, activation())
	f.activateErr = 0
	if _, err := c.ActivateSIM(context.Background(), zmTenant, zmBrand, activation()); err != nil {
		t.Fatal(err)
	}
	if f.tokenCalls["zm-client"] != 2 {
		t.Fatalf("token not renewed after 401: %d requests", f.tokenCalls["zm-client"])
	}
}

func TestAnUnknownStatusIsNotEvidence(t *testing.T) {
	f, srv := newFakeIE(t)
	f.status = "ACTIVATED_MAYBE"
	c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())
	if _, err := c.ActivationStatus(context.Background(), zmTenant, zmBrand, "prov-1", "8901260000000000017"); !errors.Is(err, activationUC.ErrGatewayUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestTheTokenIsRenewedBeforeItExpires(t *testing.T) {
	f, srv := newFakeIE(t)
	c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }
	ctx := context.Background()
	_, _ = c.ActivationStatus(ctx, zmTenant, zmBrand, "k", "8901260000000000017")
	now = now.Add(13 * time.Minute)
	_, _ = c.ActivationStatus(ctx, zmTenant, zmBrand, "k", "8901260000000000017")
	now = now.Add(2 * time.Minute) // 15 minutes: inside the last minute of a 900s token
	_, _ = c.ActivationStatus(ctx, zmTenant, zmBrand, "k", "8901260000000000017")
	if f.tokenCalls["zm-client"] != 2 {
		t.Fatalf("token requests = %d, want 2", f.tokenCalls["zm-client"])
	}
}

func TestLoadCredentialsRefusesIncompleteOrDuplicateEntries(t *testing.T) {
	dir := t.TempDir()
	write := func(v any) string {
		p := filepath.Join(dir, "creds.json")
		b, _ := json.Marshal(v)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if got, err := LoadCredentials(write(creds())); err != nil || len(got) != 2 {
		t.Fatalf("valid file: %v, %v", got, err)
	}
	missing := creds()
	missing[1].ClientSecret = ""
	if _, err := LoadCredentials(write(missing)); err == nil {
		t.Fatal("a credential without a secret was accepted")
	}
	dup := append(creds(), creds()[0])
	if _, err := LoadCredentials(write(dup)); err == nil {
		t.Fatal("two credentials for one brand were accepted")
	}
}
