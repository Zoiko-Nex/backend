package http

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"zoikonex/request-forms/internal/config"
)

func devVerifier(t *testing.T) *JWTVerifier {
	t.Helper()
	t.Setenv("ALLOW_DEV_JWT", "true")
	t.Setenv("JWT_EXPECTED_ISSUER", "")
	t.Setenv("JWT_EXPECTED_AUDIENCE", "")
	v, err := NewJWTVerifier("")
	if err != nil {
		t.Fatalf("dev verifier: %v", err)
	}
	return v
}

func tokenWithRoles(t *testing.T, v *JWTVerifier, roles ...string) string {
	t.Helper()
	now := time.Now().Unix()
	tok, err := v.SignToken(JWTClaims{Sub: "user-1", TenantID: "tn-1", Iat: now, Nbf: now, Exp: now + 300, Roles: roles})
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return tok
}

func TestRequireFormsReader(t *testing.T) {
	v := devVerifier(t)
	guarded := RequireFormsReader(v)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot) // reached the handler
	}))

	cases := []struct {
		name string
		auth string
		want int
	}{
		{"no token", "", http.StatusUnauthorized},
		{"garbage token", "Bearer not-a-jwt", http.StatusUnauthorized},
		{"no roles", "Bearer " + tokenWithRoles(t, v), http.StatusForbidden},
		{"tenant admin is not enough", "Bearer " + tokenWithRoles(t, v, "role_tenant_admin", "Tenant Admin"), http.StatusForbidden},
		{"unrelated platform scope", "Bearer " + tokenWithRoles(t, v, "platform:admin:read"), http.StatusForbidden},
		{"platform admin", "Bearer " + tokenWithRoles(t, v, "role_platform_admin"), http.StatusTeapot},
		{"forms read scope", "Bearer " + tokenWithRoles(t, v, "platform:forms:read"), http.StatusTeapot},
		{"platform wildcard", "Bearer " + tokenWithRoles(t, v, "platform:*"), http.StatusTeapot},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/v1/careers", nil)
			if tc.auth != "" {
				r.Header.Set("Authorization", tc.auth)
			}
			w := httptest.NewRecorder()
			guarded.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("expected %d, got %d: %s", tc.want, w.Code, w.Body.String())
			}
		})
	}
}

// Every read route must sit behind the guard. The handler has no usecases, so
// a route that skipped the guard would panic or answer 2xx/5xx instead of 401.
func TestEveryReadRouteNeedsAToken(t *testing.T) {
	v := devVerifier(t)
	srv := NewHTTPServer(config.Config{HTTPAddr: ":0", AllowedOrigins: []string{"http://localhost:3000"}},
		slog.New(slog.NewTextHandler(io.Discard, nil)), &HTTPHandler{}, http.NotFoundHandler(), v)

	id := "00000000-0000-0000-0000-000000000001"
	for _, path := range []string{
		"/v1/demo-requests", "/v1/demo-requests/" + id,
		"/v1/press-media", "/v1/press-media/" + id,
		"/v1/contact-us", "/v1/contact-us/" + id,
		"/v1/careers", "/v1/careers/" + id, "/v1/careers/" + id + "/resume",
		"/v1/terms-and-services", "/v1/terms-and-services/" + id,
	} {
		w := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without a token: expected 401, got %d", path, w.Code)
		}
	}
}
