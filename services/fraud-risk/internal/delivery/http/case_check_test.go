package http

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/fraud-risk/internal/config"
	fraudcaseUC "zoikonex/fraud-risk/internal/usecase/fraudcase"
)

// openCases answers the one question this route asks.
type openCases struct {
	fraudcaseUC.FraudCaseUsecase
	tenant string
}

func (o *openCases) HasOpenCase(_ context.Context, tenant, account, _ string) (bool, error) {
	o.tenant = tenant
	return strings.HasPrefix(account, "3"), nil
}

func TestOpenCaseCheck(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	verifier, err := NewJWTVerifier("")
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	const asked, platform = "10000000-0000-0000-0000-000000000001", "90000000-0000-0000-0000-000000000009"
	cases := &openCases{}
	srv := NewHTTPServer(config.Config{}, quiet, NewHTTPHandler(quiet, cases, nil, nil), verifier, http.NotFoundHandler()).server.Handler
	body := func(account string) string {
		return `{"account_id":"` + account + `","customer_id":"40000000-0000-0000-0000-000000000004"}`
	}
	for name, c := range map[string]struct {
		platform            bool
		role, tenant, body  string
		want                int
		contains, sawTenant string
	}{
		"open case":     {true, ScopeCaseCheck, asked, body("30000000-0000-0000-0000-000000000003"), 200, `{"held":true}`, asked},
		"none":          {true, ScopeCaseCheck, asked, body("50000000-0000-0000-0000-000000000005"), 200, `{"held":false}`, asked},
		"no tenant":     {true, ScopeCaseCheck, "", body(asked), 400, "INVALID_INPUT", ""},
		"bad account":   {true, ScopeCaseCheck, asked, body("7"), 400, "INVALID_INPUT", ""},
		"tenant's own":  {false, ScopeCaseCheck, asked, body(asked), 403, "FORBIDDEN", ""},
		"platform role": {true, "role_platform_admin", asked, body(asked), 403, "FORBIDDEN", ""},
	} {
		cases.tenant = ""
		tok, err := verifier.SignToken(JWTClaims{Sub: "svc", TenantID: platform, IdentityType: "Machine", PlatformTenant: c.platform,
			Roles: []string{c.role}, Iat: time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/v1/open-case-checks", strings.NewReader(c.body))
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("X-Tenant-ID", c.tenant)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		if rec.Code != c.want || !strings.Contains(rec.Body.String(), c.contains) || cases.tenant != c.sawTenant {
			t.Errorf("%s: %d %s, asked for tenant %q", name, rec.Code, rec.Body.String(), cases.tenant)
		}
	}
}
