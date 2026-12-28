package http

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/stepup"
)

func TestWriteOffNeedsAFreshConfirmation(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	t.Setenv("JWT_EXPECTED_AUDIENCE", "https://api.example.test")
	v, err := NewJWTVerifier("")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	sign := func(c JWTClaims) string {
		tok, err := v.SignToken(c)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	good := JWTClaims{Aud: stepup.Audience(stepup.WriteOff), StepUpSub: "me", Iat: now.Unix(), Exp: now.Add(time.Minute).Unix()}
	other, old, elsewhere := good, good, good
	other.StepUpSub = "someone"
	old.Exp = now.Add(-time.Minute).Unix()
	elsewhere.Aud = stepup.Audience("another.action")
	session := JWTClaims{Aud: "https://api.example.test", Sub: "me", Iat: now.Unix(), Exp: now.Add(time.Minute).Unix()}
	for name, c := range map[string]struct {
		token, identity string
		want            int
	}{
		"confirmed":                {sign(good), "Human", 204},
		"nothing sent":             {"", "Human", 403},
		"someone else's":           {sign(other), "Human", 403},
		"too old":                  {sign(old), "Human", 403},
		"for another action":       {sign(elsewhere), "Human", 403},
		"the session token itself": {sign(session), "Human", 403},
		"tampered":                 {sign(good) + "x", "Human", 403},
		"a machine goes on":        {"", "Machine", 204},
	} {
		h := requireStepUp(v, stepup.WriteOff)(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r = r.WithContext(withClaims(r.Context(), &JWTClaims{Sub: "me", IdentityType: c.identity}))
		r.Header.Set(stepup.Header, c.token)
		rec := httptest.NewRecorder()
		h(rec, r)
		if rec.Code != c.want {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	// It is not a sign-in.
	if _, err := v.VerifyToken(sign(good)); err == nil {
		t.Error("a confirmation was accepted as a session")
	}
}
