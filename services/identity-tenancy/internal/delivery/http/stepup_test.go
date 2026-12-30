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
	"time"

	"github.com/zoiko/zoikonex/packages/platform/stepup"
	"zoikonex/identity-tenancy/internal/config"
	"zoikonex/identity-tenancy/internal/domain/mfa"
	mfaUC "zoikonex/identity-tenancy/internal/usecase/mfa"
)

type stepUpUC struct{ mfaUC.Usecase }

func (stepUpUC) StepUp(_ context.Context, _, _, _, code string) error {
	switch code {
	case "111111":
		return nil
	case "none":
		return mfa.ErrNotEnrolled
	}
	return mfa.ErrInvalidCode
}

func TestStepUp(t *testing.T) {
	jm, err := NewJWTManager()
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := NewHTTPServer(config.Config{}, quiet, &HTTPHandler{logger: quiet, jwtManager: jm, mfaUC: stepUpUC{}}, jm, http.NotFoundHandler()).server.Handler
	ask := func(session JWTClaims, body string) *httptest.ResponseRecorder {
		session.Exp = time.Now().Add(time.Minute).Unix()
		tok, err := jm.SignToken(session)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/v1/me/step-up", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		return rec
	}
	me := JWTClaims{Sub: "me", IdentityType: "Human", TenantID: "ten", Roles: []string{"role_tenant_admin"}}
	for name, c := range map[string]struct {
		who  JWTClaims
		body string
		want int
	}{
		"right code":   {me, `{"code":"111111","purpose":"billing.write-off"}`, 200},
		"wrong code":   {me, `{"code":"222222","purpose":"billing.write-off"}`, 403},
		"no factor":    {me, `{"code":"none","purpose":"billing.write-off"}`, 409},
		"other action": {me, `{"code":"111111","purpose":"anything"}`, 400},
		"a machine":    {JWTClaims{Sub: "svc", IdentityType: "Machine"}, `{"code":"111111","purpose":"billing.write-off"}`, 403},
	} {
		if rec := ask(c.who, c.body); rec.Code != c.want {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	var a struct {
		Token string `json:"step_up_token"`
	}
	_ = json.Unmarshal(ask(me, `{"code":"111111","purpose":"billing.write-off"}`).Body.Bytes(), &a)
	c, err := jm.VerifyToken(a.Token)
	if err != nil {
		t.Fatal(err)
	}
	if c.StepUpSub != "me" || c.Aud != stepup.Audience(stepup.WriteOff) || c.Exp-c.Iat != 300 {
		t.Fatalf("%+v", c)
	}
	if c.Sub != "" || c.TenantID != "" || len(c.Roles) != 0 || c.PlatformTenant {
		t.Fatalf("the token could be used to sign in: %+v", c)
	}
}
