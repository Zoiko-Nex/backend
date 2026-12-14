package authorization

import (
	"errors"
	"strings"
)

// ErrReservedRoleName is returned when a role is given a name that services
// read as administrator authority.
var ErrReservedRoleName = errors.New("role name is reserved for platform and tenant administrators")

// reservedRoleNames are the strings every service's RequireScope treats as an
// admin bypass when they appear in the token's roles claim. Role names and
// policy action patterns are copied into that claim at login, so a tenant user
// able to create a role or write a policy could otherwise name one of these
// and become a platform administrator in every service.
var reservedRoleNames = map[string]bool{
	"role_platform_admin": true,
	"platform owner":      true,
	"role_tenant_admin":   true,
	"tenant admin":        true,
	"super_admin":         true,
	"superadmin":          true,
	"*":                   true,
}

// IsReservedRoleName reports whether name is an admin-bypass role name.
// The comparison ignores case and surrounding spaces.
func IsReservedRoleName(name string) bool {
	return reservedRoleNames[strings.ToLower(strings.TrimSpace(name))]
}

// IsPlatformLevelAction reports whether a policy action pattern, once copied
// into the roles claim, would read as platform-wide or unbounded authority:
// a bare or leading wildcard, anything in the platform: namespace, or a
// reserved role name.
func IsPlatformLevelAction(pattern string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	return strings.HasPrefix(p, "*") ||
		p == "platform" ||
		strings.HasPrefix(p, "platform:") ||
		IsReservedRoleName(p)
}
