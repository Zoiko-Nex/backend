package mapping

import (
	"errors"
	"testing"
)

func definition() Definition {
	return Definition{
		MappingID:  "map-1",
		Name:       "nexus-plans",
		Version:    "v1",
		CreatedBy:  "ops.alice@zoikogroup.com",
		EntryCount: 3,
	}
}

// TestAuthorCannotRegisterTheirOwnMapping is INT-MON-006 applied to mappings.
//
// A plan mapping decides what a subscriber is billed for, which makes it a
// financial mapping — so the person who wrote it does not attest it is fit for
// production. Enforced here rather than by convention, because the alternative is
// one person doing both and nobody noticing until a wrong plan reaches an invoice.
func TestAuthorCannotRegisterTheirOwnMapping(t *testing.T) {
	d := definition()

	if err := CanRegister(d, d.CreatedBy, ""); !errors.Is(err, ErrSelfRegistration) {
		t.Fatalf("the author registered their own mapping: %v", err)
	}
	// Case and surrounding whitespace must not defeat it.
	for _, variant := range []string{"OPS.ALICE@ZOIKOGROUP.COM", "  ops.alice@zoikogroup.com  "} {
		if err := CanRegister(d, variant, ""); !errors.Is(err, ErrSelfRegistration) {
			t.Errorf("%q defeated the self-registration check", variant)
		}
	}
	if err := CanRegister(d, "ops.bob@zoikogroup.com", ""); err != nil {
		t.Fatalf("a second identity was refused: %v", err)
	}
}

// TestEmptyMappingCannotBeRegistered. A registered mapping with no entries
// resolves nothing while claiming to be production-ready, which is worse than an
// unregistered one because the readiness report would count it.
func TestEmptyMappingCannotBeRegistered(t *testing.T) {
	d := definition()
	d.EntryCount = 0

	if err := CanRegister(d, "ops.bob@zoikogroup.com", ""); !errors.Is(err, ErrEmptyMapping) {
		t.Fatalf("want ErrEmptyMapping, got %v", err)
	}
}

// TestRegistrationMustBeAttributable. is_registered is an assertion; an assertion
// with no author is decoration. The database enforces the same thing with a CHECK
// constraint.
func TestRegistrationMustBeAttributable(t *testing.T) {
	d := definition()
	for _, registrar := range []string{"", "   ", "unknown"} {
		if err := CanRegister(d, registrar, ""); err == nil {
			t.Errorf("registrar %q was accepted", registrar)
		}
	}
}

// TestAlreadyRegisteredIsRefused. Registering again would replace one attribution
// with another and lose the first, which is the record of who actually reviewed
// it.
func TestAlreadyRegisteredIsRefused(t *testing.T) {
	d := definition()
	d.IsRegistered = true

	if err := CanRegister(d, "ops.carol@zoikogroup.com", ""); !errors.Is(err, ErrAlreadyRegistered) {
		t.Fatalf("want ErrAlreadyRegistered, got %v", err)
	}
}

// TestRegistrationChecksAreOrderedByConsequence: being already registered is
// reported before the self-registration rule, because it is the more useful
// answer — a caller told "you cannot register your own mapping" about a mapping
// that is already registered would go looking for a second approver they do not
// need.
func TestRegistrationChecksAreOrderedByConsequence(t *testing.T) {
	d := definition()
	d.IsRegistered = true

	if err := CanRegister(d, d.CreatedBy, ""); !errors.Is(err, ErrAlreadyRegistered) {
		t.Fatalf("want ErrAlreadyRegistered to win over ErrSelfRegistration, got %v", err)
	}
}

// TestEntryValidation. An entry missing either side maps nothing; an unrecognised
// kind would sit in the table unreachable by any resolver.
func TestEntryValidation(t *testing.T) {
	valid := Entry{Kind: KindPlan, CanonicalValue: "prod_unlimited", ProviderValue: "TMO_UNL_50"}
	if err := valid.Validate(); err != nil {
		t.Fatalf("a complete entry was refused: %v", err)
	}

	cases := map[string]Entry{
		"no kind":            {CanonicalValue: "a", ProviderValue: "b"},
		"unknown kind":       {Kind: "SOMETHING_ELSE", CanonicalValue: "a", ProviderValue: "b"},
		"no canonical value": {Kind: KindPlan, ProviderValue: "b"},
		"no provider value":  {Kind: KindPlan, CanonicalValue: "a"},
		"whitespace only":    {Kind: KindPlan, CanonicalValue: "   ", ProviderValue: "b"},
	}
	for name, entry := range cases {
		t.Run(name, func(t *testing.T) {
			if err := entry.Validate(); err == nil {
				t.Error("accepted")
			}
		})
	}
}

// TestEveryKindIsValidatable. A kind the domain declares but does not accept
// would be usable in a request and rejected on save.
func TestEveryKindIsValidatable(t *testing.T) {
	for _, kind := range []Kind{KindPlan, KindFeature, KindBillingCode, KindStatus, KindResultCode} {
		entry := Entry{Kind: kind, CanonicalValue: "a", ProviderValue: "b"}
		if err := entry.Validate(); err != nil {
			t.Errorf("%s is declared but not accepted: %v", kind, err)
		}
	}
}

// TestSuperAdminOverrideLiftsOnlyTheSelfRegistrationRule. A reason lets the
// author register their own mapping; it does not register an empty one or
// register twice.
func TestSuperAdminOverrideLiftsOnlyTheSelfRegistrationRule(t *testing.T) {
	d := definition()
	if err := CanRegister(d, d.CreatedBy, "   "); !errors.Is(err, ErrSelfRegistration) {
		t.Fatalf("a blank reason lifted the rule: %v", err)
	}
	if err := CanRegister(d, d.CreatedBy, "Only super-admin on the platform today"); err != nil {
		t.Fatalf("the override was refused: %v", err)
	}
	empty := d
	empty.EntryCount = 0
	if err := CanRegister(empty, d.CreatedBy, "Only super-admin on the platform today"); !errors.Is(err, ErrEmptyMapping) {
		t.Errorf("the override registered an empty mapping: %v", err)
	}
	done := d
	done.IsRegistered = true
	if err := CanRegister(done, d.CreatedBy, "Only super-admin on the platform today"); !errors.Is(err, ErrAlreadyRegistered) {
		t.Errorf("the override registered twice: %v", err)
	}
}
