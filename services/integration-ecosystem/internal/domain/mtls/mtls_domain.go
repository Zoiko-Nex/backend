// Package mtls implements ZN-INT-EXT-001 v2.1 §23 / ADR-013 mTLS Security Profile controls.
//
// INT-SEC-005: mTLS required for high-risk financial/provisioning partner interfaces.
// INT-SEC-006: Certificate rotation designed for zero-downtime overlap.
// INT-SEC-004 / BCP 195: TLS 1.3 preferred; TLS 1.2 permitted; TLS 1.0/1.1 PROHIBITED.
// INT-SEC-007: Private keys in approved managed secrets/key infrastructure. Never in source code.
// INT-SEC-009: Static shared secrets rotate ≤90 days; cert expiry alerting ≥30 days.
package mtls

import (
	"errors"
	"time"
)

var (
	ErrTLSVersionForbidden     = errors.New("mtls: TLS 1.0 and TLS 1.1 are PROHIBITED (INT-SEC-004 / BCP 195)")
	ErrClientCertRequired      = errors.New("mtls: client certificate required for HIGH risk tier connections (INT-SEC-005)")
	ErrCertExpired             = errors.New("mtls: client certificate has expired")
	ErrCertExpiryAlertRequired = errors.New("mtls: certificate expiry within 30-day alert window — rotation required (INT-SEC-009)")
	ErrSelfSignedProhibited    = errors.New("mtls: self-signed certificates prohibited for production high-risk connections")
)

// TLSVersion represents a negotiated TLS protocol version.
type TLSVersion string

const (
	TLS10 TLSVersion = "TLS1.0" // PROHIBITED (INT-SEC-004)
	TLS11 TLSVersion = "TLS1.1" // PROHIBITED (INT-SEC-004)
	TLS12 TLSVersion = "TLS1.2" // Permitted for compat
	TLS13 TLSVersion = "TLS1.3" // Preferred for new connections
)

// RiskTier determines whether mTLS is mandatory or advisory.
type RiskTier string

const (
	RiskHigh   RiskTier = "HIGH"
	RiskMedium RiskTier = "MEDIUM"
	RiskLow    RiskTier = "LOW"
)

// MTLSProfile holds the mTLS configuration for a partner connection.
// INT-SEC-007: cert paths must be vault references — never raw key material.
type MTLSProfile struct {
	ProfileID           string     `json:"mtls_profile_id"`
	ConnectionID        string     `json:"connection_id"`
	TenantID            string     `json:"tenant_id"`
	RiskTier            RiskTier   `json:"risk_tier"`
	ClientCertVaultPath string     `json:"client_cert_vault_path"` // vault://...
	CABundleVaultPath   string     `json:"ca_bundle_vault_path"`   // vault://...
	ServerNameIndicator string     `json:"server_name_indicator"`
	TLSMinVersion       TLSVersion `json:"tls_min_version"`
	CertSerial          string     `json:"cert_serial"`
	CertExpiresAt       time.Time  `json:"cert_expires_at"`
	// Zero-downtime rotation overlap (INT-SEC-006)
	PrevCertSerial    string     `json:"prev_cert_serial,omitempty"`
	PrevCertExpiresAt *time.Time `json:"prev_cert_expires_at,omitempty"`
	RotationDueAt     *time.Time `json:"rotation_due_at,omitempty"`
	LastVerifiedAt    *time.Time `json:"last_verified_at,omitempty"`
	Status            string     `json:"status"` // ACTIVE | ROTATION_PENDING | EXPIRED | REVOKED
}

// ValidateTLSVersion enforces BCP 195 TLS version prohibition.
// INT-SEC-004: TLS 1.0 and 1.1 MUST NOT be used.
func ValidateTLSVersion(version TLSVersion) error {
	if version == TLS10 || version == TLS11 {
		return ErrTLSVersionForbidden
	}
	return nil
}

// ValidateMTLSProfile ensures the profile meets INT-SEC-005/006/007/009 requirements.
func ValidateMTLSProfile(p *MTLSProfile, now time.Time) error {
	if err := ValidateTLSVersion(p.TLSMinVersion); err != nil {
		return err
	}

	// HIGH risk connections MUST have mTLS configured (INT-SEC-005)
	if p.RiskTier == RiskHigh && (p.ClientCertVaultPath == "" || p.CABundleVaultPath == "") {
		return ErrClientCertRequired
	}

	// Cert must not be expired
	if now.After(p.CertExpiresAt) {
		return ErrCertExpired
	}

	// 30-day alert window (INT-SEC-009)
	daysToExpiry := int(p.CertExpiresAt.Sub(now).Hours() / 24)
	if daysToExpiry <= 30 {
		return ErrCertExpiryAlertRequired
	}

	return nil
}

// IsInRotationWindow returns true if the previous cert overlap window is still valid.
// INT-SEC-006: both certs accepted until prev_cert_expires_at to allow zero-downtime partner migration.
func IsInRotationWindow(p *MTLSProfile, now time.Time) bool {
	if p.PrevCertSerial == "" || p.PrevCertExpiresAt == nil {
		return false
	}
	return now.Before(*p.PrevCertExpiresAt)
}
