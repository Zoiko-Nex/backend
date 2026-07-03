package exemption

import (
	"errors"
	"testing"
	"time"
)

func ptrTime(t time.Time) *time.Time { return &t }

func TestExemption_Validate(t *testing.T) {
	tests := []struct {
		name    string
		e       Exemption
		wantErr error
	}{
		{
			name: "valid",
			e: Exemption{
				TenantID:         "t1",
				CustomerID:       "c1",
				JurisdictionCode: "US-CA",
				CertificateRef:   "cert-1",
			},
			wantErr: nil,
		},
		{
			name:    "missing tenant",
			e:       Exemption{CustomerID: "c1", JurisdictionCode: "US-CA", CertificateRef: "cert-1"},
			wantErr: ErrMissingTenantID,
		},
		{
			name:    "missing customer",
			e:       Exemption{TenantID: "t1", JurisdictionCode: "US-CA", CertificateRef: "cert-1"},
			wantErr: ErrMissingCustomer,
		},
		{
			name:    "missing jurisdiction",
			e:       Exemption{TenantID: "t1", CustomerID: "c1", CertificateRef: "cert-1"},
			wantErr: ErrMissingJurisdiction,
		},
		{
			name:    "missing certificate",
			e:       Exemption{TenantID: "t1", CustomerID: "c1", JurisdictionCode: "US-CA"},
			wantErr: ErrMissingCertificate,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.e.Validate()
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Validate() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestExemption_Create(t *testing.T) {
	t.Run("valid create sets fields and defaults", func(t *testing.T) {
		e := &Exemption{}
		validTo := time.Now().Add(24 * time.Hour)
		before := time.Now().UTC()
		err := e.Create("exm_1", "t1", "b1", "cust_1", "US-CA", "TELECOM_USAGE", "cert-ref", "resale", "admin_1", &validTo)
		after := time.Now().UTC()

		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if e.ID != "exm_1" || e.TenantID != "t1" || e.BrandID != "b1" || e.CustomerID != "cust_1" {
			t.Errorf("basic fields not set correctly: %+v", e)
		}
		if e.Status != StatusActive {
			t.Errorf("expected status ACTIVE, got %s", e.Status)
		}
		if e.DataResidencyRegion != "us-east-1" {
			t.Errorf("expected default residency region, got %s", e.DataResidencyRegion)
		}
		if e.Version != 1 {
			t.Errorf("expected version 1, got %d", e.Version)
		}
		if e.ValidFrom.Before(before) || e.ValidFrom.After(after) {
			t.Errorf("ValidFrom %v not within [%v,%v]", e.ValidFrom, before, after)
		}
		if e.ValidTo == nil || !e.ValidTo.Equal(validTo) {
			t.Errorf("ValidTo not set correctly")
		}
		if e.CreatedBy != "admin_1" || e.UpdatedBy != "admin_1" {
			t.Errorf("audit fields not set correctly")
		}
	})

	t.Run("preserves explicitly set residency region", func(t *testing.T) {
		e := &Exemption{DataResidencyRegion: "eu-west-1"}
		if err := e.Create("exm_2", "t1", "b1", "cust_1", "US-CA", "", "cert-ref", "", "admin", nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if e.DataResidencyRegion != "eu-west-1" {
			t.Errorf("expected preserved residency region, got %s", e.DataResidencyRegion)
		}
	})

	t.Run("invalid fields surface validation error", func(t *testing.T) {
		e := &Exemption{}
		err := e.Create("exm_3", "", "b1", "cust_1", "US-CA", "", "cert-ref", "", "admin", nil)
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("nil validTo means open-ended exemption", func(t *testing.T) {
		e := &Exemption{}
		if err := e.Create("exm_4", "t1", "b1", "cust_1", "US-CA", "", "cert-ref", "", "admin", nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if e.ValidTo != nil {
			t.Errorf("expected nil ValidTo, got %v", e.ValidTo)
		}
	})
}

func TestExemption_Revoke(t *testing.T) {
	t.Run("active can be revoked", func(t *testing.T) {
		e := &Exemption{Status: StatusActive}
		if err := e.Revoke("admin_2"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if e.Status != StatusRevoked {
			t.Errorf("expected REVOKED, got %s", e.Status)
		}
		if e.UpdatedBy != "admin_2" {
			t.Errorf("expected UpdatedBy set, got %s", e.UpdatedBy)
		}
	})

	t.Run("already revoked cannot be revoked again", func(t *testing.T) {
		e := &Exemption{Status: StatusRevoked}
		err := e.Revoke("admin_2")
		if !errors.Is(err, ErrInvalidState) {
			t.Fatalf("expected ErrInvalidState, got %v", err)
		}
	})

	t.Run("expired cannot be revoked", func(t *testing.T) {
		e := &Exemption{Status: StatusExpired}
		err := e.Revoke("admin_2")
		if !errors.Is(err, ErrInvalidState) {
			t.Fatalf("expected ErrInvalidState, got %v", err)
		}
	})
}

func TestExemption_IsValidFor(t *testing.T) {
	now := time.Now().UTC()
	past := now.Add(-24 * time.Hour)
	future := now.Add(24 * time.Hour)

	tests := []struct {
		name             string
		e                Exemption
		jurisdictionCode string
		taxCategory      string
		at               time.Time
		want             bool
	}{
		{
			name: "active, matching jurisdiction, no category restriction, within window",
			e: Exemption{
				Status:           StatusActive,
				JurisdictionCode: "US-CA",
				TaxCategory:      "",
				ValidFrom:        past,
				ValidTo:          &future,
			},
			jurisdictionCode: "US-CA",
			taxCategory:      "TELECOM_USAGE",
			at:               now,
			want:             true,
		},
		{
			name: "revoked is never valid",
			e: Exemption{
				Status:           StatusRevoked,
				JurisdictionCode: "US-CA",
				ValidFrom:        past,
			},
			jurisdictionCode: "US-CA",
			taxCategory:      "TELECOM_USAGE",
			at:               now,
			want:             false,
		},
		{
			name: "expired status is never valid regardless of dates",
			e: Exemption{
				Status:           StatusExpired,
				JurisdictionCode: "US-CA",
				ValidFrom:        past,
				ValidTo:          &future,
			},
			jurisdictionCode: "US-CA",
			taxCategory:      "TELECOM_USAGE",
			at:               now,
			want:             false,
		},
		{
			name: "jurisdiction mismatch",
			e: Exemption{
				Status:           StatusActive,
				JurisdictionCode: "US-CA",
				ValidFrom:        past,
			},
			jurisdictionCode: "US-NY",
			taxCategory:      "TELECOM_USAGE",
			at:               now,
			want:             false,
		},
		{
			name: "category-specific exemption matches same category",
			e: Exemption{
				Status:           StatusActive,
				JurisdictionCode: "US-CA",
				TaxCategory:      "TELECOM_USAGE",
				ValidFrom:        past,
			},
			jurisdictionCode: "US-CA",
			taxCategory:      "TELECOM_USAGE",
			at:               now,
			want:             true,
		},
		{
			name: "category-specific exemption does not match different category",
			e: Exemption{
				Status:           StatusActive,
				JurisdictionCode: "US-CA",
				TaxCategory:      "TELECOM_USAGE",
				ValidFrom:        past,
			},
			jurisdictionCode: "US-CA",
			taxCategory:      "DATA_ROAMING",
			at:               now,
			want:             false,
		},
		{
			name: "before valid_from is not valid",
			e: Exemption{
				Status:           StatusActive,
				JurisdictionCode: "US-CA",
				ValidFrom:        future,
			},
			jurisdictionCode: "US-CA",
			taxCategory:      "TELECOM_USAGE",
			at:               now,
			want:             false,
		},
		{
			name: "exactly at valid_from boundary is valid",
			e: Exemption{
				Status:           StatusActive,
				JurisdictionCode: "US-CA",
				ValidFrom:        now,
			},
			jurisdictionCode: "US-CA",
			taxCategory:      "TELECOM_USAGE",
			at:               now,
			want:             true,
		},
		{
			name: "after valid_to is not valid",
			e: Exemption{
				Status:           StatusActive,
				JurisdictionCode: "US-CA",
				ValidFrom:        past,
				ValidTo:          &past,
			},
			jurisdictionCode: "US-CA",
			taxCategory:      "TELECOM_USAGE",
			at:               now,
			want:             false,
		},
		{
			name: "exactly at valid_to boundary is valid (inclusive)",
			e: Exemption{
				Status:           StatusActive,
				JurisdictionCode: "US-CA",
				ValidFrom:        past,
				ValidTo:          &now,
			},
			jurisdictionCode: "US-CA",
			taxCategory:      "TELECOM_USAGE",
			at:               now,
			want:             true,
		},
		{
			name: "nil valid_to means open-ended, still valid far in future",
			e: Exemption{
				Status:           StatusActive,
				JurisdictionCode: "US-CA",
				ValidFrom:        past,
				ValidTo:          nil,
			},
			jurisdictionCode: "US-CA",
			taxCategory:      "TELECOM_USAGE",
			at:               now.Add(1000 * 24 * time.Hour),
			want:             true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.e.IsValidFor(tt.jurisdictionCode, tt.taxCategory, tt.at)
			if got != tt.want {
				t.Errorf("IsValidFor() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestExemption_OverlappingExemptions verifies that two exemptions covering the
// same customer/jurisdiction but different tax categories, or the same category
// via distinct certificates, do not interfere with each other's independent
// applicability checks (the repository's FindActiveFor decides precedence; the
// domain method itself must remain a pure, independent predicate per record).
func TestExemption_OverlappingExemptions(t *testing.T) {
	now := time.Now().UTC()
	past := now.Add(-time.Hour)

	general := Exemption{
		ID:               "exm_general",
		Status:           StatusActive,
		JurisdictionCode: "US-CA",
		TaxCategory:      "", // applies to all categories
		ValidFrom:        past,
	}
	specific := Exemption{
		ID:               "exm_specific",
		Status:           StatusActive,
		JurisdictionCode: "US-CA",
		TaxCategory:      "TELECOM_USAGE",
		ValidFrom:        past,
	}

	if !general.IsValidFor("US-CA", "TELECOM_USAGE", now) {
		t.Errorf("expected general exemption to cover TELECOM_USAGE")
	}
	if !general.IsValidFor("US-CA", "DATA_ROAMING", now) {
		t.Errorf("expected general exemption to cover DATA_ROAMING too")
	}
	if !specific.IsValidFor("US-CA", "TELECOM_USAGE", now) {
		t.Errorf("expected specific exemption to cover its own category")
	}
	if specific.IsValidFor("US-CA", "DATA_ROAMING", now) {
		t.Errorf("specific exemption must not cover unrelated category")
	}
}
