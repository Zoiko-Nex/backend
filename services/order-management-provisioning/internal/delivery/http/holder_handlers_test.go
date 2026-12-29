package http

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHolderLookupIsForThePlatformService(t *testing.T) {
	const tenant = "11111111-1111-4111-8111-111111111111"
	svc := JWTClaims{PlatformTenant: true, IdentityType: "Machine", Roles: []string{ScopeHolderLookup}}
	wild, person, outside := svc, svc, svc
	wild.Roles = []string{"*"}
	person.IdentityType = "Human"
	outside.PlatformTenant = false
	for name, c := range map[string]struct {
		who    JWTClaims
		tenant string
		want   int
	}{
		"the service":            {svc, tenant, 200},
		"no tenant":              {svc, "", 400},
		"a wildcard":             {wild, tenant, 403},
		"a person":               {person, tenant, 403},
		"a tenant's own machine": {outside, tenant, 403},
	} {
		h := &HTTPHandler{provUC: &stubProvUC{}}
		r := httptest.NewRequest("POST", "/v1/holder-lookups", strings.NewReader(`{"by":"SIM","value":"1"}`))
		r.Header.Set("X-Tenant-ID", c.tenant)
		w := httptest.NewRecorder()
		requirePlatformService(ScopeHolderLookup, h.LookupHolder).ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), claimsKey, &c.who)))
		if w.Code != c.want {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}
