package credential

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
)

// Issue #230 deployment gate: the credential-store readiness check against a
// fake Vault. Synthetic values only.

const (
	rdToken      = "synthetic-readiness-token"
	rdPath       = "zoikonex/connectors/synthetic-conn"
	rdDataPath   = "zoikonex/data/connectors/synthetic-conn"
	rdMetaPath   = "zoikonex/metadata/connectors/synthetic-conn"
	canarySecret = "CANARY-SECRET-VALUE-7f3a"
)

// fakeVault answers lookup-self, capabilities-self and metadata, and records
// every path asked for. Its data endpoint serves a canary: the checker must
// never request it.
type fakeVault struct {
	mu        sync.Mutex
	paths     []string
	tokenCode int
	ttl       int64
	capsCode  int
	caps      []string
	capsKey   string // key the capabilities answer uses; default the path
	metaCode  int
	meta      string
}

func newFakeVault() *fakeVault {
	return &fakeVault{
		tokenCode: 200, ttl: 3600,
		capsCode: 200, caps: []string{"read", "list"},
		metaCode: 200, meta: `{"data":{"current_version":2,"versions":{"1":{"deletion_time":"","destroyed":false},"2":{"deletion_time":"","destroyed":false}}}}`,
	}
}

func (f *fakeVault) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.paths = append(f.paths, r.Method+" "+r.URL.Path)
	f.mu.Unlock()
	if r.Header.Get("X-Vault-Token") != rdToken {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/v1/auth/token/lookup-self":
		w.WriteHeader(f.tokenCode)
		_, _ = fmt.Fprintf(w, `{"data":{"ttl":%d,"renewable":true}}`, f.ttl)
	case "/v1/sys/capabilities-self":
		var body struct {
			Paths []string `json:"paths"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(f.capsCode)
		key := f.capsKey
		if key == "" && len(body.Paths) == 1 {
			key = body.Paths[0]
		}
		out, _ := json.Marshal(map[string]any{key: f.caps, "capabilities": f.caps})
		_, _ = w.Write(out)
	case "/v1/" + rdMetaPath:
		w.WriteHeader(f.metaCode)
		_, _ = io.WriteString(w, f.meta)
	case "/v1/" + rdDataPath:
		_, _ = fmt.Fprintf(w, `{"data":{"data":{"password":%q}}}`, canarySecret)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeVault) requested() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.paths...)
}

func checkWith(t *testing.T, fv *fakeVault, path string) domcred.StoreReadiness {
	t.Helper()
	srv := httptest.NewServer(fv)
	t.Cleanup(srv.Close)
	c := NewReadinessChecker(srv.URL, rdToken, srv.Client())
	got := c.CheckReadiness(t.Context(), path)
	for _, p := range fv.requested() {
		if strings.Contains(p, "/data/") && !strings.HasSuffix(p, "capabilities-self") {
			t.Errorf("the checker requested secret data: %s", p)
		}
	}
	out, _ := json.Marshal(got)
	for _, leak := range []string{canarySecret, rdToken, rdPath, rdDataPath} {
		if strings.Contains(string(out), leak) {
			t.Errorf("readiness answer carries %q: %s", leak, out)
		}
	}
	return got
}

func want(t *testing.T, got domcred.StoreReadiness, token, perm, secret string) {
	t.Helper()
	show := func(c domcred.StoreCheck) string {
		if c.Reason == "" {
			return c.Status
		}
		return c.Status + ":" + c.Reason
	}
	g := []string{show(got.Token), show(got.Permission), show(got.Secret)}
	w := []string{token, perm, secret}
	for i := range g {
		if g[i] != w[i] {
			t.Fatalf("readiness = %v; want %v", g, w)
		}
	}
}

func TestReadinessAllChecksPass(t *testing.T) {
	got := checkWith(t, newFakeVault(), rdPath)
	want(t, got, "OK", "OK", "OK")
	if !got.Ready() || got.Backend != domcred.BackendVault {
		t.Errorf("ready=%v backend=%q", got.Ready(), got.Backend)
	}
}

func TestReadinessTokenFailures(t *testing.T) {
	nc := "NOT_CHECKED:" + domcred.ReasonTokenFailed
	cases := []struct {
		name  string
		setup func(*fakeVault)
		token string
	}{
		{"token rejected", func(f *fakeVault) { f.tokenCode = 403 }, "FAILED:TOKEN_REJECTED"},
		{"vault sealed", func(f *fakeVault) { f.tokenCode = 503 }, "FAILED:VAULT_SEALED"},
		{"vault error", func(f *fakeVault) { f.tokenCode = 500 }, "FAILED:VAULT_ERROR"},
		{"token about to expire", func(f *fakeVault) { f.ttl = int64((MinTokenTTL - time.Minute).Seconds()) }, "FAILED:TOKEN_EXPIRING"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fv := newFakeVault()
			tc.setup(fv)
			got := checkWith(t, fv, rdPath)
			want(t, got, tc.token, nc, nc)
			if got.Ready() {
				t.Error("ready with a failed token")
			}
			for _, p := range fv.requested() {
				if !strings.HasSuffix(p, "lookup-self") {
					t.Errorf("checked %s after the token failed", p)
				}
			}
		})
	}
}

func TestReadinessTokenWithoutExpiryPasses(t *testing.T) {
	fv := newFakeVault()
	fv.ttl = 0
	want(t, checkWith(t, fv, rdPath), "OK", "OK", "OK")
}

func TestReadinessVaultUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.URL
	srv.Close()
	got := NewReadinessChecker(addr, rdToken, nil).CheckReadiness(t.Context(), rdPath)
	if got.Token.Reason != domcred.ReasonVaultUnreachable || got.Ready() {
		t.Fatalf("readiness = %+v", got)
	}
}

func TestReadinessPermissionFailures(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*fakeVault)
		perm  string
	}{
		{"no read capability", func(f *fakeVault) { f.caps = []string{"list"} }, "FAILED:READ_NOT_PERMITTED"},
		{"explicit deny", func(f *fakeVault) { f.caps = []string{"read", "deny"} }, "FAILED:READ_NOT_PERMITTED"},
		{"capabilities-self denied", func(f *fakeVault) { f.capsCode = 403 }, "FAILED:CAPABILITY_CHECK_DENIED"},
		{"unparsable answer", func(f *fakeVault) { f.capsKey = "other"; f.caps = nil }, "OK"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fv := newFakeVault()
			tc.setup(fv)
			got := checkWith(t, fv, rdPath)
			if tc.name == "unparsable answer" {
				// The fake also answers under "capabilities"; with caps nil that
				// is an empty list, which grants nothing.
				want(t, got, "OK", "FAILED:READ_NOT_PERMITTED", "OK")
				return
			}
			want(t, got, "OK", tc.perm, "OK")
		})
	}
}

func TestReadinessRootCapabilityPasses(t *testing.T) {
	fv := newFakeVault()
	fv.caps = []string{"root"}
	want(t, checkWith(t, fv, rdPath), "OK", "OK", "OK")
}

func TestReadinessSecretFailures(t *testing.T) {
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	meta := func(cur int, deletion string, destroyed bool) string {
		return fmt.Sprintf(`{"data":{"current_version":%d,"versions":{"%d":{"deletion_time":%q,"destroyed":%v}}}}`, cur, cur, deletion, destroyed)
	}
	cases := []struct {
		name   string
		setup  func(*fakeVault)
		secret string
	}{
		{"not found", func(f *fakeVault) { f.metaCode = 404 }, "FAILED:SECRET_NOT_FOUND"},
		{"metadata not permitted", func(f *fakeVault) { f.metaCode = 403 }, "FAILED:METADATA_NOT_PERMITTED"},
		{"current version deleted", func(f *fakeVault) { f.meta = meta(3, past, false) }, "FAILED:SECRET_DELETED"},
		{"current version destroyed", func(f *fakeVault) { f.meta = meta(3, "", true) }, "FAILED:SECRET_DESTROYED"},
		{"no current version", func(f *fakeVault) { f.meta = `{"data":{"current_version":0,"versions":{}}}` }, "FAILED:SECRET_NOT_FOUND"},
		{"current version missing from versions", func(f *fakeVault) { f.meta = `{"data":{"current_version":4,"versions":{"1":{}}}}` }, "FAILED:SECRET_NOT_FOUND"},
		{"garbled answer", func(f *fakeVault) { f.meta = `{not json` }, "FAILED:VAULT_ERROR"},
		{"deletion scheduled in the future", func(f *fakeVault) { f.meta = meta(2, future, false) }, "OK"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fv := newFakeVault()
			tc.setup(fv)
			want(t, checkWith(t, fv, rdPath), "OK", "OK", tc.secret)
		})
	}
}

func TestReadinessPathFailures(t *testing.T) {
	nc := domcred.ReasonNoPath
	got := checkWith(t, newFakeVault(), "")
	want(t, got, "OK", "FAILED:"+nc, "FAILED:"+nc)
	for _, bad := range []string{"no-mount-separator", "zoikonex/../sys/policy", "/zoikonex/"} {
		got = checkWith(t, newFakeVault(), bad)
		want(t, got, "OK", "FAILED:"+domcred.ReasonInvalidPath, "FAILED:"+domcred.ReasonInvalidPath)
	}
}

// The checker's data and metadata paths are the ones Resolve reads.
func TestReadinessPathsMatchTheResolver(t *testing.T) {
	data, meta, ok := kvPaths(" /" + rdPath + " ")
	if !ok || data != rdDataPath || meta != rdMetaPath {
		t.Fatalf("kvPaths = %q, %q, %v", data, meta, ok)
	}
}

func TestReadinessCheckerNeedsVault(t *testing.T) {
	if NewReadinessChecker("", rdToken, nil) != nil || NewReadinessChecker("http://vault:8200", "", nil) != nil {
		t.Fatal("a checker was built without Vault configured")
	}
	if domcred.DevReadiness().Ready() {
		t.Fatal("the development backend must never read as ready")
	}
}
