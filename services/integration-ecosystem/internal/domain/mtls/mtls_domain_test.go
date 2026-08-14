package mtls

import (
	"testing"
	"time"
)

func TestValidateTLSVersion_Prohibited(t *testing.T) {
	for _, v := range []TLSVersion{TLS10, TLS11} {
		if err := ValidateTLSVersion(v); err != ErrTLSVersionForbidden {
			t.Errorf("expected ErrTLSVersionForbidden for %s, got %v", v, err)
		}
	}
}

func TestValidateTLSVersion_Permitted(t *testing.T) {
	for _, v := range []TLSVersion{TLS12, TLS13} {
		if err := ValidateTLSVersion(v); err != nil {
			t.Errorf("unexpected error for permitted TLS version %s: %v", v, err)
		}
	}
}

func TestValidateMTLSProfile_MissingCertHighRisk(t *testing.T) {
	p := &MTLSProfile{
		ProfileID:           "mtls-001",
		RiskTier:            RiskHigh,
		ClientCertVaultPath: "", // missing!
		CABundleVaultPath:   "vault://pki/ca-bundle",
		TLSMinVersion:       TLS13,
		CertExpiresAt:       time.Now().Add(365 * 24 * time.Hour),
	}
	if err := ValidateMTLSProfile(p, time.Now()); err != ErrClientCertRequired {
		t.Errorf("expected ErrClientCertRequired, got %v", err)
	}
}

func TestValidateMTLSProfile_ExpiredCert(t *testing.T) {
	p := &MTLSProfile{
		ProfileID:           "mtls-002",
		RiskTier:            RiskLow,
		ClientCertVaultPath: "vault://pki/client-cert",
		CABundleVaultPath:   "vault://pki/ca-bundle",
		TLSMinVersion:       TLS13,
		CertExpiresAt:       time.Now().Add(-1 * time.Hour), // expired
	}
	if err := ValidateMTLSProfile(p, time.Now()); err != ErrCertExpired {
		t.Errorf("expected ErrCertExpired, got %v", err)
	}
}

func TestValidateMTLSProfile_AlertWindow(t *testing.T) {
	p := &MTLSProfile{
		ProfileID:           "mtls-003",
		RiskTier:            RiskHigh,
		ClientCertVaultPath: "vault://pki/client-cert",
		CABundleVaultPath:   "vault://pki/ca-bundle",
		TLSMinVersion:       TLS13,
		CertExpiresAt:       time.Now().Add(15 * 24 * time.Hour), // 15 days < 30-day alert
	}
	if err := ValidateMTLSProfile(p, time.Now()); err != ErrCertExpiryAlertRequired {
		t.Errorf("expected ErrCertExpiryAlertRequired, got %v", err)
	}
}

func TestValidateMTLSProfile_TLS10_Prohibited(t *testing.T) {
	p := &MTLSProfile{
		ProfileID:           "mtls-004",
		RiskTier:            RiskLow,
		ClientCertVaultPath: "vault://pki/client-cert",
		CABundleVaultPath:   "vault://pki/ca-bundle",
		TLSMinVersion:       TLS10, // prohibited
		CertExpiresAt:       time.Now().Add(365 * 24 * time.Hour),
	}
	if err := ValidateMTLSProfile(p, time.Now()); err != ErrTLSVersionForbidden {
		t.Errorf("expected ErrTLSVersionForbidden, got %v", err)
	}
}

func TestValidateMTLSProfile_OK(t *testing.T) {
	p := &MTLSProfile{
		ProfileID:           "mtls-005",
		RiskTier:            RiskHigh,
		ClientCertVaultPath: "vault://pki/client-cert",
		CABundleVaultPath:   "vault://pki/ca-bundle",
		TLSMinVersion:       TLS13,
		CertExpiresAt:       time.Now().Add(365 * 24 * time.Hour),
	}
	if err := ValidateMTLSProfile(p, time.Now()); err != nil {
		t.Errorf("unexpected error for valid high-risk mTLS profile: %v", err)
	}
}

func TestIsInRotationWindow(t *testing.T) {
	now := time.Now()
	futurePrev := now.Add(2 * time.Hour)
	pastPrev := now.Add(-2 * time.Hour)

	pWith := &MTLSProfile{
		PrevCertSerial:    "OLD-CERT",
		PrevCertExpiresAt: &futurePrev,
	}
	if !IsInRotationWindow(pWith, now) {
		t.Error("expected IsInRotationWindow=true when prev cert is still valid")
	}

	pExpiredPrev := &MTLSProfile{
		PrevCertSerial:    "OLD-CERT-2",
		PrevCertExpiresAt: &pastPrev,
	}
	if IsInRotationWindow(pExpiredPrev, now) {
		t.Error("expected IsInRotationWindow=false when prev cert overlap window has expired")
	}

	pNone := &MTLSProfile{}
	if IsInRotationWindow(pNone, now) {
		t.Error("expected IsInRotationWindow=false when no previous cert exists")
	}
}
