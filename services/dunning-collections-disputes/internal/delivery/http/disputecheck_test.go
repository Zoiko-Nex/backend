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

	dom "zoikonex/dunning-collections-disputes/internal/domain/missedpayment"
	uc "zoikonex/dunning-collections-disputes/internal/usecase/missedpayment"
)

type disputeRepo struct {
	dom.Repository
	tenant string
}

func (r *disputeRepo) InDispute(_ context.Context, tenant, invoice string) (bool, error) {
	r.tenant = tenant
	return strings.HasPrefix(invoice, "3"), nil
}

func TestOpenDisputeCheck(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	verifier, err := NewJWTVerifier("")
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	repo := &disputeRepo{}
	srv := NewServer("", quiet, verifier, nil, nil, nil, nil, NewMissedPaymentHandler(quiet, uc.New(uc.Deps{Repo: repo})), http.NotFoundHandler()).srv.Handler
	const asked, own = "10000000-0000-0000-0000-000000000001", "90000000-0000-0000-0000-000000000009"
	disputed, clear := `{"invoice_id":"30000000-0000-0000-0000-000000000003"}`, `{"invoice_id":"40000000-0000-0000-0000-000000000004"}`
	for name, c := range map[string]struct {
		platform           bool
		role, tenant, body string
		want               int
		contains, saw      string
	}{
		"disputed":       {true, ScopeDisputeCheck, asked, disputed, 200, `{"open":true}`, asked},
		"not disputed":   {true, ScopeDisputeCheck, asked, clear, 200, `{"open":false}`, asked},
		"no tenant":      {true, ScopeDisputeCheck, "", clear, 400, "INVALID_INPUT", ""},
		"bad bill":       {true, ScopeDisputeCheck, asked, `{"invoice_id":"7"}`, 400, "INVALID_INPUT", ""},
		"tenant's own":   {false, ScopeDisputeCheck, asked, clear, 403, "FORBIDDEN", ""},
		"another scope":  {true, "dunning:read", asked, clear, 403, "FORBIDDEN", ""},
		"platform admin": {true, "role_platform_admin", asked, clear, 403, "FORBIDDEN", ""},
	} {
		repo.tenant = ""
		tok, err := verifier.SignToken(JWTClaims{Sub: "svc", TenantID: own, IdentityType: "Machine", PlatformTenant: c.platform,
			Roles: []string{c.role}, Iat: time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/v1/open-dispute-checks", strings.NewReader(c.body))
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("X-Tenant-ID", c.tenant)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		if rec.Code != c.want || !strings.Contains(rec.Body.String(), c.contains) || repo.tenant != c.saw {
			t.Errorf("%s: %d %s, asked for tenant %q", name, rec.Code, rec.Body.String(), repo.tenant)
		}
	}
}
