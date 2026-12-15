// Package egress implements the ED-2026-08 §9.1 SSRF controls for outbound
// delivery to tenant-supplied URLs.
//
// A tenant webhook URL is untrusted input into a privileged outbound network
// path. OWASP names custom webhook URLs specifically as an SSRF surface [R6].
// The directive requires defence at BOTH the application layer (this package)
// and the network layer (egress firewall policy, owned by Platform/SRE) — this
// package is explicitly not the only barrier.
//
// What it enforces:
//
//	§9.1 HTTPS only, default port 443, no credentials in URL
//	§9.1 validate syntax + hostname at registration AND again before delivery
//	§9.1 resolve and validate EVERY candidate IP, not just the first
//	§9.1 constrain the connection to an IP that passed validation, and repeat
//	     validation on re-resolution — DNS validation alone is not trusted,
//	     which is what closes the DNS-rebinding window (AC-05)
//	§8.3 never follow 3xx redirects
//	§9.1 mandatory TLS certificate and hostname validation, no insecure mode
package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	ErrNotHTTPS         = errors.New("callback URL must use https")                          // ED-2026-08 §9.1
	ErrCredentialsInURL = errors.New("callback URL must not contain a username or password") // ED-2026-08 §9.1
	ErrNoHost           = errors.New("callback URL must be absolute with a host")
	ErrPortNotAllowed   = errors.New("callback URL port is not permitted by egress policy")
	ErrResolveFailed    = errors.New("callback hostname could not be resolved")
	ErrBlockedAddress   = errors.New("callback resolves to a private or reserved address, which egress policy blocks; use a public host")   // ED-2026-08 §9.1
	ErrRedirect         = errors.New("callback endpoint answered with a redirect, which is never followed; register the final URL instead") // ED-2026-08 §8.3
)

// blockedNets are the ranges §9.1 requires be refused. Grouped by the reason
// they are dangerous rather than by RFC, so the list is reviewable.
var blockedNets = func() []*net.IPNet {
	cidrs := []string{
		// Loopback — reaches the delivery worker itself.
		"127.0.0.0/8", "::1/128",
		// RFC 1918 private — reaches anything inside the VPC.
		"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",
		// Link-local. 169.254.169.254 is the cloud metadata service on AWS, GCP
		// and Azure: the single highest-value SSRF target, since it hands out
		// instance credentials.
		"169.254.0.0/16", "fe80::/10",
		// Carrier-grade NAT.
		"100.64.0.0/10",
		// Unique-local IPv6 — the v6 equivalent of RFC 1918.
		"fc00::/7",
		// Multicast and broadcast.
		"224.0.0.0/4", "ff00::/8", "255.255.255.255/32",
		// "This network" / unspecified.
		"0.0.0.0/8", "::/128",
		// Reserved and documentation ranges. Not routable, but a resolver
		// returning one usually means something is being spoofed.
		"192.0.0.0/24", "192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24",
		"198.18.0.0/15", "240.0.0.0/4", "2001:db8::/32",
		// IPv4-mapped IPv6 (::ffff:127.0.0.1) is handled by unmapping in
		// isBlocked, which judges it against the v4 ranges above. It must not
		// be listed as ::ffff:0:0/96: Go compares a 4-byte address against
		// that network as 0.0.0.0/0, which blocks every IPv4 host.
	}
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		if _, n, err := net.ParseCIDR(c); err == nil {
			out = append(out, n)
		}
	}
	return out
}()

// Policy holds deployment-specific egress rules.
type Policy struct {
	// AllowInsecureHTTP permits http:// callbacks. Local development only;
	// config.Validate refuses it when APP_ENV=production.
	AllowInsecureHTTP bool
	// AllowPrivateAddresses permits otherwise-blocked ranges. Test/dev only —
	// an httptest server listens on 127.0.0.1, so the dispatcher's own tests
	// would be unable to run without it.
	AllowPrivateAddresses bool
	// AllowedPorts restricts destination ports. Empty means {443} (plus 80 when
	// AllowInsecureHTTP).
	AllowedPorts []int
	// ExtraBlockedCIDRs are Zoiko internal service/DNS ranges, supplied by
	// platform egress policy (§9.1) rather than hardcoded here.
	ExtraBlockedCIDRs []string

	extraNets []*net.IPNet
}

// Guard validates URLs and produces a hardened http.Client.
type Guard struct {
	policy   Policy
	resolver *net.Resolver
}

func NewGuard(policy Policy) *Guard {
	for _, c := range policy.ExtraBlockedCIDRs {
		if _, n, err := net.ParseCIDR(strings.TrimSpace(c)); err == nil {
			policy.extraNets = append(policy.extraNets, n)
		}
	}
	return &Guard{policy: policy, resolver: net.DefaultResolver}
}

// ValidateURL performs the syntax and hostname checks. Called at registration
// and again before every delivery attempt (§9.1 requires both).
func (g *Guard) ValidateURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, ErrNoHost
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrNoHost, err.Error())
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, ErrNoHost
	}
	// Credentials in the URL would land in our delivery log and in the
	// receiver's access log.
	if u.User != nil {
		return nil, ErrCredentialsInURL
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !g.policy.AllowInsecureHTTP {
			return nil, ErrNotHTTPS
		}
	default:
		return nil, ErrNotHTTPS
	}
	if err := g.checkPort(u); err != nil {
		return nil, err
	}
	return u, nil
}

func (g *Guard) checkPort(u *url.URL) error {
	port := u.Port()
	if port == "" {
		return nil // scheme default: 443, or 80 when http is permitted
	}
	allowed := g.policy.AllowedPorts
	if len(allowed) == 0 {
		allowed = []int{443}
		if g.policy.AllowInsecureHTTP {
			allowed = append(allowed, 80)
		}
	}
	// Any port is acceptable when private addresses are allowed, because that
	// mode exists only for tests against an ephemeral local listener.
	if g.policy.AllowPrivateAddresses {
		return nil
	}
	for _, p := range allowed {
		if port == fmt.Sprintf("%d", p) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrPortNotAllowed, port)
}

// ValidateDestination resolves the hostname and checks EVERY candidate address.
// Returns the addresses that passed, which the dial control then pins to.
//
// Checking every answer matters: a hostname with two A records, one public and
// one 127.0.0.1, would pass a first-answer-only check and then be dialled on
// whichever address the resolver happened to order first.
func (g *Guard) ValidateDestination(ctx context.Context, u *url.URL) ([]net.IP, error) {
	host := u.Hostname()

	// A literal IP needs no resolution, but does need the same validation.
	if ip := net.ParseIP(host); ip != nil {
		if g.isBlocked(ip) {
			return nil, fmt.Errorf("%w: %s", ErrBlockedAddress, ip)
		}
		return []net.IP{ip}, nil
	}

	addrs, err := g.resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrResolveFailed, host, err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrResolveFailed, host)
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if g.isBlocked(a.IP) {
			// Fail the whole destination, not just this answer. A host that
			// resolves to anything internal is not a safe destination even if it
			// also resolves to something public.
			return nil, fmt.Errorf("%w: %s → %s", ErrBlockedAddress, host, a.IP)
		}
		ips = append(ips, a.IP)
	}
	return ips, nil
}

// isBlocked reports whether an address is refused by policy.
func (g *Guard) isBlocked(ip net.IP) bool {
	if g.policy.AllowPrivateAddresses {
		return false
	}
	if ip == nil {
		return true
	}
	// Unmap IPv4-in-IPv6 first: ::ffff:169.254.169.254 must be judged as the v4
	// metadata address, not as an opaque v6 address.
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() ||
		ip.IsPrivate() {
		return true
	}
	for _, n := range blockedNets {
		if n.Contains(ip) {
			return true
		}
	}
	for _, n := range g.policy.extraNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// NewClient builds the hardened outbound client.
//
// Two controls live here and nowhere else:
//
//   - CheckRedirect refuses every 3xx. Go's default client follows up to ten,
//     which would let a validated public host redirect the request to
//     169.254.169.254 after all the address checks had already passed.
//   - DialContext re-validates the address the transport is actually about to
//     connect to. This is the control that survives DNS rebinding: the earlier
//     ValidateDestination result cannot be trusted at connect time, because the
//     TTL may have expired and the resolver may now answer differently.
func (g *Guard) NewClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}

	transport := &http.Transport{
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 10,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
		// Deliberately no TLSClientConfig.InsecureSkipVerify. §9.1 forbids an
		// "ignore certificate errors" mode, so the option is simply absent
		// rather than present and defaulted off.
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			// Validate whatever this resolution produced, every time.
			ips, err := g.resolveAndValidate(ctx, host)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, ip := range ips {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = ErrResolveFailed
			}
			return nil, lastErr
		},
	}

	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return ErrRedirect
		},
	}
}

func (g *Guard) resolveAndValidate(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		if g.isBlocked(ip) {
			return nil, fmt.Errorf("%w: %s", ErrBlockedAddress, ip)
		}
		return []net.IP{ip}, nil
	}
	addrs, err := g.resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrResolveFailed, host, err)
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if g.isBlocked(a.IP) {
			return nil, fmt.Errorf("%w: %s → %s", ErrBlockedAddress, host, a.IP)
		}
		out = append(out, a.IP)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrResolveFailed, host)
	}
	return out, nil
}

// IsSecurityFailure reports whether an error is an egress/SSRF refusal rather
// than an ordinary transport failure. §8.3 classifies these as SECURITY, which
// must alert rather than silently retry.
func IsSecurityFailure(err error) bool {
	return errors.Is(err, ErrBlockedAddress) || errors.Is(err, ErrNotHTTPS) ||
		errors.Is(err, ErrCredentialsInURL) || errors.Is(err, ErrPortNotAllowed) ||
		errors.Is(err, ErrRedirect)
}
