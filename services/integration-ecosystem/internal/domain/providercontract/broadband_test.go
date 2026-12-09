package providercontract

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Tests for the canonical fixed-broadband contract (issue #69, stage 2).
//
// Fixture identifiers below are synthetic. None is a real supplier account,
// closed user group, reseller, billing account or catalogue code.

func validOpenreach() OpenreachAddressRef {
	return OpenreachAddressRef{NADID: "A00000000001", DistrictCode: "ZZ", UPRN: "100000000001"}
}

func validSite() SiteAddressRef { return SiteAddressRef{SiteAddressID: "R00000000001"} }

func tm(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func validOrder() *OrderSubmitRequest {
	completion := tm("2030-01-07T08:00:00Z")
	return &OrderSubmitRequest{
		IdempotencyKey:     "idem_bb_order_1",
		OrderReference:     "ord_bb_1",
		ProductOfferingRef: "zn.broadband.fibre-80",
		AddOnOfferingRefs:  []string{"zn.broadband.router", "zn.broadband.line-option"},
		BillingReference:   "zn.billing.ref-1",
		SiteAddress:        validSite(),
		OpenreachAddress:   validOpenreach(),
		Appointment:        &AppointmentRef{AppointmentID: "APPT-1", Start: tm("2030-01-07T08:00:00Z")},
		CustomerContactRef: "contact_1",
		AccessTechnology:   AccessSOGEA,
		LineType:           LineNew,
		EndUserType:        EndUserResidential,
		ContractTerm:       ContractTerm{Length: 12, Unit: TermMonth},

		RequestedCompletionDate: &completion,
	}
}

func validBooking() *AppointmentBookRequest {
	return &AppointmentBookRequest{
		IdempotencyKey:   "idem_bb_appt_1",
		OpenreachAddress: validOpenreach(),
		AccessTechnology: AccessFTTC,
		LineType:         LineExisting,
		Slot:             AppointmentSlot{SlotID: "S1", Start: tm("2030-01-07T08:00:00Z"), End: tm("2030-01-07T13:00:00Z")},
		DirectoryNumber:  "01000000000",
	}
}

func validRegistration() *AddressRegisterRequest {
	return &AddressRegisterRequest{
		IdempotencyKey: "idem_bb_addr_1",
		Address: PostalAddress{
			BuildingNumber: "1", StreetName: "Example Street", PostTown: "Exampletown",
			Postcode: "ZZ1 1ZZ", CountryCode: "GB",
		},
	}
}

func assertInvalid(t *testing.T, err error, wantInMessage string) {
	t.Helper()
	var canonical *Error
	if !errors.As(err, &canonical) || canonical.Code != ErrCodeInvalidRequest {
		t.Fatalf("got %v, want INVALID_REQUEST", err)
	}
	if canonical.Retryable {
		t.Error("an invalid request must not be retryable")
	}
	if wantInMessage != "" && !strings.Contains(canonical.Message, wantInMessage) {
		t.Errorf("message %q does not mention %q", canonical.Message, wantInMessage)
	}
}

// ─── capability mapping ───────────────────────────────────────────────────────

func TestBroadbandOperationsMapToFixedBroadband(t *testing.T) {
	want := []Operation{
		OpBroadbandAddressSearch, OpBroadbandAddressRegister, OpBroadbandLineAvailability,
		OpBroadbandOfferingQualify, OpBroadbandAppointmentSearch, OpBroadbandAppointmentBook,
		OpBroadbandOrderSubmit,
	}
	if got := BroadbandOperations(); len(got) != len(want) {
		t.Fatalf("BroadbandOperations() = %v, want %d operations", got, len(want))
	}
	for _, op := range want {
		c, err := CapabilityOf(op)
		if err != nil || c != CapabilityFixedBroadband {
			t.Errorf("CapabilityOf(%q) = %q, %v; want FIXED_BROADBAND", op, c, err)
		}
		if IsProvisioning(op) {
			t.Errorf("%q must not be a provisioning (MVNE) operation", op)
		}
		if MutatesProvisioningState(op) {
			t.Errorf("%q must not be classified as an MVNE provisioning-state write", op)
		}
	}
}

// The value must match connector_type FIXED_BROADBAND (migration 000027), or no
// connector would ever resolve for the capability.
func TestFixedBroadbandCapabilityMatchesTheConnectorType(t *testing.T) {
	if CapabilityFixedBroadband != "FIXED_BROADBAND" {
		t.Fatalf("CapabilityFixedBroadband = %q", CapabilityFixedBroadband)
	}
}

// Adding broadband changes nothing for the existing MVNE operations.
func TestExistingProvisioningClassificationIsUnchanged(t *testing.T) {
	cases := map[Operation]bool{
		OpSubscriberGet: false, OpDeviceGet: false,
		OpSIMActivate: true, OpSubscriberSuspend: true, OpSubscriberRestore: true,
	}
	for op, write := range cases {
		c, err := CapabilityOf(op)
		if err != nil || c != CapabilityProvisioning {
			t.Errorf("CapabilityOf(%q) = %q, %v; want MVNE_PLATFORM", op, c, err)
		}
		if MutatesProvisioningState(op) != write {
			t.Errorf("MutatesProvisioningState(%q) changed", op)
		}
		if IsBroadband(op) {
			t.Errorf("%q must not be a broadband operation", op)
		}
	}
	for _, op := range []Operation{OpPaymentAuthorize, OpTaxCalculate} {
		if IsBroadband(op) {
			t.Errorf("%q must not be a broadband operation", op)
		}
	}
}

// Undocumented supplier operations are not part of the contract.
func TestUndocumentedBroadbandOperationsAreNotDeclared(t *testing.T) {
	for _, op := range []Operation{"broadband.order.get", "broadband.order.status", "broadband.service.test", "broadband.order.cancel"} {
		if IsBroadband(op) {
			t.Errorf("%q is declared but no supplier contract documents it", op)
		}
		if _, err := CapabilityOf(op); err == nil {
			t.Errorf("CapabilityOf(%q) should be refused", op)
		}
	}
}

// ─── operation classification, idempotency and retry metadata ─────────────────

func TestBroadbandOperationClassification(t *testing.T) {
	cases := []struct {
		op          Operation
		effect      SideEffect
		idempotency bool
		autoRetry   bool
	}{
		{OpBroadbandAddressSearch, SideEffectNone, false, true},
		{OpBroadbandAddressRegister, SideEffectWrite, true, false},
		{OpBroadbandLineAvailability, SideEffectNone, false, true},
		// A search, but a POST whose lack of effect the supplier has not
		// confirmed: dispatched as a read, never retried automatically.
		{OpBroadbandAppointmentSearch, SideEffectNone, false, false},
		{OpBroadbandAppointmentBook, SideEffectWrite, true, false},
		{OpBroadbandOrderSubmit, SideEffectWrite, true, false},
		// Qualification is not confirmed either way: no mandatory key, no
		// automatic retry, and not a read.
		{OpBroadbandOfferingQualify, SideEffectUnconfirmed, false, false},
	}
	for _, tc := range cases {
		spec, ok := BroadbandSpec(tc.op)
		if !ok {
			t.Errorf("no spec for %q", tc.op)
			continue
		}
		if spec.Operation != tc.op || spec.Capability != CapabilityFixedBroadband {
			t.Errorf("%q: spec identity = %+v", tc.op, spec)
		}
		if spec.SideEffect != tc.effect {
			t.Errorf("%q: side effect = %s, want %s", tc.op, spec.SideEffect, tc.effect)
		}
		if spec.RequiresIdempotencyKey != tc.idempotency {
			t.Errorf("%q: requires idempotency = %v, want %v", tc.op, spec.RequiresIdempotencyKey, tc.idempotency)
		}
		if spec.AutoRetrySafe != tc.autoRetry {
			t.Errorf("%q: auto-retry safe = %v, want %v", tc.op, spec.AutoRetrySafe, tc.autoRetry)
		}
		if spec.IsRead() != (tc.effect == SideEffectNone) {
			t.Errorf("%q: IsRead() = %v", tc.op, spec.IsRead())
		}
	}
}

// Invariant: nothing that can have an effect is auto-retried, and every write
// requires a key.
func TestNoEffectfulBroadbandOperationIsAutoRetried(t *testing.T) {
	for _, op := range BroadbandOperations() {
		spec, _ := BroadbandSpec(op)
		if spec.AutoRetrySafe && spec.SideEffect != SideEffectNone {
			t.Errorf("%q has side effect %s but is marked auto-retry safe", op, spec.SideEffect)
		}
		if spec.SideEffect == SideEffectWrite && !spec.RequiresIdempotencyKey {
			t.Errorf("write %q does not require an idempotency key", op)
		}
	}
}

func TestWritesAreRefusedWithoutAnIdempotencyKey(t *testing.T) {
	reg := validRegistration()
	reg.IdempotencyKey = "  "
	assertInvalid(t, reg.Validate(), "idempotency_key is required for broadband.address.register")

	book := validBooking()
	book.IdempotencyKey = ""
	assertInvalid(t, book.Validate(), "idempotency_key is required for broadband.appointment.book")

	order := validOrder()
	order.IdempotencyKey = ""
	assertInvalid(t, order.Validate(), "idempotency_key is required for broadband.order.submit")
}

func TestQualificationDoesNotRequireAnIdempotencyKey(t *testing.T) {
	req := &OfferingQualifyRequest{OpenreachAddress: validOpenreach()}
	if err := req.Validate(); err != nil {
		t.Fatalf("qualification without a key: %v", err)
	}
	req.IdempotencyKey = "idem_optional"
	if err := req.Validate(); err != nil {
		t.Fatalf("qualification with an optional key: %v", err)
	}
}

func TestReadsDoNotRequireAnIdempotencyKey(t *testing.T) {
	reads := []interface{ Validate() error }{
		&AddressSearchRequest{Postcode: "ZZ1 1ZZ"},
		&LineAvailabilityRequest{OpenreachAddress: validOpenreach()},
		&AppointmentSearchRequest{OpenreachAddress: validOpenreach(), AccessTechnology: AccessFTTP,
			LineType: LineNew, EarliestStart: tm("2030-01-01T09:00:00Z")},
	}
	for _, r := range reads {
		if err := r.Validate(); err != nil {
			t.Errorf("%T: %v", r, err)
		}
	}
}

// ─── NAD versus site address ──────────────────────────────────────────────────

func TestOpenreachAndSiteAddressReferencesAreSeparate(t *testing.T) {
	// The types are distinct and carry no field in common, so neither can be
	// assigned to the other.
	if reflect.TypeOf(OpenreachAddressRef{}) == reflect.TypeOf(SiteAddressRef{}) {
		t.Fatal("OpenreachAddressRef and SiteAddressRef must be distinct types")
	}

	// Each is required on its own terms.
	assertInvalid(t, OpenreachAddressRef{DistrictCode: "ZZ"}.Validate(), "openreach_address.nad_id is required")
	assertInvalid(t, SiteAddressRef{SiteAddressID: "  "}.Validate(), "site_address.site_address_id is required")
	assertInvalid(t, SiteAddressRef{SiteAddressID: "R0000 0001"}.Validate(), "site_address.site_address_id must not contain whitespace")
}

// The A/R prefixes come from the supplier's samples and are unconfirmed, so an
// identifier is never refused for its prefix alone.
func TestAddressIdentifiersAreNotRejectedForTheirPrefix(t *testing.T) {
	for _, nad := range []string{"A00000000001", "R00000000001", "N12345", "00000000001", "a00000000001"} {
		if err := (OpenreachAddressRef{NADID: nad, DistrictCode: "ZZ"}).Validate(); err != nil {
			t.Errorf("NAD %q refused: %v", nad, err)
		}
	}
	for _, id := range []string{"R00000000001", "A00000000001", "S12345", "00000000001", "r00000000001"} {
		if err := (SiteAddressRef{SiteAddressID: id}).Validate(); err != nil {
			t.Errorf("site address id %q refused: %v", id, err)
		}
	}
}

// The prefix check survives as an advisory note that never affects validity.
func TestPrefixChecksAreAdvisoryOnly(t *testing.T) {
	cases := []struct {
		name     string
		advisory string
		valid    error
		wantNote bool
	}{
		{"NAD with observed prefix", OpenreachAddressRef{NADID: "A00000000001", DistrictCode: "ZZ"}.PrefixAdvisory(), nil, false},
		{"NAD lower-case observed prefix", OpenreachAddressRef{NADID: "a00000000001", DistrictCode: "ZZ"}.PrefixAdvisory(), nil, false},
		{"NAD with other prefix", OpenreachAddressRef{NADID: "R00000000001", DistrictCode: "ZZ"}.PrefixAdvisory(),
			OpenreachAddressRef{NADID: "R00000000001", DistrictCode: "ZZ"}.Validate(), true},
		{"empty NAD has no advisory", OpenreachAddressRef{}.PrefixAdvisory(), nil, false},
		{"site with observed prefix", SiteAddressRef{SiteAddressID: "R00000000001"}.PrefixAdvisory(), nil, false},
		{"site with other prefix", SiteAddressRef{SiteAddressID: "A00000000001"}.PrefixAdvisory(),
			SiteAddressRef{SiteAddressID: "A00000000001"}.Validate(), true},
		{"empty site has no advisory", SiteAddressRef{}.PrefixAdvisory(), nil, false},
	}
	for _, tc := range cases {
		if tc.valid != nil {
			t.Errorf("%s: an advisory case must still validate, got %v", tc.name, tc.valid)
		}
		if (tc.advisory != "") != tc.wantNote {
			t.Errorf("%s: advisory = %q, want note=%v", tc.name, tc.advisory, tc.wantNote)
		}
		if tc.advisory != "" && !strings.Contains(tc.advisory, "advisory") {
			t.Errorf("%s: note %q should say it is advisory", tc.name, tc.advisory)
		}
	}
	if note := (SiteAddressRef{SiteAddressID: "A00000000001"}).PrefixAdvisory(); !strings.Contains(note, "site_address.site_address_id") {
		t.Errorf("site advisory %q should name its field", note)
	}
	if note := (OpenreachAddressRef{NADID: "R00000000001"}).PrefixAdvisory(); !strings.Contains(note, "openreach_address.nad_id") {
		t.Errorf("NAD advisory %q should name its field", note)
	}
}

func TestOrderCarriesBothAddressReferencesSeparately(t *testing.T) {
	order := validOrder()
	if err := order.Validate(); err != nil {
		t.Fatalf("valid order: %v", err)
	}

	encoded, err := json.Marshal(order)
	if err != nil {
		t.Fatal(err)
	}
	var generic map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &generic); err != nil {
		t.Fatal(err)
	}
	var site map[string]string
	var openreach map[string]string
	if err := json.Unmarshal(generic["site_address"], &site); err != nil {
		t.Fatalf("site_address: %v", err)
	}
	if err := json.Unmarshal(generic["openreach_address"], &openreach); err != nil {
		t.Fatalf("openreach_address: %v", err)
	}
	if !reflect.DeepEqual(site, map[string]string{"site_address_id": "R00000000001"}) {
		t.Errorf("site_address = %v", site)
	}
	if !reflect.DeepEqual(openreach, map[string]string{"nad_id": "A00000000001", "district_code": "ZZ", "uprn": "100000000001"}) {
		t.Errorf("openreach_address = %v", openreach)
	}

	// Each is required. Supplying one does not stand in for the other.
	noSite := validOrder()
	noSite.SiteAddress = SiteAddressRef{}
	assertInvalid(t, noSite.Validate(), "site_address.site_address_id is required")

	noNAD := validOrder()
	noNAD.OpenreachAddress = OpenreachAddressRef{}
	assertInvalid(t, noNAD.Validate(), "openreach_address.nad_id is required")

	// Prefixes are not enforced, so values outside the sample formats are still
	// accepted, and each keeps its own field on the wire.
	other := validOrder()
	other.SiteAddress = SiteAddressRef{SiteAddressID: "S-SITE-1"}
	other.OpenreachAddress.NADID = "N-NAD-1"
	if err := other.Validate(); err != nil {
		t.Fatalf("order with non-sample identifier formats: %v", err)
	}
	encoded, _ = json.Marshal(other)
	if !strings.Contains(string(encoded), `"site_address":{"site_address_id":"S-SITE-1"}`) ||
		!strings.Contains(string(encoded), `"nad_id":"N-NAD-1"`) {
		t.Errorf("identifiers did not keep their own fields: %s", encoded)
	}
}

func TestOpenreachAddressValidation(t *testing.T) {
	cases := []struct {
		name string
		ref  OpenreachAddressRef
		want string
	}{
		{"valid without UPRN", OpenreachAddressRef{NADID: "A00000000001", DistrictCode: "ZZ"}, ""},
		{"missing NAD", OpenreachAddressRef{DistrictCode: "ZZ"}, "nad_id is required"},
		{"NAD with whitespace", OpenreachAddressRef{NADID: "A0000 0001", DistrictCode: "ZZ"}, "whitespace"},
		{"missing district", OpenreachAddressRef{NADID: "A00000000001"}, "district_code is required"},
		{"non-alpha district", OpenreachAddressRef{NADID: "A00000000001", DistrictCode: "Z1"}, "letters only"},
		{"non-numeric UPRN", OpenreachAddressRef{NADID: "A00000000001", DistrictCode: "ZZ", UPRN: "12A"}, "uprn"},
		{"over-long UPRN", OpenreachAddressRef{NADID: "A00000000001", DistrictCode: "ZZ", UPRN: "1234567890123"}, "uprn"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.ref.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Validate() = %v", err)
				}
				return
			}
			assertInvalid(t, err, tc.want)
		})
	}
}

// Registration returns a site address, never an Openreach reference.
func TestAddressRegistrationReturnsASiteAddress(t *testing.T) {
	field, ok := reflect.TypeOf(AddressRegisterResponse{}).FieldByName("SiteAddress")
	if !ok || field.Type != reflect.TypeOf(SiteAddressRef{}) {
		t.Fatal("AddressRegisterResponse must carry a SiteAddressRef")
	}
	if _, ok := reflect.TypeOf(AddressRegisterResponse{}).FieldByName("OpenreachAddress"); ok {
		t.Fatal("AddressRegisterResponse must not carry an Openreach reference")
	}
}

// ─── required-field validation ────────────────────────────────────────────────

func TestAddressSearchValidation(t *testing.T) {
	assertInvalid(t, (&AddressSearchRequest{Postcode: " "}).Validate(), "postcode is required")
}

func TestAddressRegistrationValidation(t *testing.T) {
	if err := validRegistration().Validate(); err != nil {
		t.Fatalf("valid registration: %v", err)
	}
	mutate := map[string]func(*AddressRegisterRequest){
		"address.postcode is required":    func(r *AddressRegisterRequest) { r.Address.Postcode = "" },
		"address.street_name is required": func(r *AddressRegisterRequest) { r.Address.StreetName = "" },
		"address.post_town is required":   func(r *AddressRegisterRequest) { r.Address.PostTown = "" },
		"building_number or":              func(r *AddressRegisterRequest) { r.Address.BuildingNumber = "" },
		"ISO 3166-1 alpha-2":              func(r *AddressRegisterRequest) { r.Address.CountryCode = "UK1" },
		"uppercase ISO 3166-1":            func(r *AddressRegisterRequest) { r.Address.CountryCode = "gb" },
	}
	for want, m := range mutate {
		r := validRegistration()
		m(r)
		assertInvalid(t, r.Validate(), want)
	}
	// A building name alone is enough.
	r := validRegistration()
	r.Address.BuildingNumber, r.Address.BuildingName = "", "Example House"
	if err := r.Validate(); err != nil {
		t.Errorf("building name only: %v", err)
	}
}

func TestQualificationValidation(t *testing.T) {
	assertInvalid(t, (&OfferingQualifyRequest{}).Validate(), "nad_id is required")
	assertInvalid(t, (&OfferingQualifyRequest{OpenreachAddress: validOpenreach(),
		AvailableOnly: true, IncludeUnavailabilityReasons: true}).Validate(), "cannot both be set")
}

func TestAppointmentSearchValidation(t *testing.T) {
	base := func() *AppointmentSearchRequest {
		return &AppointmentSearchRequest{OpenreachAddress: validOpenreach(), AccessTechnology: AccessSOGEA,
			LineType: LineNew, EarliestStart: tm("2030-01-01T09:00:00Z")}
	}
	r := base()
	r.AccessTechnology = AccessUnknown
	assertInvalid(t, r.Validate(), "access_technology")
	r = base()
	r.AccessTechnology = "SOGEA New Line"
	assertInvalid(t, r.Validate(), "access_technology")
	r = base()
	r.LineType = ""
	assertInvalid(t, r.Validate(), "line_type")
	r = base()
	r.EarliestStart = time.Time{}
	assertInvalid(t, r.Validate(), "earliest_start")
	r = base()
	r.OpenreachAddress.DistrictCode = ""
	assertInvalid(t, r.Validate(), "district_code")
}

func TestAppointmentBookingValidation(t *testing.T) {
	if err := validBooking().Validate(); err != nil {
		t.Fatalf("valid booking: %v", err)
	}
	mutate := map[string]func(*AppointmentBookRequest){
		"slot.start and slot.end are required": func(r *AppointmentBookRequest) { r.Slot.End = time.Time{} },
		"slot.end must be after slot.start":    func(r *AppointmentBookRequest) { r.Slot.End = r.Slot.Start },
		"directory_number must be digits":      func(r *AppointmentBookRequest) { r.DirectoryNumber = "01000-000" },
		"line_type":                            func(r *AppointmentBookRequest) { r.LineType = "MIGRATE" },
		"nad_id is required":                   func(r *AppointmentBookRequest) { r.OpenreachAddress.NADID = "" },
	}
	for want, m := range mutate {
		r := validBooking()
		m(r)
		assertInvalid(t, r.Validate(), want)
	}
}

func TestOrderValidation(t *testing.T) {
	mutate := map[string]func(*OrderSubmitRequest){
		"order_reference is required":      func(r *OrderSubmitRequest) { r.OrderReference = "" },
		"product_offering_ref is required": func(r *OrderSubmitRequest) { r.ProductOfferingRef = "" },
		"add_on_offering_refs[1] is empty": func(r *OrderSubmitRequest) { r.AddOnOfferingRefs[1] = " " },
		"duplicates the main offering":     func(r *OrderSubmitRequest) { r.AddOnOfferingRefs[0] = r.ProductOfferingRef },
		"is repeated": func(r *OrderSubmitRequest) {
			r.AddOnOfferingRefs[1] = r.AddOnOfferingRefs[0]
		},
		"billing_reference is required":    func(r *OrderSubmitRequest) { r.BillingReference = "" },
		"customer_contact_ref is required": func(r *OrderSubmitRequest) { r.CustomerContactRef = "" },
		"appointment.appointment_id":       func(r *OrderSubmitRequest) { r.Appointment.AppointmentID = "" },
		"appointment.start":                func(r *OrderSubmitRequest) { r.Appointment.Start = time.Time{} },
		"access_technology":                func(r *OrderSubmitRequest) { r.AccessTechnology = "" },
		"end_user_type":                    func(r *OrderSubmitRequest) { r.EndUserType = "CONSUMER" },
		"contract_term.length":             func(r *OrderSubmitRequest) { r.ContractTerm.Length = 0 },
		"contract_term.unit":               func(r *OrderSubmitRequest) { r.ContractTerm.Unit = "YEAR" },
	}
	for want, m := range mutate {
		r := validOrder()
		m(r)
		assertInvalid(t, r.Validate(), want)
	}

	// An order with no engineer visit and no completion preference is valid.
	r := validOrder()
	r.Appointment, r.RequestedCompletionDate, r.AddOnOfferingRefs = nil, nil, nil
	if err := r.Validate(); err != nil {
		t.Errorf("order without appointment: %v", err)
	}
}

// ─── JSON ─────────────────────────────────────────────────────────────────────

// Every request and response round-trips through JSON unchanged.
func TestBroadbandTypesRoundTripThroughJSON(t *testing.T) {
	values := []any{
		&AddressSearchRequest{Postcode: "ZZ1 1ZZ", FuzzyMatch: true, IncludeTechnologyMarkers: true},
		&AddressSearchResponse{Candidates: []AddressCandidate{{
			OpenreachAddress: validOpenreach(),
			Address:          PostalAddress{BuildingNumber: "1", StreetName: "Example Street", PostTown: "Exampletown", Postcode: "ZZ1 1ZZ"},
			PremisesType:     "RESIDENTIAL", ExchangeGroupCode: "XXXXXXX",
			TechnologyMarkers: []AccessTechnology{AccessFTTC, AccessSOGEA},
		}}},
		validRegistration(),
		&AddressRegisterResponse{SiteAddress: validSite(), Address: validRegistration().Address},
		&LineAvailabilityRequest{OpenreachAddress: validOpenreach()},
		&LineAvailabilityResponse{OpenreachAddress: validOpenreach(), Technologies: []TechnologyAvailability{
			{Technology: AccessFTTC, Available: CapableYes}, {Technology: AccessADSL, Available: CapableNo},
		}},
		&OfferingQualifyRequest{OpenreachAddress: validOpenreach(), ProductFamilyRef: "zn.family.broadband",
			IncludeAlternatives: true, IncludeUnavailabilityReasons: true},
		&OfferingQualifyResponse{QualificationReference: "Q-1", State: QualificationComplete, Offerings: []QualifiedOffering{{
			ProductOfferingRef: "zn.broadband.fibre-80", AccessTechnology: AccessSOGEA,
			AdvertisedDownloadKbps: 500, AdvertisedUploadKbps: 500, Availability: CapableNo,
			UnavailabilityReasons: []UnavailabilityReason{{Code: UnavailabilityUnspecified, Description: "x", ProviderCode: "P1"}},
		}}},
		&AppointmentSearchRequest{OpenreachAddress: validOpenreach(), AccessTechnology: AccessFTTP, LineType: LineNew,
			ProductOfferingRef: "zn.broadband.fibre-80", EarliestStart: tm("2030-01-01T09:00:00Z")},
		&AppointmentSearchResponse{Slots: []AppointmentSlot{validBooking().Slot}},
		validBooking(),
		&AppointmentBookingResult{Appointment: AppointmentRef{AppointmentID: "APPT-1", Start: tm("2030-01-07T08:00:00Z")},
			Window: validBooking().Slot, State: AppointmentConfirmed, Confirmed: true, ProviderReference: "APPT-1"},
		validOrder(),
		&OrderSubmitResponse{OrderReference: "ord_bb_1", ProviderOrderReference: "PO-1", State: OrderAcknowledged,
			Accepted: true, RequestedCompletionDate: validOrder().RequestedCompletionDate},
		OperationSpec{Operation: OpBroadbandOrderSubmit, Capability: CapabilityFixedBroadband,
			SideEffect: SideEffectWrite, RequiresIdempotencyKey: true},
	}
	for _, v := range values {
		encoded, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%T marshal: %v", v, err)
		}
		decoded := reflect.New(reflect.TypeOf(v)).Interface()
		if err := json.Unmarshal(encoded, decoded); err != nil {
			t.Fatalf("%T unmarshal: %v", v, err)
		}
		if got := reflect.ValueOf(decoded).Elem().Interface(); !reflect.DeepEqual(got, v) {
			t.Errorf("%T did not round-trip:\n got %#v\nwant %#v", v, got, v)
		}
	}
}

// The wire names are canonical snake_case and the request decodes from a
// caller-written document.
func TestOrderDecodesFromCanonicalJSON(t *testing.T) {
	doc := `{
		"idempotency_key": "idem_bb_order_1",
		"order_reference": "ord_bb_1",
		"product_offering_ref": "zn.broadband.fibre-80",
		"add_on_offering_refs": ["zn.broadband.router"],
		"billing_reference": "zn.billing.ref-1",
		"site_address": {"site_address_id": "R00000000001"},
		"openreach_address": {"nad_id": "A00000000001", "district_code": "ZZ"},
		"appointment": {"appointment_id": "APPT-1", "start": "2030-01-07T08:00:00Z"},
		"customer_contact_ref": "contact_1",
		"access_technology": "FTTP",
		"line_type": "NEW",
		"end_user_type": "BUSINESS",
		"contract_term": {"length": 24, "unit": "MONTH"}
	}`
	var r OrderSubmitRequest
	if err := json.Unmarshal([]byte(doc), &r); err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(); err != nil {
		t.Fatalf("decoded order invalid: %v", err)
	}
	if r.SiteAddress.SiteAddressID != "R00000000001" || r.OpenreachAddress.NADID != "A00000000001" {
		t.Errorf("addresses decoded wrongly: %+v / %+v", r.SiteAddress, r.OpenreachAddress)
	}
	if r.Appointment == nil || !r.Appointment.Start.Equal(tm("2030-01-07T08:00:00Z")) {
		t.Errorf("appointment decoded wrongly: %+v", r.Appointment)
	}
}

// No supplier vocabulary, account or catalogue field is part of the canonical
// wire format. A field like these would make a tenant's request carry a
// supplier account and tie it to that supplier.
func TestBroadbandWireFormatCarriesNoSupplierFields(t *testing.T) {
	encoded, _ := json.Marshal([]any{validOrder(), validBooking(), validRegistration(),
		&OfferingQualifyRequest{OpenreachAddress: validOpenreach()}})
	lower := strings.ToLower(string(encoded))
	for _, leak := range []string{
		"cug", "reseller", "relatedparty", "@type", "@referredtype", "productcharacteristic",
		"att_rt_", "productoffering\"", "billingaccount", "besappointment", "externalid",
		"givenname", "familyname", "email", "tracking",
	} {
		if strings.Contains(lower, leak) {
			t.Errorf("canonical JSON contains supplier or personal field %q: %s", leak, encoded)
		}
	}
}
