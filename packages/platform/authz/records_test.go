package authz

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequireRecords(t *testing.T) {
	for _, c := range []struct {
		name string
		by   Reader
		want int
	}{
		{"support staff", Reader{IdentityType: "Human", Roles: []string{"billing:read", "customer:record:read"}}, 403},
		{"may open one page without the customer", Reader{IdentityType: "Human", Roles: []string{"customer:record:without-check"}}, 403},
		{"back office", Reader{IdentityType: "Human", Roles: []string{"billing:read", RecordWork}}, 200},
		{"tenant admin", Reader{IdentityType: "Human", Roles: []string{"role_tenant_admin"}}, 200},
		{"unknown kind of identity", Reader{Roles: []string{"billing:*"}}, 403},
		{"service", Reader{IdentityType: "Machine", Roles: []string{"order"}}, 200},
	} {
		var log bytes.Buffer
		h := RequireRecords(slog.New(slog.NewTextHandler(&log, nil)), func(*http.Request) Reader { return c.by },
			func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })(
			http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/invoices", nil))
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.want)
		}
		if logged := strings.Contains(log.String(), "customer.records.viewed"); logged == (c.by.IdentityType == "Machine") {
			t.Errorf("%s: logged %v", c.name, logged)
		}
	}
}
