// Package clientaddr finds the address a request really came from.
package clientaddr

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// From is the caller's address: the TCP peer, unless the peer is one of our
// trusted proxies, in which case the right-most X-Forwarded-For entry that is
// not itself a trusted proxy. It is not valid when it cannot be told.
func From(r *http.Request, proxies []netip.Prefix) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	trusted := func(a netip.Addr) bool {
		for _, p := range proxies {
			if p.Contains(a.Unmap()) {
				return true
			}
		}
		return false
	}
	if !trusted(peer) {
		return peer.Unmap()
	}
	// Every X-Forwarded-For line, in order: a proxy may add its own line rather
	// than append, and reading only the first would trust the caller's.
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return netip.Addr{}
		}
		if !trusted(a) {
			return a.Unmap()
		}
	}
	return peer.Unmap()
}
