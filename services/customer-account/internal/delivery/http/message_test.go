package http

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	dom "zoikonex/customer-account/internal/domain/message"
	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/repository/postgres"
	messageUC "zoikonex/customer-account/internal/usecase/message"
)

// messageStub keeps one saved row in memory and stands in for the ledger, the
// outbox and the transaction.
type messageStub struct {
	dom.Repository
	saved *dom.Settings
}

func (s *messageStub) Settings(context.Context, string, string, bool) (*dom.Settings, error) {
	return nil, nil
}
func (s *messageStub) SaveSettings(_ context.Context, in *dom.Settings) error {
	s.saved = in
	return nil
}
func (*messageStub) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}
func (*messageStub) Append(context.Context, *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	return &evidenceclient.AppendResponse{EvidenceID: "e"}, nil
}
func (*messageStub) Verify(context.Context, string) (*evidenceclient.VerifyResponse, error) {
	return nil, nil
}
func (*messageStub) Create(context.Context, *outbox.Outbox) error             { return nil }
func (*messageStub) GetPending(context.Context, int) ([]outbox.Outbox, error) { return nil, nil }
func (*messageStub) MarkProcessed(context.Context, string) error              { return nil }

func TestUnitMessageRoutesNeedTheRightPerson(t *testing.T) {
	own, other := uuid.NewString(), uuid.NewString()
	body := `{"brand_id":"` + uuid.NewString() + `","sender_name":"Brand","reply_address":"a@b.test","locale":"en-US","second_person_required":true,"reason":"r"}`
	for name, c := range map[string]struct {
		claims JWTClaims
		tenant string
		want   int
		saved  string
	}{
		"tenant admin":                      {JWTClaims{Roles: []string{"role_tenant_admin"}}, "", 200, own},
		"tenant admin cannot name another":  {JWTClaims{Roles: []string{"role_tenant_admin"}}, other, 200, own},
		"writer cannot change the settings": {JWTClaims{Roles: []string{ScopeMessageWrite, ScopeMessageApprove}}, "", 403, ""},
		"super admin for a tenant":          {JWTClaims{Roles: []string{"role_platform_admin"}, PlatformTenant: true}, other, 200, other},
		"the role name alone is not enough": {JWTClaims{Roles: []string{"role_platform_admin"}}, other, 200, own},
		"super admin, bad tenant":           {JWTClaims{Roles: []string{"role_platform_admin"}, PlatformTenant: true}, "x", 400, ""},
		"a machine decides nothing":         {JWTClaims{Roles: []string{ScopeMessageSettings}, IdentityType: "Machine"}, "", 403, ""},
	} {
		stub := &messageStub{}
		h := &HTTPHandler{logger: slog.New(slog.DiscardHandler)}
		h.SetMessages(messageUC.New(messageUC.Deps{Repo: stub, Evidence: stub, Outbox: stub, Tx: stub}))
		mux := http.NewServeMux()
		h.messageRoutes(func(pattern, scope string, next http.Handler) {
			mux.Handle(pattern, actForTenant(h.logger)(RequireScope(scope)(RequireTenantID(next))))
		})
		r := httptest.NewRequest(http.MethodPost, "/v1/message-settings", strings.NewReader(body))
		r.Header.Set("X-Tenant-ID", c.tenant)
		c.claims.Email = "p@b.test"
		ctx := context.WithValue(r.Context(), claimsKey, &c.claims)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r.WithContext(context.WithValue(ctx, postgres.TenantIDKey, own)))
		saved := ""
		if stub.saved != nil {
			saved = stub.saved.TenantID
		}
		if w.Code != c.want || saved != c.saved {
			t.Errorf("%s: %d for tenant %q, want %d %q: %s", name, w.Code, saved, c.want, c.saved, w.Body)
		}
	}
}

// The facts are what dunning's TestNoticeBodyAndAnswer sends.
func TestRequestBodyFromDunning(t *testing.T) {
	var f dom.Facts
	if err := json.Unmarshal([]byte(`{"amount_due_minor_units":2200,"currency_code":"USD","invoice_number":"INV-1","suspend_on":"2027-01-08"}`), &f); err != nil {
		t.Fatal(err)
	}
	k, err := dom.KindOf("PAYMENT_WARNING")
	if err != nil {
		t.Fatal(err)
	}
	if v, err := f.Values(k, "en-US", "Brand"); err != nil || v["amount_due"] != "USD 22.00" || v["suspend_on"] != "January 8, 2027" {
		t.Fatalf("%v %v", v, err)
	}
}
