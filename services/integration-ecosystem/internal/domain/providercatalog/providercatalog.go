// Package providercatalog holds the fixed settings of each provider ZoikoNex
// integrates with: facts set by the provider's interface document, the same for
// every tenant, that change only with a release (#172).
//
// Anything that differs per tenant or changes without a release stays in the
// database: plan and billing codes, commercial details, test SIMs, callback
// URLs and certifications. Credentials stay in Vault.
//
// The console reads this list (GET /v1/providers/catalog) instead of keeping
// its own copy, and registering a connector for a listed provider fills any of
// these settings it leaves out. connector_type and auth_type are enforced: the
// adapter and the credential flow work only with those. The base URL, version,
// UAT mode and timeout are defaults: a provider can issue another host (a
// staging environment, a regional one), so a given value is kept.
package providercatalog

import (
	"errors"
	"fmt"
	"strings"
)

// Provider is one provider's fixed settings.
type Provider struct {
	// ProviderName is connectors.provider_name.
	ProviderName string `json:"provider_name"`
	Label        string `json:"label"`
	// NamePrefix suggests a connector name; the console appends the tenant's.
	NamePrefix string `json:"name_prefix"`
	// Source is where the values come from, for maintainers.
	Source        string `json:"source"`
	ConnectorType string `json:"connector_type"`
	AuthType      string `json:"auth_type"`
	BaseURL       string `json:"base_url"`
	APIVersion    string `json:"api_version"`
	// TimeoutMs is the starting value; it stays adjustable per connector.
	TimeoutMs int    `json:"timeout_ms"`
	UATMode   string `json:"uat_mode"`
	// LoginURL is the login endpoint of a JWT_PASSWORD_GRANT credential.
	LoginURL string `json:"login_url,omitempty"`
	// TokenURL is the token endpoint of an OAUTH2_CLIENT_CREDENTIALS credential.
	TokenURL string `json:"token_url,omitempty"`
	// ShipsReferenceData: the service ships this provider's result codes and
	// rate limits (reference-data/<provider_name>/).
	ShipsReferenceData bool `json:"ships_reference_data"`
	// HostKeySHA256 pins an SFTP server's host key (OpenSSH "SHA256:..."
	// fingerprint). A connection presenting any other key is refused.
	HostKeySHA256 string `json:"host_key_sha256,omitempty"`
	// HostKeyAlgorithm is the pinned key's type. The server also holds keys of
	// other types (ECDSA, RSA); the client asks for this one only.
	HostKeyAlgorithm string `json:"host_key_algorithm,omitempty"`
}

var providers = []Provider{
	{
		ProviderName: "nexus", Label: "MVNOC Nexus (T-Mobile US)", NamePrefix: "Nexus",
		Source:        "ZN-INT-IDD-001 header, §3 (login) and §9 (timeout); no provider sandbox, so UAT runs on registered test SIMs (§15)",
		ConnectorType: "MVNE_PLATFORM", AuthType: "JWT_PASSWORD_GRANT",
		BaseURL: "https://api.nexus.mvnoc.ai", APIVersion: "v1", TimeoutMs: 30000,
		UATMode: "PRODUCTION_TEST_SUBSCRIBERS", LoginURL: "https://api.nexus.mvnoc.ai/auth/login",
		ShipsReferenceData: true,
	},
	{
		ProviderName: "transatel", Label: "Transatel (EE, UK)", NamePrefix: "Transatel",
		Source: "Transatel public developer docs and OpenAPI specs (retrieved 2026-12-16): one host for every API, " +
			"OAuth2 client credentials at /authentication/api/token; no separate test host (ZN-INT-TSL-001 §03), so UAT runs on " +
			"registered test SIMs. API version is the connectivity-management subscribers spec. Timeout is not set by " +
			"Transatel; 30 s as for Nexus.",
		ConnectorType: "MVNE_PLATFORM", AuthType: "OAUTH2_CLIENT_CREDENTIALS",
		BaseURL: "https://api.transatel.com", APIVersion: "1.43", TimeoutMs: 30000,
		UATMode: "PRODUCTION_TEST_SUBSCRIBERS", TokenURL: "https://api.transatel.com/authentication/api/token",
	},
	{
		ProviderName: "mvnoc_sftp", Label: "MVNOC file server (SFTP)", NamePrefix: "MVNOC SFTP",
		Source: "SFTP host and port as issued by MVNOC with the Zoiko Mobile USA and DriverX logins; host key read on " +
			"first contact on 2026-12-19 (OpenSSH 9.2, ED25519). SIM inventory files are delivered here (backend #191). " +
			"Read-only use: files are listed and previewed, never changed or deleted.",
		ConnectorType: "MFT_SFTP", AuthType: "SSH_PASSWORD",
		BaseURL: "sftp://cdr.mvnoc.ai:10022", TimeoutMs: 60000,
		HostKeySHA256: "SHA256:sxBeVw23hVpFIFhnClGlwR/cDDuBtzeZHec9n5oMHP8", HostKeyAlgorithm: "ssh-ed25519",
	},
}

// All returns a copy of the catalogue.
func All() []Provider { return append([]Provider(nil), providers...) }

// Lookup finds a provider by provider_name, ignoring case and surrounding space.
func Lookup(providerName string) (Provider, bool) {
	name := strings.ToLower(strings.TrimSpace(providerName))
	for _, p := range providers {
		if p.ProviderName == name {
			return p, true
		}
	}
	return Provider{}, false
}

// ErrSettingsMismatch: a connector for a listed provider was given a setting
// that contradicts the provider's fixed settings.
var ErrSettingsMismatch = errors.New("setting does not match the provider's fixed settings")

// Settings are the fixed settings of a connector being registered.
type Settings struct {
	ConnectorType, AuthType, BaseURL, APIVersion, UATMode string
	TimeoutMs                                             int
}

// Apply fills the settings left empty from the provider's, and refuses a
// connector_type or auth_type that contradicts them. A given base URL, API
// version, UAT mode or timeout is kept.
func (p Provider) Apply(s *Settings) error {
	check := func(field string, given *string, fixed string, same func(a, b string) bool) error {
		if strings.TrimSpace(*given) == "" {
			*given = fixed
			return nil
		}
		if !same(*given, fixed) {
			return fmt.Errorf("%w: %s for %s must be %q", ErrSettingsMismatch, field, p.ProviderName, fixed)
		}
		*given = fixed
		return nil
	}
	fold := func(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), b) }
	if err := check("connector_type", &s.ConnectorType, p.ConnectorType, fold); err != nil {
		return err
	}
	if err := check("auth_type", &s.AuthType, p.AuthType, fold); err != nil {
		return err
	}
	if strings.TrimSpace(s.BaseURL) == "" {
		s.BaseURL = p.BaseURL
	}
	if strings.TrimSpace(s.APIVersion) == "" {
		s.APIVersion = p.APIVersion
	}
	if strings.TrimSpace(s.UATMode) == "" {
		s.UATMode = p.UATMode
	}
	if s.TimeoutMs == 0 {
		s.TimeoutMs = p.TimeoutMs
	}
	return nil
}
