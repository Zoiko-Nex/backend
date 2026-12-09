package capability

import (
	"errors"
	"strings"
	"testing"
)

// The allow-list is the only thing standing between the invoke endpoint and an
// open, credentialled proxy. These are the cases that matter.
func TestValidatePathTemplate_RejectsEscapes(t *testing.T) {
	valid := []string{
		"/v1/tax/calculate",
		"/api/customers/{customer_id}/orders",
		"/",
	}
	for _, tpl := range valid {
		if err := ValidatePathTemplate(tpl); err != nil {
			t.Errorf("expected %q to be valid, got %v", tpl, err)
		}
	}

	invalid := []string{
		"",                            // empty
		"v1/tax/calculate",            // not rooted
		"//evil.example.com/steal",    // protocol-relative: changes host
		"/v1/../../admin",             // traversal
		"https://evil.example.com/x",  // absolute URL
		"/v1/x?redirect=://evil",      // embedded scheme
		"\\\\evil.example.com\\share", // backslashes normalise to slashes
	}
	for _, tpl := range invalid {
		if err := ValidatePathTemplate(tpl); err == nil {
			t.Errorf("expected %q to be rejected", tpl)
		}
	}
}

func TestResolvePath(t *testing.T) {
	op := &Operation{PathTemplate: "/v1/customers/{customer_id}/orders/{order_id}"}

	got, err := op.ResolvePath(map[string]string{"customer_id": "cus_123", "order_id": "ord-456"})
	if err != nil {
		t.Fatalf("ResolvePath: %v", err)
	}
	if got != "/v1/customers/cus_123/orders/ord-456" {
		t.Fatalf("unexpected path: %s", got)
	}
}

func TestResolvePath_RequiresEveryPlaceholder(t *testing.T) {
	op := &Operation{PathTemplate: "/v1/customers/{customer_id}"}
	_, err := op.ResolvePath(nil)
	if !errors.Is(err, ErrUnknownPlaceholder) {
		t.Fatalf("expected ErrUnknownPlaceholder, got %v", err)
	}
}

// A parameter is one path segment. Anything that could climb out of it, or
// append a query, or inject a second host, must be refused.
func TestResolvePath_RejectsHostileParams(t *testing.T) {
	op := &Operation{PathTemplate: "/v1/customers/{id}"}
	hostile := []string{
		"../../admin",
		"a/b",
		"a?x=1",
		"a#frag",
		"%2e%2e%2f",
		"a b",
		"",
		strings.Repeat("a", 200),
	}
	for _, v := range hostile {
		if _, err := op.ResolvePath(map[string]string{"id": v}); err == nil {
			t.Errorf("expected param %q to be rejected", v)
		}
	}
}

func TestValidate_RejectsCredentialHeaders(t *testing.T) {
	base := func() *Operation {
		return &Operation{
			OperationName: "calculate_tax",
			HTTPMethod:    "post",
			PathTemplate:  "/v1/tax/calculate",
		}
	}

	op := base()
	if err := op.Validate(); err != nil {
		t.Fatalf("expected a valid operation, got %v", err)
	}
	if op.HTTPMethod != "POST" {
		t.Errorf("expected the method to be upper-cased, got %s", op.HTTPMethod)
	}

	// Credentials belong in Vault, resolved per call — not in a row an operator
	// can read.
	for _, header := range []string{"Authorization", "authorization", "Cookie", "Proxy-Authorization"} {
		op := base()
		op.StaticHeaders = map[string]string{header: "Bearer sk_live_x"}
		if err := op.Validate(); err == nil {
			t.Errorf("expected static header %q to be rejected", header)
		}
	}
}

func TestValidate_RejectsBadMethod(t *testing.T) {
	op := &Operation{OperationName: "x", HTTPMethod: "TRACE", PathTemplate: "/x"}
	if err := op.Validate(); !errors.Is(err, ErrInvalidHTTPMethod) {
		t.Fatalf("expected ErrInvalidHTTPMethod, got %v", err)
	}
}

// v2.2 §11.1 puts production readiness approval after sandbox signoff, so
// SANDBOX_PASSED must not be enough to invoke with production credentials.
func TestIsInvocable_CertificationGate(t *testing.T) {
	cases := []struct {
		status    string
		required  bool
		wantError error
	}{
		{CertCertified, true, nil},
		{CertSandboxPassed, true, ErrNotCertified},
		{CertUncertified, true, ErrNotCertified},
		{CertRevoked, true, ErrOperationRevoked},
		{CertUncertified, false, nil},
		// Revocation holds even when the gate is off — that is the point of it.
		{CertRevoked, false, ErrOperationRevoked},
	}
	for _, tc := range cases {
		op := &Operation{CertificationStatus: tc.status}
		err := op.IsInvocable(tc.required)
		if tc.wantError == nil && err != nil {
			t.Errorf("status %s required=%v: expected success, got %v", tc.status, tc.required, err)
		}
		if tc.wantError != nil && !errors.Is(err, tc.wantError) {
			t.Errorf("status %s required=%v: expected %v, got %v", tc.status, tc.required, tc.wantError, err)
		}
	}
}

func TestCertify_TransitionRules(t *testing.T) {
	op := &Operation{CertificationStatus: CertUncertified}

	// Cannot skip the sandbox.
	if err := op.Certify(CertCertified, "ops@zoiko"); err == nil {
		t.Fatal("expected certifying straight from UNCERTIFIED to be refused")
	}

	if err := op.Certify(CertSandboxPassed, "ops@zoiko"); err != nil {
		t.Fatalf("sandbox pass rejected: %v", err)
	}
	if err := op.Certify(CertCertified, "cto@zoiko"); err != nil {
		t.Fatalf("certification rejected after sandbox: %v", err)
	}
	if op.CertifiedAt == nil {
		t.Error("CertifiedAt was not stamped")
	}
	if op.CertifiedBy != "cto@zoiko" {
		t.Errorf("expected the actor to be recorded, got %q", op.CertifiedBy)
	}

	// Revocation is always available.
	if err := op.Certify(CertRevoked, "secops@zoiko"); err != nil {
		t.Fatalf("revocation refused: %v", err)
	}
	if err := op.Certify("NONSENSE", "x"); err == nil {
		t.Fatal("expected an unknown status to be refused")
	}
}

// A completion deadline is the provider's stated time, so the only values
// accepted are a positive number of seconds or none at all.
func TestSetCompletionDeadline(t *testing.T) {
	seconds := func(n int) *int { return &n }
	op := &Operation{}
	for _, bad := range []*int{seconds(0), seconds(-1)} {
		if err := op.SetCompletionDeadline(bad); !errors.Is(err, ErrInvalidDeadline) {
			t.Errorf("deadline %d accepted: %v", *bad, err)
		}
	}
	if op.CompletionDeadlineSeconds != nil {
		t.Fatal("a refused deadline was recorded")
	}
	if err := op.SetCompletionDeadline(seconds(600)); err != nil || *op.CompletionDeadlineSeconds != 600 {
		t.Fatalf("600 s not recorded: %v", err)
	}
	if err := op.SetCompletionDeadline(nil); err != nil || op.CompletionDeadlineSeconds != nil {
		t.Fatalf("clearing failed: %v", err)
	}
}
