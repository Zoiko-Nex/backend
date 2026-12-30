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

	"zoikonex/finance-fabric-ledger/internal/config"
	"zoikonex/finance-fabric-ledger/internal/domain/journal"
	journalUC "zoikonex/finance-fabric-ledger/internal/usecase/journal"
)

type periodUC struct {
	journalUC.JournalUsecase
	tenant string
}

func (u *periodUC) PeriodClosed(_ context.Context, tenant, period string) (bool, error) {
	if !journal.ValidPeriod(period) {
		return false, journal.ErrPeriodInvalid
	}
	u.tenant = tenant
	return period == "2026-06", nil
}

func (u *periodUC) ChangePeriod(_ context.Context, c journal.PeriodChange) (*journal.PeriodChange, error) {
	u.tenant = c.TenantID
	return &c, c.Check(time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC))
}

func TestPeriodRoutes(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	verifier, err := NewJWTVerifier("")
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	uc := &periodUC{}
	srv := NewHTTPServer(config.Config{}, quiet, NewHTTPHandler(quiet, uc), verifier, http.NotFoundHandler()).server.Handler
	const asked, own = "10000000-0000-0000-0000-000000000001", "90000000-0000-0000-0000-000000000009"
	const check, june = "/v1/closed-period-checks", "/v1/accounting-periods/2026-06/close"
	for name, c := range map[string]struct {
		path, body, identity, role string
		platform                   bool
		header                     string
		want                       int
		contains, saw              string
	}{
		"closed":              {check, `{"period":"2026-06"}`, "Machine", ScopePeriodCheck, true, asked, 200, `{"closed":true}`, asked},
		"open":                {check, `{"period":"2026-07"}`, "Machine", ScopePeriodCheck, true, asked, 200, `{"closed":false}`, asked},
		"not a month":         {check, `{"period":"2026-6"}`, "Machine", ScopePeriodCheck, true, asked, 400, "INVALID_INPUT", ""},
		"no tenant":           {check, `{"period":"2026-06"}`, "Machine", ScopePeriodCheck, true, "", 400, "INVALID_INPUT", ""},
		"a tenant's machine":  {check, `{"period":"2026-06"}`, "Machine", ScopePeriodCheck, false, asked, 403, "FORBIDDEN", ""},
		"another scope":       {check, `{"period":"2026-06"}`, "Machine", "finance:read", true, asked, 403, "FORBIDDEN", ""},
		"admin closes":        {june, `{"reason":"done"}`, "Human", "role_tenant_admin", false, asked, 200, `"closed":true`, own},
		"finance staff close": {june, `{"reason":"done"}`, "Human", "finance:write", false, "", 403, "finance:period:manage", ""},
		"a machine closes":    {june, `{"reason":"done"}`, "Machine", "finance:period:manage", false, "", 403, "PERSON_REQUIRED", ""},
		"no reason":           {june, `{}`, "Human", "finance:period:manage", false, "", 409, "CONFLICT", own},
		"month not over":      {"/v1/accounting-periods/2026-07/close", `{"reason":"x"}`, "Human", "finance:period:manage", false, "", 409, "CONFLICT", own},
	} {
		uc.tenant = ""
		tok, err := verifier.SignToken(JWTClaims{Sub: "u", TenantID: own, IdentityType: c.identity, PlatformTenant: c.platform,
			Roles: []string{c.role}, Iat: time.Now().Unix(), Exp: time.Now().Add(time.Minute).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, c.path, strings.NewReader(c.body))
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("X-Tenant-ID", c.header)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		if rec.Code != c.want || !strings.Contains(rec.Body.String(), c.contains) || uc.tenant != c.saw {
			t.Errorf("%s: %d %s, tenant %q", name, rec.Code, rec.Body.String(), uc.tenant)
		}
	}
}
