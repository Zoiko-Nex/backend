package http

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	uc "zoikonex/dunning-collections-disputes/internal/usecase/missedpayment"
)

// The routes refuse before any storage is touched: the usecase here has none.
func TestMissedPaymentRouteGuards(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	verifier, err := NewJWTVerifier("")
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	const id = "20000000-0000-0000-0000-000000000002"
	srv := NewServer("", quiet, verifier, nil, nil, nil, nil, NewMissedPaymentHandler(quiet, uc.New(uc.Deps{})), http.NotFoundHandler()).srv.Handler
	settings := func(extra string) string {
		return `{"brand_id":"` + id + `","timezone":"America/New_York","reason":"x"` + extra + `}`
	}
	for name, c := range map[string]struct {
		path, body, identity, role string
		want                       int
		code                       string
	}{
		"a reader":            {"/v1/missed-payment-settings", settings(""), "Human", "dunning:read", 403, "UNAUTHORIZED"},
		"a machine starts":    {"/v1/missed-payment-steps/" + id + "/start", ``, "Machine", "dunning:write", 403, "PERSON_REQUIRED"},
		"a machine sets":      {"/v1/missed-payment-settings", settings(""), "Machine", "dunning:write", 403, "PERSON_REQUIRED"},
		"on, not configured":  {"/v1/missed-payment-settings", settings(`,"enabled":true`), "Human", "dunning:write", 503, "NOT_CONFIGURED"},
		"cancel before":       {"/v1/missed-payment-settings", settings(`,"cancel_day":5`), "Human", "dunning:write", 400, "INVALID_INPUT"},
		"unknown field":       {"/v1/missed-payment-settings", settings(`,"grace":5`), "Human", "dunning:write", 400, "INVALID_INPUT"},
		"unknown timezone":    {"/v1/missed-payment-settings", `{"brand_id":"` + id + `","timezone":"Mars","reason":"x"}`, "Human", "dunning:write", 400, "INVALID_INPUT"},
		"bad step id":         {"/v1/missed-payment-steps/7/start", ``, "Human", "dunning:write", 400, "INVALID_INPUT"},
		"no carrier answer":   {"/v1/missed-payment-steps/" + id + "/finish", `{}`, "Human", "dunning:write", 400, "INVALID_INPUT"},
		"released, no reason": {"/v1/missed-payment-steps/" + id + "/release", `{}`, "Human", "dunning:write", 400, "INVALID_INPUT"},
	} {
		tok, err := verifier.SignToken(JWTClaims{Sub: "u", TenantID: id, IdentityType: c.identity, Roles: []string{c.role},
			Iat: time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, c.path, strings.NewReader(c.body))
		r.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		if rec.Code != c.want || !strings.Contains(rec.Body.String(), c.code) {
			t.Errorf("%s: %d %s, want %d %s", name, rec.Code, rec.Body.String(), c.want, c.code)
		}
	}
}
