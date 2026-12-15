package egress

import (
	"context"
	"net"
	"net/url"
	"testing"
)

// A public IPv4 destination must pass. The IPv4-mapped IPv6 range
// (::ffff:0:0/96), compared against a 4-byte address, used to behave as
// 0.0.0.0/0 and refuse every IPv4 host, including real provider APIs.
func TestPublicIPv4IsAllowed(t *testing.T) {
	g := NewGuard(Policy{})
	for _, s := range []string{"54.152.129.108", "8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		if g.isBlocked(net.ParseIP(s)) {
			t.Errorf("%s is public and must not be blocked", s)
		}
		u, _ := url.Parse("https://" + net.JoinHostPort(s, "443"))
		if _, err := g.ValidateDestination(context.Background(), u); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
}

// Internal addresses stay blocked, in both plain and IPv4-mapped form.
func TestMappedInternalAddressesStayBlocked(t *testing.T) {
	g := NewGuard(Policy{})
	for _, s := range []string{"127.0.0.1", "::ffff:127.0.0.1", "169.254.169.254", "::ffff:169.254.169.254", "10.1.2.3", "::ffff:10.1.2.3", "192.168.1.1", "::1"} {
		if !g.isBlocked(net.ParseIP(s)) {
			t.Errorf("%s must be blocked", s)
		}
	}
}
