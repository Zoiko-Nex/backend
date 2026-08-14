package as2

import (
	"testing"
	"time"
)

func TestValidateAS2Exchange_FinancialRequiresMDN(t *testing.T) {
	ex := &AS2Exchange{
		ExchangeID:  "exc-001",
		IsFinancial: true,
		MDNMode:     "NONE",
		Direction:   "OUTBOUND",
	}
	if err := ValidateAS2Exchange(ex); err != ErrMDNRequired {
		t.Errorf("expected ErrMDNRequired for financial payload with MDN=NONE, got %v", err)
	}
}

func TestValidateAS2Exchange_FinancialWithSyncMDN_OK(t *testing.T) {
	ex := &AS2Exchange{
		ExchangeID:  "exc-002",
		IsFinancial: true,
		MDNMode:     "SYNC",
		Direction:   "OUTBOUND",
	}
	if err := ValidateAS2Exchange(ex); err != nil {
		t.Errorf("unexpected error for financial payload with SYNC MDN: %v", err)
	}
}

func TestValidateAS2Exchange_NonFinancialNoMDN_OK(t *testing.T) {
	ex := &AS2Exchange{
		ExchangeID:  "exc-003",
		IsFinancial: false,
		MDNMode:     "NONE",
		Direction:   "INBOUND",
	}
	if err := ValidateAS2Exchange(ex); err != nil {
		t.Errorf("unexpected error for non-financial payload: %v", err)
	}
}

func TestCheckCertValidity_ExpiredCert(t *testing.T) {
	cert := &AS2CertificateEntry{
		SerialNumber: "CERT-001",
		NotBefore:    time.Now().Add(-365 * 24 * time.Hour),
		NotAfter:     time.Now().Add(-1 * time.Hour), // already expired
		AlertDays:    30,
		IsRevoked:    false,
	}
	if err := CheckCertValidity(cert, time.Now()); err != ErrCertExpired {
		t.Errorf("expected ErrCertExpired, got %v", err)
	}
}

func TestCheckCertValidity_AlertWindow(t *testing.T) {
	cert := &AS2CertificateEntry{
		SerialNumber: "CERT-002",
		NotBefore:    time.Now().Add(-335 * 24 * time.Hour),
		NotAfter:     time.Now().Add(15 * 24 * time.Hour), // expires in 15 days < 30-day alert
		AlertDays:    30,
		IsRevoked:    false,
	}
	if err := CheckCertValidity(cert, time.Now()); err != ErrCertExpiryAlertRequired {
		t.Errorf("expected ErrCertExpiryAlertRequired (within 30-day window), got %v", err)
	}
}

func TestCheckCertValidity_RevokedCert(t *testing.T) {
	revoked := time.Now().Add(-2 * time.Hour)
	cert := &AS2CertificateEntry{
		SerialNumber: "CERT-003",
		NotBefore:    time.Now().Add(-180 * 24 * time.Hour),
		NotAfter:     time.Now().Add(180 * 24 * time.Hour),
		AlertDays:    30,
		IsRevoked:    true,
		RevokedAt:    &revoked,
	}
	if err := CheckCertValidity(cert, time.Now()); err != ErrCertExpired {
		t.Errorf("expected ErrCertExpired for revoked cert, got %v", err)
	}
}

func TestCheckCertValidity_OK(t *testing.T) {
	cert := &AS2CertificateEntry{
		SerialNumber: "CERT-004",
		NotBefore:    time.Now().Add(-90 * 24 * time.Hour),
		NotAfter:     time.Now().Add(270 * 24 * time.Hour), // plenty of time
		AlertDays:    30,
		IsRevoked:    false,
	}
	if err := CheckCertValidity(cert, time.Now()); err != nil {
		t.Errorf("unexpected error for valid cert: %v", err)
	}
}
