package btwholesale

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

// ─── fixtures ────────────────────────────────────────────────────────────────

// fakeMappings resolves per connector, so a connector only ever sees its own
// entries. Values are test placeholders, not BT account identifiers.
type fakeMappings struct {
	entries map[string]string // connector|KIND|canonical -> provider
	asked   []string
}

func (f *fakeMappings) ResolveForward(_ context.Context, connectorID string, kind dommap.Kind, canonical string) (string, error) {
	k := connectorID + "|" + string(kind) + "|" + canonical
	f.asked = append(f.asked, k)
	if v, ok := f.entries[k]; ok {
		return v, nil
	}
	return "", dommap.ErrNoMapping
}

const testConnector = "bt-conn-1"

func configured() *fakeMappings {
	e := map[string]string{}
	set := func(kind dommap.Kind, canonical, value string) {
		e[testConnector+"|"+string(kind)+"|"+canonical] = value
	}
	set(dommap.KindPlan, "zoiko-fibre-80", "OFFER-MAIN")
	set(dommap.KindPlan, "zoiko-fibre-family", "FAMILY-1")
	set(dommap.KindFeature, "router", "ADDON-ROUTER")
	set(dommap.KindFeature, "static-ip", "ADDON-IP")
	set(dommap.KindBillingCode, "zoiko-billing-1", "BILLACCT-1")
	set(dommap.KindBillingCode, settingCUG, "CUG-TEST")
	set(dommap.KindBillingCode, settingResellerID, "RESELLER-TEST")
	set(dommap.KindBillingCode, settingAppointmentProductFamily, "FAMILY-HDR")
	set(dommap.KindBillingCode, settingAppointmentProductSpec, "SPEC-1")
	set(dommap.KindBillingCode, settingInstallTypePrefix+"existing", "INSTALL-E")
	set(dommap.KindBillingCode, settingInstallTypePrefix+"new", "INSTALL-N")
	return &fakeMappings{entries: e}
}

func bound(m Mappings) *Adapter { return New(m).ForConnector(testConnector).(*Adapter) }

func openreach() pc.OpenreachAddressRef {
	return pc.OpenreachAddressRef{NADID: "A00000000001", DistrictCode: "ZZ"}
}

func ts(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// Contact values are synthetic and distinctive, so a leak is easy to find.
var testContact = pc.SiteContact{GivenName: "Zelda", FamilyName: "Quixote", Email: "zelda.quixote@example.invalid"}

func order() *pc.OrderSubmitRequest {
	completion := ts("2026-01-07T08:00:00Z")
	return &pc.OrderSubmitRequest{
		IdempotencyKey:          "idem-order-1",
		OrderReference:          "ZN-ORDER-1",
		ProductOfferingRef:      "zoiko-fibre-80",
		AddOnOfferingRefs:       []string{"router", "static-ip"},
		BillingReference:        "zoiko-billing-1",
		SiteAddress:             pc.SiteAddressRef{SiteAddressID: "R00000000001"},
		OpenreachAddress:        openreach(),
		Appointment:             &pc.AppointmentRef{AppointmentID: "APPT-1", Start: completion},
		CustomerContactRef:      "contact-ref-1",
		AccessTechnology:        pc.AccessSOGEA,
		LineType:                pc.LineExisting,
		EndUserType:             pc.EndUserResidential,
		ContractTerm:            pc.ContractTerm{Length: 1, Unit: pc.TermMonth},
		RequestedCompletionDate: &completion,
	}
}

func submission() *pc.OrderSubmission {
	return &pc.OrderSubmission{Request: order(), Contact: testContact}
}

func decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("body is not a JSON object: %v\n%s", err, b)
	}
	return m
}

// at walks a decoded body: keys for objects, ints for arrays.
func at(t *testing.T, v any, path ...any) any {
	t.Helper()
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				t.Fatalf("at %v: not an object", path)
			}
			v = m[k]
		case int:
			a, ok := v.([]any)
			if !ok || k >= len(a) {
				t.Fatalf("at %v: not an array long enough", path)
			}
			v = a[k]
		}
	}
	return v
}

func codeOf(t *testing.T, err error) pc.ErrorCode {
	t.Helper()
	var ce *pc.Error
	if !errors.As(err, &ce) {
		t.Fatalf("error %v (%T) is not a canonical error", err, err)
	}
	return ce.Code
}

// ─── catalogue and registration ──────────────────────────────────────────────

func TestCatalogIsValidAndUsesTheDocumentedRoutes(t *testing.T) {
	if err := ValidateCatalog(); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		opAddressSearch:     "GET /common/geographicAddressManagement/v1/geographicAddress",
		opLineAvailability:  "GET /v1/line-availability/line",
		opAddressCreate:     "POST /common/geographicAddressManagement/v1/geographicAddress",
		opQualification:     "POST /hubco/tmf/productOfferingQualification/v4/productOfferingQualification",
		opAppointmentSearch: "POST /common/appointmentManagement/v4/searchTimeSlot",
		opAppointmentCreate: "POST /common/appointmentManagement/v4/appointment",
		opOrderCreate:       "POST /hubco/tmf/productOrderingManagement/v4/productOrder",
	}
	entries := Catalog()
	if len(entries) != len(want) {
		t.Fatalf("catalogue has %d entries, want %d", len(entries), len(want))
	}
	for _, e := range entries {
		if got := e.Method + " " + e.Path; got != want[e.Name] {
			t.Errorf("%s = %q, want %q", e.Name, got, want[e.Name])
		}
	}
	// Reads first, for certification order.
	if !entries[0].Retryable() || !entries[1].Retryable() || entries[2].Retryable() {
		t.Errorf("reads are not listed first")
	}
}

func TestOnlyTheTwoReadsAreRetryable(t *testing.T) {
	retryable := map[string]bool{opAddressSearch: true, opLineAvailability: true}
	for _, e := range Catalog() {
		if e.Retryable() != retryable[e.Name] {
			t.Errorf("%s retryable = %v", e.Name, e.Retryable())
		}
	}
}

func TestNoUndocumentedOperationIsRegistered(t *testing.T) {
	for _, e := range Catalog() {
		lower := strings.ToLower(e.Name + e.Path)
		for _, banned := range []string{"accesstoken", "oauth", "notification", "service-test", "servicetest"} {
			if strings.Contains(lower, banned) {
				t.Errorf("%s registers %q, which is not a documented outbound operation", e.Name, banned)
			}
		}
		if e.Method == "GET" && strings.Contains(e.Path, "productOrder") {
			t.Errorf("%s: an order-status GET is undocumented", e.Name)
		}
	}
}

func TestAdapterIdentity(t *testing.T) {
	a := New(nil)
	if a.Provider() != "bt-wholesale" || a.Capability() != pc.CapabilityFixedBroadband || a.APIVersion() == "" {
		t.Errorf("identity = %s %s %s", a.Provider(), a.Capability(), a.APIVersion())
	}
	if len(a.Operations()) != len(pc.BroadbandOperations()) {
		t.Errorf("operations = %v", a.Operations())
	}
	r := pc.NewRegistry()
	if err := r.Register(a); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Lookup(pc.CapabilityFixedBroadband, " BT-Wholesale "); err != nil {
		t.Errorf("lookup by operator-entered name: %v", err)
	}
	if !IsProvider(" BT-WHOLESALE ") || IsProvider("nexus") {
		t.Error("IsProvider")
	}
}

func TestTheSharedInstanceNeverBuilds(t *testing.T) {
	_, err := New(configured()).Build(context.Background(), pc.OpBroadbandAddressSearch, &pc.AddressSearchRequest{Postcode: "ZZ1 1ZZ"})
	if codeOf(t, err) != pc.ErrCodeUnsupported {
		t.Errorf("unbound build = %v", err)
	}
}

func TestForConnectorReturnsAFreshInstance(t *testing.T) {
	shared := New(configured())
	one := shared.ForConnector("c1").(*Adapter)
	two := shared.ForConnector("c2").(*Adapter)
	if one == two || one.connectorID != "c1" || two.connectorID != "c2" || shared.connectorID != "" {
		t.Error("ForConnector must bind a new value each time")
	}
}

// ─── API 2 ───────────────────────────────────────────────────────────────────

func TestAddressSearchMapping(t *testing.T) {
	call, err := bound(nil).Build(context.Background(), pc.OpBroadbandAddressSearch,
		&pc.AddressSearchRequest{Postcode: " AB1 2CD ", FuzzyMatch: true, IncludeTechnologyMarkers: true})
	if err != nil {
		t.Fatal(err)
	}
	if call.OperationName != opAddressSearch || len(call.Body) != 0 || call.IdempotencyKey != "" {
		t.Errorf("call = %+v", call)
	}
	want := map[string]string{"postcode": "AB1 2CD", "isFuzzyMatch": "true",
		"isTechonologyMarkersRequired": "true", "addressSource": "Openreach"}
	for k, v := range want {
		if call.Query[k] != v {
			t.Errorf("query %s = %q, want %q", k, call.Query[k], v)
		}
	}
	plain, _ := bound(nil).Build(context.Background(), pc.OpBroadbandAddressSearch, &pc.AddressSearchRequest{Postcode: "AB1 2CD"})
	if _, ok := plain.Query["isFuzzyMatch"]; ok {
		t.Error("an unset option must not be sent")
	}

	resp, err := bound(nil).Parse(context.Background(), pc.OpBroadbandAddressSearch, 200,
		[]byte(`[{"id":"A00000000001","streetNr":"1","streetName":"Example Lane","postcode":"AB1 2CD","city":"London","country":"UK"},{"streetName":"no id"}]`))
	if err != nil {
		t.Fatal(err)
	}
	got := resp.(*pc.AddressSearchResponse)
	if len(got.Candidates) != 1 {
		t.Fatalf("candidates = %+v (a candidate with no id must be dropped)", got.Candidates)
	}
	c := got.Candidates[0]
	if c.OpenreachAddress.NADID != "A00000000001" || c.Address.BuildingNumber != "1" || c.Address.PostTown != "London" || c.Address.CountryCode != "GB" {
		t.Errorf("candidate = %+v", c)
	}
	if _, err := bound(nil).Parse(context.Background(), pc.OpBroadbandAddressSearch, 200, []byte(`{"id":"x"}`)); codeOf(t, err) != pc.ErrCodeUnmapped {
		t.Errorf("a non-array answer = %v", err)
	}
}

// ─── API 3 ───────────────────────────────────────────────────────────────────

func TestLineAvailabilityMapping(t *testing.T) {
	a := bound(nil)
	call, err := a.Build(context.Background(), pc.OpBroadbandLineAvailability, &pc.LineAvailabilityRequest{OpenreachAddress: openreach()})
	if err != nil {
		t.Fatal(err)
	}
	if call.Query["NAD"] != "A00000000001" || call.Query["districtCode"] != "ZZ" {
		t.Errorf("query = %v", call.Query)
	}
	if call.Headers["Destination-System"] != "XMLGW" {
		t.Errorf("Destination-System = %q", call.Headers["Destination-System"])
	}
	resp, err := a.Parse(context.Background(), pc.OpBroadbandLineAvailability, 200,
		[]byte(`{"lineAvailability":[{"technology":"FTTC","available":true},{"technology":"ADSL","available":false},{"technology":"G.fast"},{"technology":"SOGEA","available":true}]}`))
	if err != nil {
		t.Fatal(err)
	}
	got := resp.(*pc.LineAvailabilityResponse)
	if got.OpenreachAddress != openreach() {
		t.Errorf("echoed address = %+v", got.OpenreachAddress)
	}
	want := []pc.TechnologyAvailability{
		{Technology: pc.AccessFTTC, Available: pc.CapableYes},
		{Technology: pc.AccessADSL, Available: pc.CapableNo},
		{Technology: pc.AccessUnknown, Available: pc.CapableUnknown},
		{Technology: pc.AccessSOGEA, Available: pc.CapableYes},
	}
	for i := range want {
		if got.Technologies[i] != want[i] {
			t.Errorf("technology %d = %+v, want %+v", i, got.Technologies[i], want[i])
		}
	}
}

// ─── API 4 ───────────────────────────────────────────────────────────────────

func registration() *pc.AddressRegisterRequest {
	return &pc.AddressRegisterRequest{IdempotencyKey: "idem-addr-1", Address: pc.PostalAddress{
		BuildingNumber: "1", BuildingName: "Example House", SubBuilding: "Flat 1",
		StreetName: "Example Lane", Locality: "Example", PostTown: "London",
		Postcode: "AB1 2CD", CountryCode: "GB",
	}}
}

func TestAddressRegistrationMapping(t *testing.T) {
	call, err := bound(nil).Build(context.Background(), pc.OpBroadbandAddressRegister, registration())
	if err != nil {
		t.Fatal(err)
	}
	if call.OperationName != opAddressCreate || call.Headers["target"] != "Enterprise-ROBT" || call.IdempotencyKey != "idem-addr-1" || call.ContentType != "application/json" {
		t.Errorf("call = %+v", call)
	}
	b := decode(t, call.Body)
	for k, v := range map[string]string{"streetNr": "1", "streetName": "Example Lane", "postcode": "AB1 2CD",
		"locality": "Example", "city": "London", "country": "UK", "@type": "BtGeographicAddress"} {
		if b[k] != v {
			t.Errorf("%s = %v, want %q", k, b[k], v)
		}
	}
	if at(t, b, "geographicSubAddress", 0, "buildingName") != "Example House" ||
		at(t, b, "geographicSubAddress", 0, "subBuilding") != "Flat 1" ||
		at(t, b, "geographicSubAddress", 0, "@type") != "BtGeographicSubAddress" {
		t.Errorf("sub-address = %v", b["geographicSubAddress"])
	}
	if _, ok := b["postalOrganisation"]; ok {
		t.Error("postalOrganisation has no canonical source and must not be sent")
	}

	foreign := registration()
	foreign.Address.CountryCode = "FR"
	if _, err := bound(nil).Build(context.Background(), pc.OpBroadbandAddressRegister, foreign); codeOf(t, err) != pc.ErrCodeInvalidRequest {
		t.Errorf("non-UK address = %v", err)
	}
	noKey := registration()
	noKey.IdempotencyKey = ""
	if _, err := bound(nil).Build(context.Background(), pc.OpBroadbandAddressRegister, noKey); codeOf(t, err) != pc.ErrCodeInvalidRequest {
		t.Errorf("a write without an idempotency key = %v", err)
	}

	resp, err := bound(nil).Parse(context.Background(), pc.OpBroadbandAddressRegister, 201,
		[]byte(`{"id":"R00000000001","streetNr":"1","streetName":"Example Lane","postcode":"AB1 2CD","city":"London","country":"UK"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.(*pc.AddressRegisterResponse); got.SiteAddress.SiteAddressID != "R00000000001" {
		t.Errorf("site address = %+v", got.SiteAddress)
	}
	if _, err := bound(nil).Parse(context.Background(), pc.OpBroadbandAddressRegister, 201, []byte(`{}`)); codeOf(t, err) != pc.ErrCodeOutcomeUnknown {
		t.Errorf("an accepted write we cannot read must be OUTCOME_UNKNOWN, got %v", err)
	}
}

// ─── API 5 ───────────────────────────────────────────────────────────────────

func TestQualificationMapping(t *testing.T) {
	req := &pc.OfferingQualifyRequest{OpenreachAddress: openreach(), ProductFamilyRef: "zoiko-fibre-family",
		IncludeAlternatives: true, AvailableOnly: true}
	call, err := bound(configured()).Build(context.Background(), pc.OpBroadbandOfferingQualify, req)
	if err != nil {
		t.Fatal(err)
	}
	b := decode(t, call.Body)
	if b["@type"] != "btProductOfferingQualification" || b["instantSyncQualification"] != true ||
		b["provideAlternative"] != true || b["provideOnlyAvailable"] != true || b["provideUnavailabilityReason"] != false {
		t.Errorf("flags = %v", b)
	}
	if at(t, b, "productOfferingQualificationItem", 0, "product", "productOffering", "id") != "FAMILY-1" ||
		at(t, b, "productOfferingQualificationItem", 0, "product", "productOffering", "@referredType") != "btProductOfferingFamily" {
		t.Errorf("offering = %v", at(t, b, "productOfferingQualificationItem", 0, "product"))
	}
	place := at(t, b, "productOfferingQualificationItem", 0, "product", "place", 0).(map[string]any)
	if place["id"] != "A00000000001" || place["districtId"] != "ZZ" || place["role"] != "install address" || place["@referredType"] != "btNADLocationReference" {
		t.Errorf("place = %v", place)
	}
	if at(t, b, "relatedParty", 0, "id") != "CUG-TEST" || at(t, b, "relatedParty", 0, "role") != "BtCug" {
		t.Errorf("relatedParty = %v", b["relatedParty"])
	}

	resp, err := bound(nil).Parse(context.Background(), pc.OpBroadbandOfferingQualify, 200,
		[]byte(`{"id":"POQ-1","state":"done","productOfferingQualificationItem":[{"id":"1","state":"approved","eligibilityUnavailabilityReason":[]},{"id":"2","state":"other","eligibilityUnavailabilityReason":[{"code":"R1","label":"free text"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	got := resp.(*pc.OfferingQualifyResponse)
	if got.State != pc.QualificationComplete || got.QualificationReference != "POQ-1" || len(got.Offerings) != 2 {
		t.Fatalf("qualification = %+v", got)
	}
	if got.Offerings[0].Availability != pc.CapableYes || got.Offerings[1].Availability != pc.CapableUnknown {
		t.Errorf("availability = %+v", got.Offerings)
	}
	if r := got.Offerings[1].UnavailabilityReasons; len(r) != 1 || r[0].ProviderCode != "R1" || r[0].Description != "" {
		t.Errorf("reasons = %+v (codes only, no prose)", r)
	}
}

// ─── API 5 answers: both documented shapes ──────────────────────────────────

func parseQualify(t *testing.T, m Mappings, body string) *pc.OfferingQualifyResponse {
	t.Helper()
	resp, err := bound(m).Parse(context.Background(), pc.OpBroadbandOfferingQualify, 200, []byte(body))
	if err != nil {
		t.Fatalf("parse %s: %v", body, err)
	}
	return resp.(*pc.OfferingQualifyResponse)
}

// poqItem is one HTML-shaped answer item with the given characteristics.
func poqItem(id, offering string, chars ...[2]string) string {
	list := make([]string, 0, len(chars))
	for _, c := range chars {
		list = append(list, `{"name":"`+c[0]+`","value":`+c[1]+`}`)
	}
	return `{"id":` + id + `,"product":{"productOffering":{"id":"` + offering + `"},"productCharacteristic":[` + strings.Join(list, ",") + `]}}`
}

func TestQualificationReadsTheHTMLAnswerWithAlternatives(t *testing.T) {
	// The requested family and two alternatives, as provideAlternative asks
	// for. Offering ids are synthetic; one equals a PLAN mapping's value.
	body := `{"productOfferingQualificationItem":[` +
		poqItem(`"1"`, "OFFER-MAIN", [2]string{"AccessTechnology", `"SOGEA"`}, [2]string{"productAdvertisedDownloadSpeed", `"0.5"`},
			[2]string{"productAdvertisedUploadSpeed", `"0.5"`}, [2]string{"AVAILABILITY_FLAG", `"Y"`}) + `,` +
		poqItem(`"2"`, "FAMILY-1", [2]string{"AccessTechnology", `"FTTP"`}, [2]string{"productAdvertisedDownloadSpeed", `"80"`},
			[2]string{"productAdvertisedUploadSpeed", `"20"`}, [2]string{"AVAILABILITY_FLAG", `"Y"`}) + `,` +
		poqItem(`"3"`, "ALT-3", [2]string{"AccessTechnology", `"FTTC"`}, [2]string{"productAdvertisedDownloadSpeed", `"40.25"`},
			[2]string{"productAdvertisedUploadSpeed", `"9.999"`}, [2]string{"AVAILABILITY_FLAG", `"N"`}) + `]}`
	m := configured()
	got := parseQualify(t, m, body)
	if got.State != pc.QualificationUnknown || got.QualificationReference != "" {
		t.Errorf("an answer without id or state = %+v", got)
	}
	want := []pc.QualifiedOffering{
		{AccessTechnology: pc.AccessSOGEA, AdvertisedDownloadKbps: 500, AdvertisedUploadKbps: 500, Availability: pc.CapableYes},
		{AccessTechnology: pc.AccessFTTP, AdvertisedDownloadKbps: 80000, AdvertisedUploadKbps: 20000, Availability: pc.CapableYes},
		{AccessTechnology: pc.AccessFTTC, AdvertisedDownloadKbps: 40250, AdvertisedUploadKbps: 9999, Availability: pc.CapableNo},
	}
	if len(got.Offerings) != len(want) {
		t.Fatalf("offerings = %+v", got.Offerings)
	}
	for i, w := range want {
		g := got.Offerings[i]
		if g.ProductOfferingRef != "" || g.AccessTechnology != w.AccessTechnology || g.AdvertisedDownloadKbps != w.AdvertisedDownloadKbps ||
			g.AdvertisedUploadKbps != w.AdvertisedUploadKbps || g.Availability != w.Availability || len(g.UnavailabilityReasons) != 0 {
			t.Errorf("offering %d = %+v, want %+v", i, g, w)
		}
	}
	// No mapping is consulted to name a returned offering: PLAN translates
	// the other way, and its values are not qualification answers.
	if len(m.asked) != 0 {
		t.Errorf("parsing consulted mappings: %v", m.asked)
	}
}

func TestQualificationAnswerItemIDsAreNotRead(t *testing.T) {
	// BT's item ids are its own: numeric, missing, repeated or equal to the
	// request item's "1", they change nothing.
	flagY := [2]string{"AVAILABILITY_FLAG", `"Y"`}
	body := `{"productOfferingQualificationItem":[` +
		poqItem(`74`, "A", flagY) + `,` + poqItem(`"1"`, "B", flagY) + `,` + poqItem(`"1"`, "C", flagY) + `,` +
		`{"product":{"productCharacteristic":[{"name":"AVAILABILITY_FLAG","value":"N"}]}}]}`
	got := parseQualify(t, nil, body)
	if len(got.Offerings) != 4 {
		t.Fatalf("offerings = %+v", got.Offerings)
	}
	for i, wantAvail := range []pc.Capable{pc.CapableYes, pc.CapableYes, pc.CapableYes, pc.CapableNo} {
		if got.Offerings[i].Availability != wantAvail {
			t.Errorf("offering %d availability = %s, want %s", i, got.Offerings[i].Availability, wantAvail)
		}
	}
}

func TestQualificationDOCXAnswerIsUnchanged(t *testing.T) {
	got := parseQualify(t, nil, `{"id":"POQ-1","state":"done","productOfferingQualificationItem":[{"id":"1","state":"approved","eligibilityUnavailabilityReason":[]}]}`)
	if got.State != pc.QualificationComplete || got.QualificationReference != "POQ-1" || len(got.Offerings) != 1 {
		t.Fatalf("qualification = %+v", got)
	}
	o := got.Offerings[0]
	if o.Availability != pc.CapableYes || o.AccessTechnology != pc.AccessUnknown || o.AdvertisedDownloadKbps != 0 ||
		o.AdvertisedUploadKbps != 0 || o.ProductOfferingRef != "" {
		t.Errorf("offering = %+v", o)
	}
}

func TestQualificationAvailability(t *testing.T) {
	cases := map[string]struct {
		item string
		want pc.Capable
	}{
		"flag Y":                 {poqItem(`"1"`, "X", [2]string{"AVAILABILITY_FLAG", `"Y"`}), pc.CapableYes},
		"flag lower-case y":      {poqItem(`"1"`, "X", [2]string{"AVAILABILITY_FLAG", `"y"`}), pc.CapableYes},
		"flag N":                 {poqItem(`"1"`, "X", [2]string{"AVAILABILITY_FLAG", `"N"`}), pc.CapableNo},
		"flag YES":               {poqItem(`"1"`, "X", [2]string{"AVAILABILITY_FLAG", `"YES"`}), pc.CapableUnknown},
		"flag empty":             {poqItem(`"1"`, "X", [2]string{"AVAILABILITY_FLAG", `""`}), pc.CapableUnknown},
		"flag null":              {poqItem(`"1"`, "X", [2]string{"AVAILABILITY_FLAG", `null`}), pc.CapableUnknown},
		"flag boolean":           {poqItem(`"1"`, "X", [2]string{"AVAILABILITY_FLAG", `true`}), pc.CapableUnknown},
		"flag number":            {poqItem(`"1"`, "X", [2]string{"AVAILABILITY_FLAG", `1`}), pc.CapableUnknown},
		"flag object":            {poqItem(`"1"`, "X", [2]string{"AVAILABILITY_FLAG", `{"v":"Y"}`}), pc.CapableUnknown},
		"no flag":                {poqItem(`"1"`, "X", [2]string{"AccessTechnology", `"FTTP"`}), pc.CapableUnknown},
		"flag repeated, agrees":  {poqItem(`"1"`, "X", [2]string{"AVAILABILITY_FLAG", `"Y"`}, [2]string{"AVAILABILITY_FLAG", `"Y"`}), pc.CapableYes},
		"flag repeated, differs": {poqItem(`"1"`, "X", [2]string{"AVAILABILITY_FLAG", `"Y"`}, [2]string{"AVAILABILITY_FLAG", `"N"`}), pc.CapableUnknown},
		"flag differs, then agrees": {poqItem(`"1"`, "X", [2]string{"AVAILABILITY_FLAG", `"Y"`}, [2]string{"AVAILABILITY_FLAG", `"N"`},
			[2]string{"AVAILABILITY_FLAG", `"Y"`}), pc.CapableUnknown},
		"approved and Y":    {`{"state":"approved","product":{"productCharacteristic":[{"name":"AVAILABILITY_FLAG","value":"Y"}]}}`, pc.CapableYes},
		"approved and N":    {`{"state":"approved","product":{"productCharacteristic":[{"name":"AVAILABILITY_FLAG","value":"N"}]}}`, pc.CapableUnknown},
		"other state and Y": {`{"state":"pending","product":{"productCharacteristic":[{"name":"AVAILABILITY_FLAG","value":"Y"}]}}`, pc.CapableUnknown},
		"other state and N": {`{"state":"pending","product":{"productCharacteristic":[{"name":"AVAILABILITY_FLAG","value":"N"}]}}`, pc.CapableUnknown},
		"approved alone":    {`{"state":"approved"}`, pc.CapableYes},
		"nothing":           {`{}`, pc.CapableUnknown},
	}
	for name, c := range cases {
		got := parseQualify(t, nil, `{"productOfferingQualificationItem":[`+c.item+`]}`)
		if len(got.Offerings) != 1 || got.Offerings[0].Availability != c.want {
			t.Errorf("%s: %+v, want %s", name, got.Offerings, c.want)
		}
	}
}

func TestQualificationTechnology(t *testing.T) {
	for value, want := range map[string]pc.AccessTechnology{
		`"FTTP"`: pc.AccessFTTP, `"sogea"`: pc.AccessSOGEA, `" FTTC "`: pc.AccessFTTC, `"SOADSL"`: pc.AccessSOADSL,
		// Not in the HTML's qualification list, or not a technology name.
		`"ADSL"`: pc.AccessUnknown, `"SOGEA New Line"`: pc.AccessUnknown, `""`: pc.AccessUnknown,
		`null`: pc.AccessUnknown, `5`: pc.AccessUnknown, `["FTTP"]`: pc.AccessUnknown,
	} {
		got := parseQualify(t, nil, `{"productOfferingQualificationItem":[`+poqItem(`"1"`, "X", [2]string{"AccessTechnology", value})+`]}`)
		if got.Offerings[0].AccessTechnology != want {
			t.Errorf("AccessTechnology %s = %s, want %s", value, got.Offerings[0].AccessTechnology, want)
		}
	}
	repeated := poqItem(`"1"`, "X", [2]string{"AccessTechnology", `"FTTP"`}, [2]string{"AccessTechnology", `"FTTC"`})
	if got := parseQualify(t, nil, `{"productOfferingQualificationItem":[`+repeated+`]}`); got.Offerings[0].AccessTechnology != pc.AccessUnknown {
		t.Errorf("conflicting technologies = %s, want UNKNOWN", got.Offerings[0].AccessTechnology)
	}
}

func TestMbpsToKbpsIsExact(t *testing.T) {
	for in, want := range map[string]int64{
		"0.5": 500, "80": 80000, "0": 0, "0.001": 1, "1.5000": 1500, "40.25": 40250, "9.999": 9999,
		"007": 7000, "999999999.999": 999999999999, "0.1": 100, "0.3": 300, "1.10000000000000000": 1100,
		// Binary floating point gives 1004.999… and 4349.999… for these, so a
		// float conversion truncates them; digit shifting does not.
		"1.005": 1005, "4.35": 4350, "2.675": 2675, "0.035": 35,
	} {
		got, ok := mbpsToKbps(poqValue{value: in, ok: true})
		if !ok || got != want {
			t.Errorf("%q = %d, %v; want %d", in, got, ok, want)
		}
	}
	// Not a whole number of kbit/s, or not a plain decimal: never rounded.
	for _, in := range []string{"0.0625", "0.0005", "1.0001", "0.00000000000000001", "1e3", "5e-1", "-1", "+1", ".5", "5.",
		"1,5", "1 000", "", " ", "abc", "Infinity", "NaN", "1234567890", "1.1234567890123456789", "0x10"} {
		if got, ok := mbpsToKbps(poqValue{value: in, ok: true}); ok {
			t.Errorf("%q = %d, want not convertible", in, got)
		}
	}
	if _, ok := mbpsToKbps(poqValue{value: "80"}); ok {
		t.Error("a malformed characteristic value was converted")
	}
}

func TestQualificationSpeedsFromTextOrNumbers(t *testing.T) {
	item := poqItem(`"1"`, "X", [2]string{"productAdvertisedDownloadSpeed", `0.5`}, [2]string{"productAdvertisedUploadSpeed", `"0.0625"`})
	got := parseQualify(t, nil, `{"productOfferingQualificationItem":[`+item+`]}`)
	if o := got.Offerings[0]; o.AdvertisedDownloadKbps != 500 || o.AdvertisedUploadKbps != 0 {
		t.Errorf("speeds = %d / %d, want 500 / 0 (not stated)", o.AdvertisedDownloadKbps, o.AdvertisedUploadKbps)
	}
	conflict := poqItem(`"1"`, "X", [2]string{"productAdvertisedDownloadSpeed", `"80"`}, [2]string{"productAdvertisedDownloadSpeed", `"40"`})
	if got := parseQualify(t, nil, `{"productOfferingQualificationItem":[`+conflict+`]}`); got.Offerings[0].AdvertisedDownloadKbps != 0 {
		t.Errorf("conflicting speeds = %d, want 0 (not stated)", got.Offerings[0].AdvertisedDownloadKbps)
	}
}

func TestMalformedQualificationProductsStayUnknown(t *testing.T) {
	for name, item := range map[string]string{
		"product is text":              `{"state":"approved","product":"SOGEA"}`,
		"product is a list":            `{"state":"approved","product":[{"productCharacteristic":[]}]}`,
		"characteristics not a list":   `{"state":"approved","product":{"productCharacteristic":{"name":"AVAILABILITY_FLAG","value":"N"}}}`,
		"characteristic not an object": `{"state":"approved","product":{"productCharacteristic":["AVAILABILITY_FLAG","N"]}}`,
		"name not text":                `{"state":"approved","product":{"productCharacteristic":[{"name":7,"value":"N"}]}}`,
		"no name":                      `{"state":"approved","product":{"productCharacteristic":[{"value":"N"}]}}`,
		"undocumented name":            `{"state":"approved","product":{"productCharacteristic":[{"name":"AVAILABILITY","value":"N"}]}}`,
		"product null":                 `{"state":"approved","product":null}`,
	} {
		got := parseQualify(t, nil, `{"id":"POQ-1","state":"done","productOfferingQualificationItem":[`+item+`]}`)
		if got.State != pc.QualificationComplete || len(got.Offerings) != 1 {
			t.Fatalf("%s: %+v", name, got)
		}
		o := got.Offerings[0]
		// The state still answers; nothing is read from the malformed product.
		if o.Availability != pc.CapableYes || o.AccessTechnology != pc.AccessUnknown ||
			o.AdvertisedDownloadKbps != 0 || o.AdvertisedUploadKbps != 0 || o.ProductOfferingRef != "" {
			t.Errorf("%s: offering = %+v", name, o)
		}
	}
	// A malformed characteristic does not hide a well-formed one.
	mixed := `{"product":{"productCharacteristic":[7,{"name":"AccessTechnology"},{"name":"AccessTechnology","value":{}},{"name":"productAdvertisedUploadSpeed","value":"20"}]}}`
	got := parseQualify(t, nil, `{"productOfferingQualificationItem":[`+mixed+`]}`)
	if o := got.Offerings[0]; o.AccessTechnology != pc.AccessUnknown || o.AdvertisedUploadKbps != 20000 || o.Availability != pc.CapableUnknown {
		t.Errorf("mixed = %+v", o)
	}
	// An answer that is not an object is still unreadable, as before.
	for _, body := range []string{`[]`, `"done"`, `{"productOfferingQualificationItem":"x"}`, ``} {
		if _, err := bound(nil).Parse(context.Background(), pc.OpBroadbandOfferingQualify, 200, []byte(body)); codeOf(t, err) != pc.ErrCodeUnmapped {
			t.Errorf("%q = %v, want UNMAPPED_PROVIDER_ERROR", body, err)
		}
	}
}

// ─── APIs 6 and 7 ────────────────────────────────────────────────────────────

func TestAppointmentSearchMapping(t *testing.T) {
	req := &pc.AppointmentSearchRequest{OpenreachAddress: openreach(), AccessTechnology: pc.AccessADSL,
		LineType: pc.LineExisting, EarliestStart: ts("2025-12-31T09:00:00Z")}
	call, err := bound(configured()).Build(context.Background(), pc.OpBroadbandAppointmentSearch, req)
	if err != nil {
		t.Fatal(err)
	}
	if call.Headers["productFamily"] != "FAMILY-HDR" || call.IdempotencyKey != "" {
		t.Errorf("call = %+v", call)
	}
	b := decode(t, call.Body)
	e := at(t, b, "relatedEntity", 0).(map[string]any)
	for k, v := range map[string]string{"appointmentType": "Standard", "siteVisitReason": "Standard", "id": "1",
		"role": "OrderInformation", "@referredType": "BTProductAppointmentSpecification",
		"@type": "BTProductAppointmentSpecification", "@baseType": "RelatedEntity"} {
		if e[k] != v {
			t.Errorf("relatedEntity.%s = %v, want %q", k, e[k], v)
		}
	}
	if at(t, e, "product", "productSpecification", "id") != "SPEC-1" ||
		at(t, e, "product", "characteristic", 0, "name") != "AccessTechnology" ||
		at(t, e, "product", "characteristic", 0, "value") != "ADSL" ||
		at(t, e, "product", "place", 0, "id") != "A00000000001" {
		t.Errorf("product = %v", e["product"])
	}
	if at(t, b, "requestedTimeSlot", 0, "validFor", "startDateTime") != "2025-12-31T09:00:00.000Z" {
		t.Errorf("requestedTimeSlot = %v", b["requestedTimeSlot"])
	}

	resp, err := bound(nil).Parse(context.Background(), pc.OpBroadbandAppointmentSearch, 200,
		[]byte(`{"availableTimeSlot":[{"id":"TS001","validFor":{"startDateTime":"2025-12-31T08:00:00Z","endDateTime":"2025-12-31T13:00:00Z"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	slots := resp.(*pc.AppointmentSearchResponse).Slots
	if len(slots) != 1 || slots[0].SlotID != "TS001" || !slots[0].Start.Equal(ts("2025-12-31T08:00:00Z")) {
		t.Errorf("slots = %+v", slots)
	}
	if _, err := bound(nil).Parse(context.Background(), pc.OpBroadbandAppointmentSearch, 200,
		[]byte(`{"availableTimeSlot":[{"id":"x","validFor":{"startDateTime":"soon"}}]}`)); codeOf(t, err) != pc.ErrCodeUnmapped {
		t.Errorf("an unreadable slot = %v", err)
	}
}

func TestAppointmentBookingMapping(t *testing.T) {
	req := &pc.AppointmentBookRequest{IdempotencyKey: "idem-appt-1", OpenreachAddress: openreach(),
		AccessTechnology: pc.AccessFTTC, LineType: pc.LineExisting, DirectoryNumber: "0200000000",
		Slot: pc.AppointmentSlot{Start: ts("2026-02-20T08:00:00Z"), End: ts("2026-02-20T13:00:00Z")}}
	call, err := bound(configured()).Build(context.Background(), pc.OpBroadbandAppointmentBook, req)
	if err != nil {
		t.Fatal(err)
	}
	if call.OperationName != opAppointmentCreate || call.Headers["productFamily"] != "FAMILY-HDR" || call.IdempotencyKey != "idem-appt-1" {
		t.Errorf("call = %+v", call)
	}
	b := decode(t, call.Body)
	chars := at(t, b, "relatedEntity", 0, "product", "characteristic").([]any)
	if len(chars) != 2 || at(t, chars, 1, "name") != "DirectoryNumber" || at(t, chars, 1, "value") != "0200000000" {
		t.Errorf("characteristics = %v", chars)
	}
	if _, ok := at(t, b, "relatedEntity", 0, "product").(map[string]any)["place"]; ok {
		t.Error("no address is sent on API 7 until BT confirms its structure")
	}
	if at(t, b, "validFor", "startDateTime") != "2026-02-20T08:00:00Z" || at(t, b, "validFor", "endDateTime") != "2026-02-20T13:00:00Z" {
		t.Errorf("validFor = %v", b["validFor"])
	}

	resp, err := bound(nil).Parse(context.Background(), pc.OpBroadbandAppointmentBook, 201,
		[]byte(`{"id":"APPT-1","BESAppointmentId":"APPT-1","state":"confirmed","validFor":{"startDateTime":"2026-02-20T08:00:00Z","endDateTime":"2026-02-20T13:00:00Z"}}`))
	if err != nil {
		t.Fatal(err)
	}
	got := resp.(*pc.AppointmentBookingResult)
	if !got.Confirmed || got.State != pc.AppointmentConfirmed || got.Appointment.AppointmentID != "APPT-1" {
		t.Errorf("booking = %+v", got)
	}
	resp, err = bound(nil).Parse(context.Background(), pc.OpBroadbandAppointmentBook, 201,
		[]byte(`{"id":"APPT-2","state":"held","validFor":{"startDateTime":"2026-02-20T08:00:00Z","endDateTime":"2026-02-20T13:00:00Z"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.(*pc.AppointmentBookingResult); got.Confirmed || got.State != pc.AppointmentUnknown {
		t.Errorf("an undocumented state must not read as confirmed: %+v", got)
	}
}

// The AccessTechnology APIs 6 and 7 send follows the HTML flow document's
// mapping. SOGEA is the only technology whose value depends on the line type.
// ADSL is not in that list; it is sent as the DOCX API 6 example shows.
func TestAppointmentTechnologyFollowsTheDocumentedMapping(t *testing.T) {
	slot := pc.AppointmentSlot{Start: ts("2026-02-20T08:00:00Z"), End: ts("2026-02-20T13:00:00Z")}
	for _, c := range []struct {
		tech pc.AccessTechnology
		line pc.LineType
		want string
	}{
		{pc.AccessFTTP, pc.LineNew, "FTTP"},
		{pc.AccessFTTP, pc.LineExisting, "FTTP"},
		{pc.AccessSOGEA, pc.LineNew, "SOGEA New Line"},
		{pc.AccessSOGEA, pc.LineExisting, "SOGEA Existing Line"},
		{pc.AccessFTTC, pc.LineNew, "FTTC"},
		{pc.AccessFTTC, pc.LineExisting, "FTTC"},
		{pc.AccessSOADSL, pc.LineNew, "SOADSL"},
		{pc.AccessSOADSL, pc.LineExisting, "SOADSL"},
		{pc.AccessADSL, pc.LineExisting, "ADSL"},
	} {
		for op, req := range map[pc.Operation]any{
			pc.OpBroadbandAppointmentSearch: &pc.AppointmentSearchRequest{OpenreachAddress: openreach(),
				AccessTechnology: c.tech, LineType: c.line, EarliestStart: ts("2026-02-19T00:00:00Z")},
			pc.OpBroadbandAppointmentBook: &pc.AppointmentBookRequest{IdempotencyKey: "idem-tech", OpenreachAddress: openreach(),
				AccessTechnology: c.tech, LineType: c.line, Slot: slot},
		} {
			call, err := bound(configured()).Build(context.Background(), op, req)
			if err != nil {
				t.Fatalf("%s %s/%s: %v", op, c.tech, c.line, err)
			}
			b := decode(t, call.Body)
			if got := at(t, b, "relatedEntity", 0, "product", "characteristic", 0, "value"); got != c.want {
				t.Errorf("%s %s/%s: AccessTechnology = %v, want %q", op, c.tech, c.line, got, c.want)
			}
		}
	}
	// Defensive: a pairing with no documented value is refused before anything
	// is sent. Validation already rejects these, so the mapping is total for
	// every request that reaches it.
	if _, err := appointmentTechnology(pc.AccessSOGEA, "MIGRATION"); codeOf(t, err) != pc.ErrCodeInvalidRequest {
		t.Errorf("SOGEA with an unknown line type = %v", err)
	}
	if _, err := appointmentTechnology(pc.AccessUnknown, pc.LineNew); codeOf(t, err) != pc.ErrCodeInvalidRequest {
		t.Errorf("UNKNOWN technology = %v", err)
	}
}

// DirectoryNumber is sent when given and never required: the DOCX requires it
// for FTTC migrations, and the request cannot tell a migration from any other
// existing-line booking.
func TestAppointmentBookingDirectoryNumberIsNotInferred(t *testing.T) {
	req := &pc.AppointmentBookRequest{IdempotencyKey: "idem-dn", OpenreachAddress: openreach(),
		AccessTechnology: pc.AccessFTTC, LineType: pc.LineExisting,
		Slot: pc.AppointmentSlot{Start: ts("2026-02-20T08:00:00Z"), End: ts("2026-02-20T13:00:00Z")}}
	call, err := bound(configured()).Build(context.Background(), pc.OpBroadbandAppointmentBook, req)
	if err != nil {
		t.Fatalf("an FTTC existing-line booking without a directory number was refused: %v", err)
	}
	chars := at(t, decode(t, call.Body), "relatedEntity", 0, "product", "characteristic").([]any)
	if len(chars) != 1 || at(t, chars, 0, "name") != "AccessTechnology" {
		t.Errorf("characteristics = %v, want AccessTechnology only", chars)
	}
}

// Both API 7 examples carry validFor. Without a readable window a booking is
// not usable, but BT accepted it, so it is OUTCOME_UNKNOWN (never retried,
// reconcile first), whatever its state says.
func TestAppointmentBookingWithoutAReadableWindowIsAnUnknownOutcome(t *testing.T) {
	for name, body := range map[string]string{
		"no validFor":        `{"id":"APPT-3","state":"confirmed"}`,
		"empty validFor":     `{"id":"APPT-3","state":"confirmed","validFor":{}}`,
		"no end":             `{"id":"APPT-3","status":"confirmed","validFor":{"startDateTime":"2026-02-20T08:00:00Z"}}`,
		"no start":           `{"id":"APPT-3","state":"confirmed","validFor":{"endDateTime":"2026-02-20T13:00:00Z"}}`,
		"unreadable start":   `{"id":"APPT-3","state":"confirmed","validFor":{"startDateTime":"morning","endDateTime":"2026-02-20T13:00:00Z"}}`,
		"end before start":   `{"id":"APPT-3","state":"confirmed","validFor":{"startDateTime":"2026-02-20T13:00:00Z","endDateTime":"2026-02-20T08:00:00Z"}}`,
		"zero-length window": `{"id":"APPT-3","state":"confirmed","validFor":{"startDateTime":"2026-02-20T08:00:00Z","endDateTime":"2026-02-20T08:00:00Z"}}`,
	} {
		resp, err := bound(nil).Parse(context.Background(), pc.OpBroadbandAppointmentBook, 201, []byte(body))
		if codeOf(t, err) != pc.ErrCodeOutcomeUnknown || resp != nil {
			t.Errorf("%s: resp=%v err=%v, want OUTCOME_UNKNOWN and no result", name, resp, err)
		}
	}
}

// The DOCX example confirms with state, the HTML example with status. Either
// alone confirms; both present must agree.
func TestAppointmentBookingConfirmationNeedsStateAndStatusToAgree(t *testing.T) {
	const window = `"validFor":{"startDateTime":"2026-02-20T08:00:00Z","endDateTime":"2026-02-20T13:00:00Z"}`
	for fields, confirmed := range map[string]bool{
		`"state":"confirmed"`:                      true,
		`"status":"confirmed"`:                     true,
		`"state":"confirmed","status":"confirmed"`: true,
		`"state":"Confirmed","status":"CONFIRMED"`: true,
		`"state":"confirmed","status":"pending"`:   false,
		`"state":"held","status":"confirmed"`:      false,
		`"state":"confirmed","status":" "`:         true,
		`"state":"held"`:                           false,
		`"status":"held"`:                          false,
		``:                                         false,
	} {
		body := `{"id":"APPT-4",` + fields
		if fields != "" {
			body += ","
		}
		body += window + `}`
		resp, err := bound(nil).Parse(context.Background(), pc.OpBroadbandAppointmentBook, 201, []byte(body))
		if err != nil {
			t.Fatalf("%s: %v", fields, err)
		}
		got := resp.(*pc.AppointmentBookingResult)
		wantState := pc.AppointmentUnknown
		if confirmed {
			wantState = pc.AppointmentConfirmed
		}
		if got.Confirmed != confirmed || got.State != wantState {
			t.Errorf("%s: confirmed=%v state=%s, want %v %s", fields, got.Confirmed, got.State, confirmed, wantState)
		}
		if !got.Window.Start.Equal(ts("2026-02-20T08:00:00Z")) || !got.Appointment.Start.Equal(got.Window.Start) {
			t.Errorf("%s: window = %+v", fields, got.Window)
		}
	}
}

// ─── API 9 ───────────────────────────────────────────────────────────────────

func TestOrderMapping(t *testing.T) {
	call, err := bound(configured()).Build(context.Background(), pc.OpBroadbandOrderSubmit, submission())
	if err != nil {
		t.Fatal(err)
	}
	if call.OperationName != opOrderCreate || call.IdempotencyKey != "idem-order-1" {
		t.Errorf("call = %+v", call)
	}
	if _, ok := call.Headers[headerClientID]; ok {
		t.Error("apigw-client-id is a credential and must not come from the adapter")
	}
	b := decode(t, call.Body)
	if b["@type"] != "BTProductOrder" || b["@baseType"] != "ProductOrder" || b["externalId"] != "ZN-ORDER-1" ||
		b["requestedCompletionDate"] != "2026-01-07T08:00:00Z" {
		t.Errorf("order header = %v", b)
	}
	if at(t, b, "relatedParty", 0, "id") != "CUG-TEST" || at(t, b, "relatedParty", 0, "role") != "BtCug" {
		t.Errorf("CUG = %v", b["relatedParty"])
	}
	item := at(t, b, "productOrderItem", 0).(map[string]any)
	if item["action"] != "add" || at(t, item, "billingAccount", "id") != "BILLACCT-1" ||
		at(t, item, "product", "productOffering", "id") != "OFFER-MAIN" {
		t.Errorf("item = %v", item)
	}
	chars := map[string]any{}
	for _, c := range at(t, item, "product", "productCharacteristic").([]any) {
		chars[c.(map[string]any)["name"].(string)] = c.(map[string]any)["value"]
	}
	for k, v := range map[string]string{"ATT_RT_AccessTechnology": "SOGEA", "ATT_RT_InstallType": "INSTALL-E",
		"ATT_RT_EndUserType": "Residential", "ATT_RT_ContractTerm": "1", "ATT_RT_ContractTermUnit": "Month",
		"ATT_RT_ResellerID": "RESELLER-TEST"} {
		if chars[k] != v {
			t.Errorf("%s = %v, want %q", k, chars[k], v)
		}
	}
	contact := at(t, item, "product", "relatedParty", 0).(map[string]any)
	if contact["role"] != "PrimarySiteContact" || contact["givenName"] != "Zelda" || contact["familyName"] != "Quixote" ||
		at(t, contact, "contactMedium", 0, "mediumType") != "email" ||
		at(t, contact, "contactMedium", 0, "characteristic", "emailAddress") != "zelda.quixote@example.invalid" ||
		at(t, contact, "contactMedium", 0, "characteristic", "contactType") != "Primary Work" {
		t.Errorf("site contact = %v", contact)
	}
	appt := item["appointment"].(map[string]any)
	if appt["@type"] != "AppointmentRef" || appt["id"] != "APPT-1" || appt["BESAppointmentId"] != "APPT-1" || appt["appointmentStart"] != "2026-01-07T08:00:00Z" {
		t.Errorf("appointment = %v", appt)
	}
	subs := item["productOrderItem"].([]any)
	if len(subs) != 2 || at(t, subs, 0, "id") != "1.1" || at(t, subs, 0, "product", "productOffering", "id") != "ADDON-ROUTER" ||
		at(t, subs, 1, "product", "productOffering", "id") != "ADDON-IP" {
		t.Errorf("add-ons = %v", subs)
	}

	resp, err := bound(nil).Parse(context.Background(), pc.OpBroadbandOrderSubmit, 201,
		[]byte(`{"id":"BT-ORD-1","externalId":"ZN-ORDER-1","state":"acknowledged","requestedCompletionDate":"2026-01-07T08:00:00Z"}`))
	if err != nil {
		t.Fatal(err)
	}
	got := resp.(*pc.OrderSubmitResponse)
	if !got.Accepted || got.State != pc.OrderAcknowledged || got.ProviderOrderReference != "BT-ORD-1" || got.OrderReference != "ZN-ORDER-1" {
		t.Errorf("order = %+v", got)
	}
	if _, err := bound(nil).Parse(context.Background(), pc.OpBroadbandOrderSubmit, 201, []byte(`not json`)); codeOf(t, err) != pc.ErrCodeOutcomeUnknown {
		t.Errorf("an accepted order we cannot read must be OUTCOME_UNKNOWN, got %v", err)
	}
}

// The order needs both references, each in its own role, never swapped, and
// whatever their prefixes.
func TestOrderKeepsBothAddressReferencesInTheirOwnRoles(t *testing.T) {
	sub := submission()
	sub.Request.SiteAddress.SiteAddressID = "S-SITE-9"
	sub.Request.OpenreachAddress.NADID = "N-NAD-9"
	call, err := bound(configured()).Build(context.Background(), pc.OpBroadbandOrderSubmit, sub)
	if err != nil {
		t.Fatal(err)
	}
	places := at(t, decode(t, call.Body), "productOrderItem", 0, "product", "place").([]any)
	roles := map[string]map[string]any{}
	for _, p := range places {
		m := p.(map[string]any)
		roles[m["role"].(string)] = m
	}
	if roles["SiteAddress"]["id"] != "S-SITE-9" || roles["SiteAddress"]["address"] != nil {
		t.Errorf("SiteAddress = %v", roles["SiteAddress"])
	}
	if roles["OpenreachAddress"]["id"] != "N-NAD-9" || at(t, roles["OpenreachAddress"], "address", "districtCode") != "ZZ" {
		t.Errorf("OpenreachAddress = %v", roles["OpenreachAddress"])
	}

	for name, mutate := range map[string]func(*pc.OrderSubmitRequest){
		"no site address":      func(r *pc.OrderSubmitRequest) { r.SiteAddress = pc.SiteAddressRef{} },
		"no openreach address": func(r *pc.OrderSubmitRequest) { r.OpenreachAddress = pc.OpenreachAddressRef{} },
	} {
		s := submission()
		mutate(s.Request)
		if _, err := bound(configured()).Build(context.Background(), pc.OpBroadbandOrderSubmit, s); codeOf(t, err) != pc.ErrCodeInvalidRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOrderRefusesWithoutAResolvedContact(t *testing.T) {
	a := bound(configured())
	if _, err := a.Build(context.Background(), pc.OpBroadbandOrderSubmit, order()); codeOf(t, err) != pc.ErrCodeInvalidRequest {
		t.Errorf("a bare request (no resolved contact) = %v", err)
	}
	for name, c := range map[string]pc.SiteContact{
		"no given name":  {FamilyName: "Quixote", Email: "z@example.invalid"},
		"no family name": {GivenName: "Zelda", Email: "z@example.invalid"},
		"no email":       {GivenName: "Zelda", FamilyName: "Quixote"},
		"bad email":      {GivenName: "Zelda", FamilyName: "Quixote", Email: "not-an-address"},
	} {
		s := submission()
		s.Contact = c
		if _, err := a.Build(context.Background(), pc.OpBroadbandOrderSubmit, s); codeOf(t, err) != pc.ErrCodeInvalidRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestBusinessEndUserIsNotGuessed(t *testing.T) {
	s := submission()
	s.Request.EndUserType = pc.EndUserBusiness
	if _, err := bound(configured()).Build(context.Background(), pc.OpBroadbandOrderSubmit, s); codeOf(t, err) != pc.ErrCodeUnsupported {
		t.Errorf("business end user = %v", err)
	}
}

// ─── configuration ───────────────────────────────────────────────────────────

func TestMissingConfigurationRefusesBeforeAnythingIsBuilt(t *testing.T) {
	drop := func(key string) *fakeMappings {
		m := configured()
		delete(m.entries, key)
		return m
	}
	k := func(kind dommap.Kind, canonical string) string {
		return testConnector + "|" + string(kind) + "|" + canonical
	}
	cases := map[string]struct {
		m   Mappings
		op  pc.Operation
		req any
	}{
		"no registry":        {nil, pc.OpBroadbandOrderSubmit, submission()},
		"no CUG":             {drop(k(dommap.KindBillingCode, settingCUG)), pc.OpBroadbandOrderSubmit, submission()},
		"no reseller":        {drop(k(dommap.KindBillingCode, settingResellerID)), pc.OpBroadbandOrderSubmit, submission()},
		"no offering":        {drop(k(dommap.KindPlan, "zoiko-fibre-80")), pc.OpBroadbandOrderSubmit, submission()},
		"no add-on":          {drop(k(dommap.KindFeature, "static-ip")), pc.OpBroadbandOrderSubmit, submission()},
		"no billing account": {drop(k(dommap.KindBillingCode, "zoiko-billing-1")), pc.OpBroadbandOrderSubmit, submission()},
		"no install type":    {drop(k(dommap.KindBillingCode, settingInstallTypePrefix+"existing")), pc.OpBroadbandOrderSubmit, submission()},
		"no product family hdr": {drop(k(dommap.KindBillingCode, settingAppointmentProductFamily)), pc.OpBroadbandAppointmentSearch,
			&pc.AppointmentSearchRequest{OpenreachAddress: openreach(), AccessTechnology: pc.AccessFTTP, LineType: pc.LineNew, EarliestStart: ts("2026-01-01T00:00:00Z")}},
		"no product spec": {drop(k(dommap.KindBillingCode, settingAppointmentProductSpec)), pc.OpBroadbandAppointmentSearch,
			&pc.AppointmentSearchRequest{OpenreachAddress: openreach(), AccessTechnology: pc.AccessFTTP, LineType: pc.LineNew, EarliestStart: ts("2026-01-01T00:00:00Z")}},
		"no qualification CUG": {drop(k(dommap.KindBillingCode, settingCUG)), pc.OpBroadbandOfferingQualify,
			&pc.OfferingQualifyRequest{OpenreachAddress: openreach(), ProductFamilyRef: "zoiko-fibre-family"}},
	}
	for name, tc := range cases {
		call, err := bound(tc.m).Build(context.Background(), tc.op, tc.req)
		if call != nil || codeOf(t, err) != pc.ErrCodeUnsupported {
			t.Errorf("%s: call=%v err=%v", name, call, err)
		}
		if err != nil && strings.Contains(err.Error(), "CUG-TEST") {
			t.Errorf("%s: the error names a configured value", name)
		}
	}
}

func TestReservedSettingKeysCannotBeRequestedAsTranslations(t *testing.T) {
	s := submission()
	s.Request.BillingReference = "bt.cug_id"
	if _, err := bound(configured()).Build(context.Background(), pc.OpBroadbandOrderSubmit, s); codeOf(t, err) != pc.ErrCodeInvalidRequest {
		t.Errorf("billing_reference naming a setting = %v", err)
	}
}

func TestMappingsAreReadForTheBoundConnectorOnly(t *testing.T) {
	m := configured()
	other := New(m).ForConnector("bt-conn-other")
	if _, err := other.Build(context.Background(), pc.OpBroadbandOrderSubmit, submission()); codeOf(t, err) != pc.ErrCodeUnsupported {
		t.Errorf("another connector must not see bt-conn-1's mappings: %v", err)
	}
	for _, k := range m.asked {
		if !strings.HasPrefix(k, "bt-conn-other|") {
			t.Errorf("lookup %q crossed connectors", k)
		}
	}
}

// ─── errors and PII ──────────────────────────────────────────────────────────

func TestErrorClassification(t *testing.T) {
	cases := []struct {
		op     pc.Operation
		status int
		body   string
		want   pc.ErrorCode
	}{
		{pc.OpBroadbandAddressSearch, 401, ``, pc.ErrCodeAuthentication},
		{pc.OpBroadbandOrderSubmit, 403, ``, pc.ErrCodeAuthentication},
		{pc.OpBroadbandLineAvailability, 429, ``, pc.ErrCodeRateLimited},
		{pc.OpBroadbandLineAvailability, 503, ``, pc.ErrCodeProviderUnavailable},
		{pc.OpBroadbandAddressSearch, 400, `{"code":"40"}`, pc.ErrCodeInvalidRequest},
		{pc.OpBroadbandAddressSearch, 404, ``, pc.ErrCodeUnmapped},
		{pc.OpBroadbandAddressSearch, 404, `{"code":"60"}`, pc.ErrCodeNotFound},
		{pc.OpBroadbandOrderSubmit, 400, `{"subCode":"400-02"}`, pc.ErrCodeDeclined},
		{pc.OpBroadbandOrderSubmit, 409, ``, pc.ErrCodeDeclined},
		{pc.OpBroadbandOrderSubmit, 500, ``, pc.ErrCodeOutcomeUnknown},
		{pc.OpBroadbandOrderSubmit, 504, ``, pc.ErrCodeOutcomeUnknown},
		{pc.OpBroadbandAppointmentBook, 502, ``, pc.ErrCodeOutcomeUnknown},
		{pc.OpBroadbandAddressRegister, 302, ``, pc.ErrCodeOutcomeUnknown},
		// Not auto-retry-safe, so a fault is not reported as a retryable outage.
		{pc.OpBroadbandAppointmentSearch, 500, ``, pc.ErrCodeOutcomeUnknown},
	}
	for _, tc := range cases {
		_, err := bound(nil).Parse(context.Background(), tc.op, tc.status, []byte(tc.body))
		if got := codeOf(t, err); got != tc.want {
			t.Errorf("%s HTTP %d = %s, want %s", tc.op, tc.status, got, tc.want)
		}
	}
	_, err := bound(nil).Parse(context.Background(), pc.OpBroadbandOrderSubmit, 400, []byte(`{"subCode":"400-02"}`))
	var ce *pc.Error
	errors.As(err, &ce)
	if ce.ProviderCode != "400-02" || ce.Retryable {
		t.Errorf("order refusal = %+v", ce)
	}
}

// piiBody is a BT error that echoes the order's contact, as an error body may.
const piiBody = `{"code":"ERR-17","reason":"Contact Zelda Quixote <zelda.quixote@example.invalid> rejected",` +
	`"message":"Customer zelda.quixote@example.invalid at flat 1","errorMessage":[{"subCode":"400-02","message":"Zelda Quixote"}]}`

var piiPattern = regexp.MustCompile(`(?i)zelda|quixote|example\.invalid|flat 1`)

func TestProviderErrorsCarryNoProse(t *testing.T) {
	for _, op := range pc.BroadbandOperations() {
		for _, status := range []int{400, 401, 404, 409, 422, 429, 500, 503} {
			_, err := bound(nil).Parse(context.Background(), op, status, []byte(piiBody))
			var ce *pc.Error
			if !errors.As(err, &ce) {
				t.Fatalf("%s %d: %v", op, status, err)
			}
			blob, _ := json.Marshal(ce)
			if piiPattern.Match(blob) || piiPattern.MatchString(ce.Error()) {
				t.Errorf("%s HTTP %d leaked provider prose: %s", op, status, blob)
			}
			if ce.ProviderMessage != "" {
				t.Errorf("%s HTTP %d: provider_message must be empty", op, status)
			}
		}
	}
}

func TestOnlyCodeTokensAreKept(t *testing.T) {
	cases := map[string]string{
		`{"code":"ERR-17"}`:                                     "ERR-17",
		`{"subCode":"400-02","code":"x"}`:                       "400-02",
		`{"errorMessage":[{"subCode":"400-02"}]}`:               "400-02",
		`{"code":42}`:                                           "42",
		`{"code":"zelda.quixote@example.invalid"}`:              "",
		`{"code":"Pending order identified for this customer"}`: "",
		`{"code":"` + strings.Repeat("A", 40) + `"}`:            "",
		`not json`: "",
	}
	for body, want := range cases {
		if got := safeCode([]byte(body)); got != want {
			t.Errorf("safeCode(%s) = %q, want %q", body, got, want)
		}
	}
}

// ─── interpreter ─────────────────────────────────────────────────────────────

func opRow(name string, retryable bool) *capability.Operation {
	return &capability.Operation{OperationName: name, IsRetryable: retryable}
}

func TestInterpreterSuppressesRetryForEverythingButTheTwoReads(t *testing.T) {
	i := NewInterpreter()
	for _, e := range Catalog() {
		// is_retryable=true on the row, as a careless operator might set it.
		got := i.Mutates(opRow(e.Name, true))
		if got == e.Retryable() {
			t.Errorf("%s: Mutates = %v; only the two reads may be retried", e.Name, got)
		}
	}
	if !i.Mutates(opRow("bt_something_unknown", true)) || !i.Mutates(nil) {
		t.Error("an unknown operation must be treated as effectful")
	}
	if !i.UATUnverifiable(opRow(opAddressSearch, true)) {
		t.Error("BT has no test-subscriber UAT")
	}
}

func TestInterpreterKeepsLedgerSummariesFreeOfProse(t *testing.T) {
	i := NewInterpreter()
	for _, status := range []int{400, 404, 409, 500, 503} {
		for _, mutates := range []bool{true, false} {
			got := i.Interpret(context.Background(), nil, nil, status, []byte(piiBody), mutates)
			blob, _ := json.Marshal(got)
			if piiPattern.Match(blob) {
				t.Errorf("HTTP %d: interpretation leaked prose: %s", status, blob)
			}
			// The top-level code is read before nested subCodes.
			if got.Code != "ERR-17" {
				t.Errorf("HTTP %d: code = %q", status, got.Code)
			}
			if mutates && got.Retryable {
				t.Errorf("HTTP %d: a write must never be retryable", status)
			}
		}
	}
	cases := []struct {
		status  int
		mutates bool
		outcome string
		retry   bool
	}{
		{200, true, resultcode.OutcomeSuccess, false},
		{201, false, resultcode.OutcomeSuccess, false},
		{400, true, resultcode.OutcomeProviderRejected, false},
		{401, true, resultcode.OutcomeProviderRejected, false},
		{500, true, resultcode.OutcomeOutcomeUnknown, false},
		{500, false, resultcode.OutcomeProviderError, true},
		{429, false, resultcode.OutcomeProviderRejected, true},
		{429, true, resultcode.OutcomeProviderRejected, false},
		{302, true, resultcode.OutcomeOutcomeUnknown, false},
	}
	for _, tc := range cases {
		got := i.Interpret(context.Background(), nil, nil, tc.status, nil, tc.mutates)
		if got.Outcome != tc.outcome || got.Retryable != tc.retry {
			t.Errorf("HTTP %d mutates=%v: outcome=%s retry=%v, want %s %v", tc.status, tc.mutates, got.Outcome, got.Retryable, tc.outcome, tc.retry)
		}
	}
	if body, id, err := i.PrepareBody("POST", []byte(`{"a":1}`)); err != nil || id != "" || string(body) != `{"a":1}` {
		t.Error("PrepareBody must send the body unchanged")
	}
}

func TestTrackingHeaderIsUniquePerRequest(t *testing.T) {
	i := NewInterpreter()
	uuidV4 := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	seen := map[string]bool{}
	for n := 0; n < 200; n++ {
		id := i.PerRequest()[headerTracking]
		if !uuidV4.MatchString(id) || seen[id] {
			t.Fatalf("tracking id %q is not a fresh UUID v4", id)
		}
		seen[id] = true
	}
}

func TestClientIDHeaderComesFromTheCredentialForOrdersOnly(t *testing.T) {
	i := NewInterpreter()
	cred := &domcred.Credential{ClientID: "cid", ClientSecret: "oauth-client-secret", Value: "gateway-client-id",
		ValueKey: domcred.ValueKeyCanonical, HeaderName: "apigw-client-id"}
	got, err := i.Prepare(opRow(opOrderCreate, false), cred)
	if err != nil || got[headerClientID] != "gateway-client-id" || len(got) != 1 {
		t.Errorf("order: %v %v", got, err)
	}
	for _, e := range Catalog() {
		if e.Name == opOrderCreate {
			continue
		}
		if h, err := i.Prepare(opRow(e.Name, false), cred); err != nil || len(h) != 0 {
			t.Errorf("%s must not carry apigw-client-id: %v %v", e.Name, h, err)
		}
	}
}

// Only a value stored under "value" with header_name exactly apigw-client-id
// is sent. Everything else fails closed, and no error names a secret.
func TestClientIDIsRefusedUnlessStoredInItsCanonicalForm(t *testing.T) {
	i := NewInterpreter()
	secrets := []string{"gateway-client-id", "oauth-client-secret"}
	cases := map[string]*domcred.Credential{
		"nil credential":    nil,
		"no value":          {ClientID: "cid", ClientSecret: "oauth-client-secret", HeaderName: "apigw-client-id"},
		"blank value":       {Value: "  ", ValueKey: "value", HeaderName: "apigw-client-id"},
		"no header name":    {Value: "gateway-client-id", ValueKey: "value"},
		"other header name": {Value: "gateway-client-id", ValueKey: "value", HeaderName: "X-Api-Key"},
		"header name case":  {Value: "gateway-client-id", ValueKey: "value", HeaderName: "APIGW-Client-Id"},
		"alias secret":      {Value: "oauth-client-secret", ValueKey: "secret", HeaderName: "apigw-client-id"},
		"alias token":       {Value: "gateway-client-id", ValueKey: "token", HeaderName: "apigw-client-id"},
		"alias api_key":     {Value: "gateway-client-id", ValueKey: "api_key", HeaderName: "apigw-client-id"},
		"unknown origin":    {Value: "gateway-client-id", HeaderName: "apigw-client-id"},
		"alias, no header":  {Value: "oauth-client-secret", ValueKey: "secret", ClientSecret: "oauth-client-secret"},
		"line break":        {Value: "gateway\r\nX-Evil: 1", ValueKey: "value", HeaderName: "apigw-client-id"},
	}
	for name, cred := range cases {
		h, err := i.Prepare(opRow(opOrderCreate, false), cred)
		if err == nil || len(h) != 0 {
			t.Errorf("%s: accepted (%v)", name, h)
			continue
		}
		for _, s := range secrets {
			if strings.Contains(err.Error(), s) {
				t.Errorf("%s: error echoes a secret: %v", name, err)
			}
		}
	}
	if _, err := i.Prepare(opRow(opOrderCreate, false), cases["no value"]); !errors.Is(err, ErrNoClientID) {
		t.Errorf("missing client id = %v", err)
	}
}

// Writes and qualification are reserved for the canonical gateway; the reads,
// appointment search included, are not. Unknown names are reserved.
func TestCanonicalOnlyCoversWritesAndQualification(t *testing.T) {
	i := NewInterpreter()
	want := map[string]bool{
		opAddressSearch: false, opLineAvailability: false, opAppointmentSearch: false,
		opAddressCreate: true, opAppointmentCreate: true, opOrderCreate: true, opQualification: true,
	}
	for _, e := range Catalog() {
		row := &capability.Operation{OperationName: e.Name, HTTPMethod: e.Method, PathTemplate: e.Path}
		if got := i.CanonicalOnly(row); got != want[e.Name] {
			t.Errorf("%s: CanonicalOnly = %v, want %v", e.Name, got, want[e.Name])
		}
		if got := (BroadbandPolicy{}).CanonicalOnly(row); got != want[e.Name] {
			t.Errorf("%s: BroadbandPolicy = %v, want %v", e.Name, got, want[e.Name])
		}
		// A read's name on another method or path is reserved.
		if !i.CanonicalOnly(&capability.Operation{OperationName: e.Name, HTTPMethod: "POST", PathTemplate: "/elsewhere"}) {
			t.Errorf("%s on another path is not reserved", e.Name)
		}
	}
	if !i.CanonicalOnly(opRow("bt_something_else", false)) || !i.CanonicalOnly(nil) {
		t.Error("an unknown operation must be reserved")
	}
}

// ─── SiteContact redaction ───────────────────────────────────────────────────

func TestSiteContactNeverFormatsItsValues(t *testing.T) {
	sub := submission()
	blob, _ := json.Marshal(sub)
	for _, s := range []string{string(blob), testContact.String(), testContact.GoString(), testContact.LogValue().String()} {
		if piiPattern.MatchString(s) {
			t.Errorf("contact leaked through formatting: %s", s)
		}
	}
}
