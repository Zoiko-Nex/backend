package http

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"zoikonex/customer-account/internal/repository/postgres"
	ticketUC "zoikonex/customer-account/internal/usecase/ticket"
)

func TestUnitTicketRoutesNeedTheRightPerson(t *testing.T) {
	id := "/v1/trouble-tickets/" + uuid.NewString()
	for name, c := range map[string]struct {
		method, path, body string
		claims             JWTClaims
		want               int
	}{
		"reader cannot open":        {"POST", "/v1/trouble-tickets", `{}`, JWTClaims{Roles: []string{ScopeTicketRead}}, 403},
		"reader cannot change":      {"PATCH", id, `{}`, JWTClaims{Roles: []string{ScopeTicketRead}}, 403},
		"no key":                    {"POST", id + "/entries", `{"kind":"NOTE","body":"x"}`, JWTClaims{Roles: []string{ScopeTicketWrite}}, 400},
		"writer cannot give away":   {"PATCH", id, `{"action":"ASSIGN","assignee":"a@b.test"}`, JWTClaims{Roles: []string{ScopeTicketWrite}}, 403},
		"writer cannot set targets": {"POST", "/v1/trouble-ticket-settings", `{}`, JWTClaims{Roles: []string{ScopeTicketWrite}}, 403},
		"a machine writes nothing":  {"POST", "/v1/trouble-tickets", `{}`, JWTClaims{Roles: []string{ScopeTicketWrite}, IdentityType: "Machine"}, 403},
		"bad number":                {"GET", "/v1/trouble-tickets?ticket_number=abc", ``, JWTClaims{Roles: []string{ScopeTicketRead}}, 400},
		"bad customer":              {"GET", "/v1/trouble-tickets?customer_id=abc", ``, JWTClaims{Roles: []string{ScopeTicketRead}}, 400},
		"bad line":                  {"PATCH", id, `{"action":"LINK","line_id":"x"}`, JWTClaims{Roles: []string{ScopeTicketWrite}}, 400},
	} {
		h := &HTTPHandler{logger: slog.New(slog.DiscardHandler)}
		h.SetTickets(ticketUC.New(ticketUC.Deps{}))
		mux := http.NewServeMux()
		h.ticketRoutes(func(pattern, scope string, next http.Handler) {
			mux.Handle(pattern, RequireScope(scope)(RequireTenantID(next)))
		})
		r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		c.claims.Email = "p@b.test"
		ctx := context.WithValue(r.Context(), claimsKey, &c.claims)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r.WithContext(context.WithValue(ctx, postgres.TenantIDKey, uuid.NewString())))
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d: %s", name, w.Code, c.want, w.Body)
		}
	}
}
