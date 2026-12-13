package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// created_by / updated_by come from the verified token's subject, never the
// request body; a token without a subject is refused.
func TestActorComesFromTokenSubject(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	verifier, err := NewJWTVerifier("")
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	var seen string
	h := AuthMiddleware(verifier)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = actorOf(r)
		w.WriteHeader(http.StatusNoContent)
	}))

	for _, c := range []struct {
		sub  string
		want int
	}{{"user-42", http.StatusNoContent}, {"", http.StatusUnauthorized}, {"  ", http.StatusUnauthorized}} {
		seen = ""
		tok, err := verifier.SignToken(JWTClaims{
			Sub: c.sub, TenantID: "10000000-0000-0000-0000-000000000001",
			BrandID: "20000000-0000-0000-0000-000000000001",
			Iat:     time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix(),
		})
		if err != nil {
			t.Fatalf("sign: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/x", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("sub %q: status %d, want %d", c.sub, rec.Code, c.want)
		}
		if c.want == http.StatusNoContent && seen != c.sub {
			t.Errorf("actorOf = %q, want %q", seen, c.sub)
		}
	}
}

// ADR-008: a settlement run is approved by a person. A Machine token is
// refused before the usecase runs (runUC is nil here and must not be reached).
func TestApproveRunRefusesMachineIdentity(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	verifier, err := NewJWTVerifier("")
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	h := AuthMiddleware(verifier)(http.HandlerFunc((&HTTPHandler{}).ApproveRun))
	tok, err := verifier.SignToken(JWTClaims{
		Sub: "svc-batch", IdentityType: "Machine",
		TenantID: "10000000-0000-0000-0000-000000000001", BrandID: "20000000-0000-0000-0000-000000000001",
		Iat: time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/settlement-runs/r1/approve", strings.NewReader(`{"approved_by":"someone-else"}`))
	req.SetPathValue("id", "r1")
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
}
