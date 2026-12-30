package holders

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
)

func TestHolders(t *testing.T) {
	status := 200
	server := func(id string) *serviceclient.Client {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/token" {
				_, _ = w.Write([]byte(`{"access_token":"t","expires_in":600}`))
				return
			}
			body, _ := io.ReadAll(r.Body)
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"customer_ids":[%q]}`, id+" "+r.Method+" "+r.Header.Get("X-Tenant-ID")+r.URL.Path+" "+string(body))
		}))
		t.Cleanup(srv.Close)
		return serviceclient.New(serviceclient.Config{BaseURL: srv.URL, TokenURL: srv.URL + "/token", ClientID: "c", ClientSecret: "s"}, nil)
	}
	c := Client{Orders: server("orders"), Billing: server("billing")}
	for by, svc := range map[string]string{"SIM": "orders", "PHONE": "orders", "ORDER": "orders", "BILL": "billing"} {
		got, err := c.Holders(context.Background(), "ten", by, "1")
		if want := fmt.Sprintf(`%s POST ten/v1/holder-lookups {"by":%q,"value":"1"}`, svc, by); err != nil || len(got) != 1 || got[0] != want {
			t.Errorf("%s: %q, %v", by, got, err)
		}
	}
	status = 403
	if _, err := c.Holders(context.Background(), "ten", "SIM", "1"); err == nil {
		t.Error("a refusal was not an error")
	}
}
