// Package authz decides whether a verified token may perform an action.
//
// identity-tenancy issues the roles claim. It holds admin role names (from
// wildcard access) and the action patterns of the roles and groups the user
// belongs to, such as "fraud:write" or "fraud:*". A service names the action a
// route needs, and Allows checks the claim against it with the same pattern
// rules identity uses: exact, "*", or "prefix:*" anchored on ":" segments.
// Unlike the older strings.Contains checks, a role that merely mentions the
// domain (e.g. "fraud-viewer") does not pass, and "fraud:read" does not pass a
// route that needs "fraud:write".
package authz

import (
	"net/http"
	"regexp"
	"strings"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Admin role names identity-tenancy issues for wildcard access. A platform
// admin passes every check; a tenant admin passes every check except
// "platform:" actions, as in identity-tenancy and integration-ecosystem.
var (
	PlatformAdminRoles = []string{"role_platform_admin", "Platform Owner"}
	TenantAdminRoles   = []string{"role_tenant_admin", "Tenant Admin"}
)

func hasRole(roles, names []string) bool {
	for _, r := range roles {
		for _, n := range names {
			if strings.EqualFold(strings.TrimSpace(r), n) {
				return true
			}
		}
	}
	return false
}

// matches applies identity-tenancy's MatchesPattern rules.
func matches(pattern, value string) bool {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	value = strings.ToLower(value)
	if pattern == "" {
		return false
	}
	if pattern == "*" || pattern == value {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, ":*"); ok {
		return value == prefix || strings.HasPrefix(value, prefix+":")
	}
	return false
}

// Allows reports whether the roles claim grants action: an admin role (see
// above), or an action pattern in the claim that matches it.
func Allows(roles []string, action string) bool {
	if action == "" {
		return false
	}
	if hasRole(roles, PlatformAdminRoles) {
		return true
	}
	if !strings.HasPrefix(strings.ToLower(action), "platform:") && hasRole(roles, TenantAdminRoles) {
		return true
	}
	for _, r := range roles {
		if matches(r, action) {
			return true
		}
	}
	return false
}

// AllowsExplicit reports whether the roles claim names action itself. No admin
// role passes and no wildcard ("*", "customer:*") matches. It is for actions
// that only a person chosen for them may take, such as handling Safe
// Connections cases: being an administrator is not being that person.
func AllowsExplicit(roles []string, action string) bool {
	action = strings.ToLower(strings.TrimSpace(action))
	if action == "" {
		return false
	}
	for _, r := range roles {
		if strings.ToLower(strings.TrimSpace(r)) == action {
			return true
		}
	}
	return false
}

// IsPlatformAdmin reports whether a verified token is a super admin's: a
// platform-admin role and identity-tenancy's platform_tenant assertion. The
// role name alone is not enough, because tenants can name their own roles.
func IsPlatformAdmin(platformTenant bool, roles []string) bool {
	return platformTenant && hasRole(roles, PlatformAdminRoles)
}

// IsPlatformService reports whether a verified token is a machine identity of
// the platform tenant that was given exactly scope. Admin roles do not pass.
func IsPlatformService(platformTenant bool, identityType string, roles []string, scope string) bool {
	return platformTenant && identityType == "Machine" && AllowsExplicit(roles, scope)
}

// ServiceTenant is the tenant a platform service named in X-Tenant-ID, for the
// routes only such a service may call. allowed is false for anyone else; tenant
// is "" when the header is not a UUID (an identity-tenancy prefix is accepted).
func ServiceTenant(platformTenant bool, identityType string, roles []string, scope, header string) (tenant string, allowed bool) {
	if !IsPlatformService(platformTenant, identityType, roles, scope) {
		return "", false
	}
	header = strings.TrimPrefix(strings.TrimSpace(header), "ten_")
	if !uuidPattern.MatchString(header) {
		return "", true
	}
	return header, true
}

// MethodAction names the action an HTTP route of a domain needs from its
// method: GET and HEAD read ("<domain>:read"); every other method writes
// ("<domain>:write"). A "<domain>:*" grant passes both.
func MethodAction(domain, method string) string {
	switch method {
	case http.MethodGet, http.MethodHead:
		return domain + ":read"
	default:
		return domain + ":write"
	}
}

// RequireAction wraps next so it runs only when the request's roles claim
// allows action. roles reads the claim from the request (each service keeps
// its verified claims its own way); deny writes the 403 in the service's
// error envelope.
func RequireAction(action string, roles func(*http.Request) []string, deny func(http.ResponseWriter, *http.Request, string)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !Allows(roles(r), action) {
				deny(w, r, action)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
