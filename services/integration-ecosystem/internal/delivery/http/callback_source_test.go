package http

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

// The source allowlist is only as good as the address it checks. A caller must
// not be able to claim MVNOC's address with a header.
func TestCallbackSourceAddress(t *testing.T) {
	cfg := CallbackConfig{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}}

	cases := []struct {
		name, remote, xff, want string
	}{
		{"direct caller, forged header ignored", "198.51.100.7:4000", "203.0.113.10", "198.51.100.7"},
		{"behind our proxy", "10.1.2.3:4000", "203.0.113.10", "203.0.113.10"},
		{"left-most entry is caller-controlled", "10.1.2.3:4000", "203.0.113.10, 198.51.100.7", "198.51.100.7"},
		{"chain of our proxies", "10.1.2.3:4000", "203.0.113.10, 10.9.9.9", "203.0.113.10"},
		{"IPv4-mapped IPv6", "[::ffff:198.51.100.7]:4000", "", "198.51.100.7"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/", nil)
			r.RemoteAddr = tc.remote
			if tc.xff != "" {
				r.Header.Set("X-Forwarded-For", tc.xff)
			}
			if got := cfg.sourceAddr(r).String(); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

// A proxy that adds its own X-Forwarded-For line, rather than appending to the
// caller's, must not leave the caller's line deciding the source.
func TestCallbackSourceAddressReadsEveryForwardedLine(t *testing.T) {
	cfg := CallbackConfig{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}}
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "10.1.2.3:4000"
	r.Header.Add("X-Forwarded-For", "203.0.113.10") // forged by the caller
	r.Header.Add("X-Forwarded-For", "198.51.100.7") // added by our proxy
	if got := cfg.sourceAddr(r).String(); got != "198.51.100.7" {
		t.Fatalf("got %s, want the address our proxy saw", got)
	}
}

// The callback URL's last segment is its secret. No log line may carry it.
func TestCallbackSecretNeverReachesTheLogs(t *testing.T) {
	const secret = "s3cr3t-callback-token-value"
	for _, path := range []string{
		providerCallbackPrefix + "nexus/6f1c1f9e-7f43-4f2e-9a63-2b1d7c6f0a11/" + secret,
		providerCallbackPrefix + "transatel/6f1c1f9e-7f43-4f2e-9a63-2b1d7c6f0a11/" + secret,
		// Older or malformed shapes must not leak either.
		providerCallbackPrefix + "6f1c1f9e-7f43-4f2e-9a63-2b1d7c6f0a11/" + secret,
		providerCallbackPrefix + secret,
		providerCallbackPrefix + "nexus/6f1c1f9e-7f43-4f2e-9a63-2b1d7c6f0a11/" + secret + "/extra",
	} {
		t.Run(path[len(providerCallbackPrefix):len(providerCallbackPrefix)+5], func(t *testing.T) {
			assertSecretNotLogged(t, path, secret)
		})
	}
}

func assertSecretNotLogged(t *testing.T, path, secret string) {
	t.Helper()

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	boom := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("handler failed") })

	for _, h := range []http.Handler{
		LoggingMiddleware(logger)(ok),
		RecoveryMiddleware(logger)(boom),
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, path, nil))
	}
	if buf.Len() == 0 {
		t.Fatal("nothing was logged; the test proves nothing")
	}
	if strings.Contains(buf.String(), secret) {
		t.Fatalf("callback secret logged: %s", buf.String())
	}
	if strings.Contains(path, "6f1c1f9e") && !strings.Contains(buf.String(), "6f1c1f9e-7f43-4f2e-9a63-2b1d7c6f0a11") {
		t.Fatalf("the endpoint id should still be logged for diagnosis: %s", buf.String())
	}
}
