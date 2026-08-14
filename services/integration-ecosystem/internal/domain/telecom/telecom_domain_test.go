package telecom

import (
	"testing"
	"time"
)

// §22.3 TAP3/NRTRDE Roaming Validation Tests (INT-TEL-005/006)
func TestValidateRoamingBatch_SequenceGap(t *testing.T) {
	batch := &RoamingBatch{
		BatchID:         "rb-001",
		SequenceNumber:  5, // Got 5, expected 4 → gap
		ExpectedRecords: 100,
		ActualRecords:   100,
		ReceivedAt:      time.Now(),
	}
	if err := ValidateRoamingBatch(batch, 4); err != ErrRoamingSequenceGap {
		t.Errorf("expected ErrRoamingSequenceGap, got %v", err)
	}
}

func TestValidateRoamingBatch_ControlMismatch(t *testing.T) {
	batch := &RoamingBatch{
		BatchID:         "rb-002",
		SequenceNumber:  4,
		ExpectedRecords: 100,
		ActualRecords:   95, // Missing 5 records
		ReceivedAt:      time.Now(),
	}
	if err := ValidateRoamingBatch(batch, 4); err != ErrRoamingControlMismatch {
		t.Errorf("expected ErrRoamingControlMismatch, got %v", err)
	}
}

func TestValidateRoamingBatch_OK(t *testing.T) {
	batch := &RoamingBatch{
		BatchID:         "rb-003",
		SequenceNumber:  4,
		ExpectedRecords: 100,
		ActualRecords:   100,
		ReceivedAt:      time.Now(),
	}
	if err := ValidateRoamingBatch(batch, 4); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

// §22.4 eSIM RSP Activation Code Protection (INT-TEL-009)
func TestValidateESIMProfileStorage_ActivationCodeExposed(t *testing.T) {
	err := ValidateESIMProfileStorage("LPA:1$example.smdp.io$MATCHINGID123", "")
	if err != ErrESIMActivationCodeExposed {
		t.Errorf("expected ErrESIMActivationCodeExposed for raw activation code, got %v", err)
	}
}

func TestValidateESIMProfileStorage_VaultRefOK(t *testing.T) {
	err := ValidateESIMProfileStorage("vault://esim-secrets/tenant/sub-001/activation-code", "vault://esim-secrets/tenant/sub-001/matching-id")
	if err != nil {
		t.Errorf("unexpected error for vault-referenced eSIM secrets: %v", err)
	}
}

func TestValidateESIMProfileStorage_EmptyOK(t *testing.T) {
	if err := ValidateESIMProfileStorage("", ""); err != nil {
		t.Errorf("unexpected error for empty fields: %v", err)
	}
}

// §22.6 MSISDN E.164 Validation (INT-TEL-011)
func TestValidateMSISDN(t *testing.T) {
	tests := []struct {
		msisdn  string
		wantErr bool
	}{
		{"+447911123456", false},
		{"+12025550189", false},
		{"07911123456", true},  // No country code
		{"447911123456", true}, // Missing +
		{"+0123456", true},     // Too short
		{"not-a-number", true},
	}
	for _, tt := range tests {
		err := ValidateMSISDN(tt.msisdn)
		if (err != nil) != tt.wantErr {
			t.Errorf("ValidateMSISDN(%q) error = %v, wantErr %v", tt.msisdn, err, tt.wantErr)
		}
	}
}
