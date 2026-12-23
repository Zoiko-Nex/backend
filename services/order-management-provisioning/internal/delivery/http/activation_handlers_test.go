package http

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/idempotency"

	domain "zoikonex/order-management-provisioning/internal/domain/activation"
	ucactivation "zoikonex/order-management-provisioning/internal/usecase/activation"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
)

type activationRig struct {
	router   http.Handler
	verifier *JWTVerifier
}

func newActivationRig(t *testing.T, uc *ucactivation.Usecase) *activationRig {
	t.Helper()
	v := devVerifier(t)
	h := NewHTTPHandler(nil, nil)
	if uc != nil {
		h = h.WithActivations(uc)
	}
	return &activationRig{
		router:   NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), h, v, http.NotFoundHandler(), idempotency.NewMemoryStore(time.Hour)),
		verifier: v,
	}
}

func (rig *activationRig) token(t *testing.T, brand string, roles ...string) string {
	t.Helper()
	tok, err := rig.verifier.SignToken(JWTClaims{Sub: "svc-retail", TenantID: mtTenant, BrandID: brand,
		IdentityType: "Machine", Roles: roles, Exp: time.Now().Add(5 * time.Minute).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (rig *activationRig) do(method, path, token, idemKey, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	rec := httptest.NewRecorder()
	rig.router.ServeHTTP(rec, req)
	return rec
}

func TestOrderActivationAnswers503WhenNotConfigured(t *testing.T) {
	rig := newActivationRig(t, nil)
	rec := rig.do("POST", "/v1/order-activations", rig.token(t, mtBrand, "order:write"), "k-1", `{}`)
	if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != "ACTIVATION_UNAVAILABLE" {
		t.Fatalf("status %d %s", rec.Code, rec.Body)
	}
}

func TestOrderActivationRequiresAnIdempotencyKeyAndRefusesUnknownFields(t *testing.T) {
	rig := newActivationRig(t, ucactivation.New(ucactivation.Deps{}))
	tok := rig.token(t, mtBrand, "order:write")
	if rec := rig.do("POST", "/v1/order-activations", tok, "", `{}`); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "MISSING_IDEMPOTENCY_KEY" {
		t.Fatalf("no key: %d %s", rec.Code, rec.Body)
	}
	// A misspelt field must not be silently ignored, e.g. a tenant the caller
	// tries to choose for itself.
	if rec := rig.do("POST", "/v1/order-activations", tok, "k-2", `{"tenant_id":"other"}`); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "INVALID_JSON" {
		t.Fatalf("unknown field: %d %s", rec.Code, rec.Body)
	}
	// Validation names the field and writes nothing (the usecase has no store).
	rec := rig.do("POST", "/v1/order-activations", tok, "k-3", `{"external_order_reference":"WEB-1"}`)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "INVALID_INPUT" {
		t.Fatalf("invalid body: %d %s", rec.Code, rec.Body)
	}
}

func TestOrderActivationNeedsABrandBoundToken(t *testing.T) {
	rig := newActivationRig(t, ucactivation.New(ucactivation.Deps{}))
	rec := rig.do("POST", "/v1/order-activations", rig.token(t, "", "order:write"), "k-1", `{"external_order_reference":"WEB-1"}`)
	if rec.Code != http.StatusForbidden || errorCode(t, rec) != "BRAND_REQUIRED" {
		t.Fatalf("status %d %s", rec.Code, rec.Body)
	}
}

func TestSIMInventoryRoutesNeedTheirOwnScope(t *testing.T) {
	rig := newActivationRig(t, ucactivation.New(ucactivation.Deps{}))
	retail := rig.token(t, mtBrand, "order:write") // a website credential
	for _, r := range []struct{ method, path string }{
		{"POST", "/v1/sim-inventory/imports"},
		{"POST", "/v1/sim-inventory/verifications"},
		{"GET", "/v1/sim-inventory/summary"},
	} {
		if rec := rig.do(r.method, r.path, retail, "k-"+r.path, `{}`); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s with the order scope only: %d", r.method, r.path, rec.Code)
		}
	}
	// With the scope, the import validates its batch (no store reached).
	ops := rig.token(t, mtBrand, "order:sim-inventory")
	if rec := rig.do("POST", "/v1/sim-inventory/imports", ops, "k-imp", `{"sims":[]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty import with scope: %d %s", rec.Code, rec.Body)
	}
}

func TestActivationResponseShowsTheNumberOnlyWhenActive(t *testing.T) {
	base := domain.Activation{ActivationID: "a", ICCID: "8901260000000000017", MSISDN: "2065550100",
		ConfirmedBy: "SUBSCRIBER_LOOKUP", FailureReason: "provider said no", NextCheckAt: time.Now()}
	for _, status := range []string{domain.StatusSIMReserved, domain.StatusSubmitted, domain.StatusRequiresAttention, domain.StatusFailed} {
		a := base
		a.Status = status
		out := toActivationResponse(&a)
		if out.MSISDN != "" || out.ConfirmedBy != "" {
			t.Errorf("%s exposes msisdn %q / confirmed_by %q", status, out.MSISDN, out.ConfirmedBy)
		}
		if (status == domain.StatusFailed) != (out.FailureReason != "") {
			t.Errorf("%s failure_reason = %q", status, out.FailureReason)
		}
		if (status == domain.StatusFailed) != (out.NextCheckAt == nil) {
			t.Errorf("%s next_check_at = %v", status, out.NextCheckAt)
		}
	}
	a := base
	a.Status = domain.StatusActive
	if out := toActivationResponse(&a); out.MSISDN != "2065550100" || out.ConfirmedBy != "SUBSCRIBER_LOOKUP" || out.NextCheckAt != nil {
		t.Fatalf("ACTIVE = %+v", out)
	}
}

func TestActivationErrorsMapToTheEnvelope(t *testing.T) {
	h := NewHTTPHandler(nil, nil)
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{&ucactivation.ValidationError{Field: "postal_code", Message: "bad"}, 400, "INVALID_INPUT"},
		{domain.ErrNotFound, 404, "NOT_FOUND"},
		{domain.ErrBrandRequired, 403, "BRAND_REQUIRED"},
		{domain.ErrExternalReferenceConflict, 409, "EXTERNAL_REFERENCE_CONFLICT"},
		{domain.ErrPaymentMissing, 422, "PAYMENT_NOT_AUTHORIZED"},
		{domain.ErrPaymentReferenceReused, 409, "PAYMENT_REFERENCE_REUSED"},
		{fmt.Errorf("%w: 3900 vs 3800", domain.ErrPaymentMismatch), 422, "PAYMENT_AMOUNT_MISMATCH"},
		{fmt.Errorf("%w: no plan", domain.ErrPlanMapping), 422, "PLAN_MAPPING_INVALID"},
		{domain.ErrNoSIMAvailable, 409, "NO_SIM_AVAILABLE"},
		{domain.ErrSIMNotAvailable, 409, "SIM_NOT_AVAILABLE"},
		{domain.ErrUnavailable, 503, "ACTIVATION_UNAVAILABLE"},
		{ucorder.ErrCustomerAccountNotOwned, 422, "CUSTOMER_ACCOUNT_NOT_OWNED"},
		{ucorder.ErrOwnershipLookupUnavailable, 503, "OWNERSHIP_LOOKUP_UNAVAILABLE"},
		{errors.New("boom"), 500, ""},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.respondActivationError(rec, httptest.NewRequest("POST", "/v1/order-activations", nil), c.err)
		if rec.Code != c.status || (c.code != "" && errorCode(t, rec) != c.code) {
			t.Errorf("%v → %d %s, want %d %s", c.err, rec.Code, errorCode(t, rec), c.status, c.code)
		}
		if c.status == 500 && strings.Contains(rec.Body.String(), "boom") {
			t.Errorf("an internal error leaked: %s", rec.Body)
		}
	}
}

// Saying an order is paid for is server-to-server: a person's token (which a
// browser may hold) is refused even with the order scope.
func TestOrderActivationNeedsAMachineCredential(t *testing.T) {
	rig := newActivationRig(t, ucactivation.New(ucactivation.Deps{}))
	tok, err := rig.verifier.SignToken(JWTClaims{Sub: "usr-1", TenantID: mtTenant, BrandID: mtBrand,
		IdentityType: "Human", Roles: []string{"order:write"}, Exp: time.Now().Add(5 * time.Minute).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	rec := rig.do("POST", "/v1/order-activations", tok, "k-h", `{"external_order_reference":"WEB-1"}`)
	if rec.Code != http.StatusForbidden || errorCode(t, rec) != "MACHINE_CREDENTIAL_REQUIRED" {
		t.Fatalf("human token: %d %s", rec.Code, rec.Body)
	}
}

// A payment "success" flag, as a browser checkout might send, is not part of
// the contract and is refused rather than read or ignored.
func TestOrderActivationRefusesAPaymentSuccessFlag(t *testing.T) {
	rig := newActivationRig(t, ucactivation.New(ucactivation.Deps{}))
	tok := rig.token(t, mtBrand, "order:write")
	for i, body := range []string{
		`{"payment":{"status":"SUCCEEDED"}}`,
		`{"payment_succeeded":true}`,
		`{"payment":{"provider":"psp","authorization_reference":"a","amount_minor_units":1,"currency_code":"USD","captured":true}}`,
	} {
		rec := rig.do("POST", "/v1/order-activations", tok, fmt.Sprintf("k-f%d", i), body)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "INVALID_JSON" {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
}
