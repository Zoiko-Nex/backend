package security

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

var (
	ErrInvalidURL                  = errors.New("egress: invalid URL")
	ErrUnsupportedScheme           = errors.New("egress: unsupported scheme (only http and https allowed)")
	ErrSSRFForbiddenPrivateNetwork = errors.New("egress: destination resolves to forbidden private or loopback IP range (SSRF protection)")
)

// EgressValidator enforces Section 24 SSRF & DNS rebinding protections.
type EgressValidator struct {
	allowedPrivateHosts map[string]bool
}

// NewEgressValidator creates a new SSRF egress validator.
func NewEgressValidator(allowedPrivateHosts []string) *EgressValidator {
	allowedMap := make(map[string]bool)
	for _, h := range allowedPrivateHosts {
		allowedMap[strings.ToLower(strings.TrimSpace(h))] = true
	}
	return &EgressValidator{
		allowedPrivateHosts: allowedMap,
	}
}

// ValidateTarget validates an outbound destination URL against SSRF policy.
func (v *EgressValidator) ValidateTarget(targetURL string) error {
	u, err := url.Parse(targetURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ErrInvalidURL
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ErrUnsupportedScheme
	}

	host := u.Hostname()
	if v.allowedPrivateHosts[strings.ToLower(host)] {
		return nil
	}

	// Resolve IP addresses to prevent DNS rebinding to internal infrastructure
	ips, err := net.LookupIP(host)
	if err != nil {
		// If hostname doesn't resolve, reject outbound call
		return fmt.Errorf("egress: failed to resolve host %s: %w", host, err)
	}

	for _, ip := range ips {
		if isPrivateOrLoopbackIP(ip) {
			return fmt.Errorf("%w: %s resolves to %s", ErrSSRFForbiddenPrivateNetwork, host, ip.String())
		}
	}

	return nil
}

// isPrivateOrLoopbackIP checks whether an IP address is loopback, link-local, or private RFC1918.
func isPrivateOrLoopbackIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return true
	}

	if ip4 := ip.To4(); ip4 != nil {
		// 10.0.0.0/8
		if ip4[0] == 10 {
			return true
		}
		// 172.16.0.0/12
		if ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31 {
			return true
		}
		// 192.168.0.0/16
		if ip4[0] == 192 && ip4[1] == 168 {
			return true
		}
		// 169.254.0.0/16 (AWS metadata / link local)
		if ip4[0] == 169 && ip4[1] == 254 {
			return true
		}
	}

	return false
}
