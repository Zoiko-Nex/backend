package externalid

import (
	"errors"
	"testing"
)

func complete() Mapping {
	return Mapping{
		PartnerID:             "44444444-4444-4444-4444-444444444444",
		ExternalResourceType:  "charge",
		ExternalID:            "ch_3PabcXYZ",
		CanonicalResourceType: "Payment",
		CanonicalID:           "pay_0192",
		SourceReference:       "evt_1Nabc",
		MappingVersion:        "stripe-payments-v3",
	}
}

// TestValidateRequiresEveryIdentifyingField is INT-MAP-003: a mapping missing
// any of these resolves to nothing useful and cannot be audited.
func TestValidateRequiresEveryIdentifyingField(t *testing.T) {
	cases := map[string]func(*Mapping){
		"no partner":                 func(m *Mapping) { m.PartnerID = "" },
		"no external resource type":  func(m *Mapping) { m.ExternalResourceType = "" },
		"no external id":             func(m *Mapping) { m.ExternalID = "" },
		"no canonical resource type": func(m *Mapping) { m.CanonicalResourceType = "" },
		"no canonical id":            func(m *Mapping) { m.CanonicalID = "" },
		"whitespace external id":     func(m *Mapping) { m.ExternalID = "   " },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := complete()
			mutate(&m)
			if err := m.Validate(); !errors.Is(err, ErrIncomplete) {
				t.Fatalf("want ErrIncomplete, got %v", err)
			}
		})
	}
}

// TestLineageIsMandatory is INT-MAP-006. A mapping whose provenance is unknown
// cannot be explained months later, which is the whole point of the registry.
func TestLineageIsMandatory(t *testing.T) {
	for name, mutate := range map[string]func(*Mapping){
		"no source reference": func(m *Mapping) { m.SourceReference = "" },
		"no mapping version":  func(m *Mapping) { m.MappingVersion = "" },
	} {
		t.Run(name, func(t *testing.T) {
			m := complete()
			mutate(&m)
			if err := m.Validate(); !errors.Is(err, ErrNoLineage) {
				t.Fatalf("want ErrNoLineage, got %v", err)
			}
		})
	}
}

func TestValidateAcceptsACompleteMapping(t *testing.T) {
	if err := complete().Validate(); err != nil {
		t.Fatalf("a complete mapping was refused: %v", err)
	}
}

// TestCanonicalTargetIsNotRestrictedToTheCommercialChain: INT-MAP-001 allows any
// tenant-owned resource, not only Tenant → Brand → Customer → … → Device.
func TestCanonicalTargetIsNotRestrictedToTheCommercialChain(t *testing.T) {
	for _, resourceType := range []string{"Order", "Invoice", "Payment", "Product", "KYCCase", "Settlement", "Subscriber"} {
		m := complete()
		m.CanonicalResourceType = resourceType
		if err := m.Validate(); err != nil {
			t.Errorf("%s was refused as a canonical target: %v", resourceType, err)
		}
	}
}

// TestSameTargetAs is what separates an idempotent re-registration from the
// INT-MAP-004 conflict, so it has to distinguish the id and the type.
func TestSameTargetAs(t *testing.T) {
	base := complete()

	same := complete()
	if !base.SameTargetAs(same) {
		t.Error("two mappings onto the same canonical resource did not compare equal")
	}

	differentID := complete()
	differentID.CanonicalID = "pay_9999"
	if base.SameTargetAs(differentID) {
		t.Error("a different canonical id compared equal — a conflict would be treated as a replay")
	}

	differentType := complete()
	differentType.CanonicalResourceType = "Refund"
	if base.SameTargetAs(differentType) {
		t.Error("a different canonical resource type compared equal")
	}

	// The external side is deliberately not part of the comparison: it is the
	// lookup key, and by the time this is called it already matched.
	differentSource := complete()
	differentSource.SourceReference = "evt_later"
	if !base.SameTargetAs(differentSource) {
		t.Error("a replay arriving from a later source event was treated as a conflict")
	}
}
