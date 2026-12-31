package credential

import "context"

// Credential-store readiness (issue #230 deployment gate).
//
// Order Management's deployment preflight asks, per activation brand, whether
// the connector credential an activation would use can be served. The answer
// is metadata and permission only: the secret's data is never read, so a
// readiness check cannot expose a credential, and it proves nothing about the
// credential's contents (see API.INTEGRATION.md, "Activation readiness").

// Check statuses.
const (
	CheckOK         = "OK"
	CheckFailed     = "FAILED"
	CheckNotChecked = "NOT_CHECKED"
)

// Backends a readiness answer can come from.
const (
	BackendVault = "vault"
	// BackendDev is the environment-variable resolver for local development.
	// It has no token, policy or metadata to check, so nothing is verified.
	BackendDev = "dev"
)

// Stable failure reasons. Callers may branch on them; none carries a value.
const (
	ReasonNoPath               = "NO_CREDENTIAL_PATH"
	ReasonInvalidPath          = "INVALID_CREDENTIAL_PATH"
	ReasonVaultUnreachable     = "VAULT_UNREACHABLE"
	ReasonVaultSealed          = "VAULT_SEALED"
	ReasonVaultError           = "VAULT_ERROR"
	ReasonTokenRejected        = "TOKEN_REJECTED"
	ReasonTokenExpiring        = "TOKEN_EXPIRING"
	ReasonCapabilityDenied     = "CAPABILITY_CHECK_DENIED"
	ReasonReadNotPermitted     = "READ_NOT_PERMITTED"
	ReasonMetadataNotPermitted = "METADATA_NOT_PERMITTED"
	ReasonSecretNotFound       = "SECRET_NOT_FOUND"
	ReasonSecretDeleted        = "SECRET_DELETED"
	ReasonSecretDestroyed      = "SECRET_DESTROYED"
	ReasonDevBackend           = "DEV_CREDENTIAL_BACKEND"
	ReasonTokenFailed          = "TOKEN_CHECK_FAILED"
	ReasonStoreNotConfigured   = "CREDENTIAL_STORE_NOT_CONFIGURED"
)

// StoreCheck is one readiness check.
type StoreCheck struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// StoreReadiness is what the credential store can say about one credential
// path without reading it.
//
//   - Token: the store accepts the service's token, with time left on it.
//   - Permission: the token's policy grants read on the exact data path.
//   - Secret: a current, undeleted, undestroyed version exists at the path.
type StoreReadiness struct {
	Backend    string     `json:"backend"`
	Token      StoreCheck `json:"token"`
	Permission StoreCheck `json:"permission"`
	Secret     StoreCheck `json:"secret"`
}

// Ready is true only when every check passed.
func (r StoreReadiness) Ready() bool {
	return r.Token.Status == CheckOK && r.Permission.Status == CheckOK && r.Secret.Status == CheckOK
}

// ReadinessChecker answers StoreReadiness for a connector's credential path.
// Implementations must never read secret data, never log a value and never
// cache what they learn.
type ReadinessChecker interface {
	CheckReadiness(ctx context.Context, vaultPath string) StoreReadiness
}

// DevReadiness is the answer for the local-development resolver: nothing can be
// verified, so nothing passes. A production preflight therefore fails on it.
func DevReadiness() StoreReadiness {
	notChecked := StoreCheck{Status: CheckNotChecked, Reason: ReasonDevBackend}
	return StoreReadiness{Backend: BackendDev, Token: notChecked, Permission: notChecked, Secret: notChecked}
}
