package clientaddr

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestOnlyOurProxyMayNameTheSender(t *testing.T) {
	proxies := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	for _, c := range []struct{ peer, forwarded, want string }{
		{"198.51.100.7:1", "203.0.113.9", "198.51.100.7"},
		{"10.0.0.2:1", "203.0.113.9, 198.51.100.7", "198.51.100.7"},
		{"10.0.0.2:1", "junk", "invalid IP"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.peer
		r.Header.Set("X-Forwarded-For", c.forwarded)
		if got := From(r, proxies).String(); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}
