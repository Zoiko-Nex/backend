package providercontract

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Canonical fixed-broadband contract (issue #69, stage 2).
//
// This is what a ZoikoNex domain uses to find a premises, see what can be
// delivered there, book an engineer and place a broadband order through a
// FIXED_BROADBAND connector. It is written so a wholesale supplier can be
// replaced without changing a line of it: no supplier's field names, envelope
// types, characteristic names or status vocabulary appear here.
//
// What is deliberately kept, and why it is not a leak: the Openreach NAD key,
// its district code and the UPRN are UK industry identifiers. Every
// Openreach-based wholesaler addresses a line by the same NAD, and the UPRN is
// the national property reference. They are to UK fixed access what MSISDN and
// ICCID are to mobile (see provisioning.go).
//
// What is deliberately absent: closed-user-group ids, reseller ids, wholesale
// billing-account numbers and the supplier's product catalogue codes. Those are
// properties of the commercial relationship between one connection and one
// supplier, so they live in connector configuration or a registered
// MappingDefinition (INT-ARC-012), never in a request. A canonical request that
// carried them would hard-wire a tenant to a supplier account.
//
// Not modelled, because no supplier contract this stage is built from documents
// them: an order-status read, a service test, fault and cease. Order progress
// arrives asynchronously (callbacks, a later stage).

// CapabilityFixedBroadband is a fixed-access wholesale platform: address
// lookup, line availability, product qualification, appointing and ordering.
// Matches connector_type FIXED_BROADBAND (migration 000027).
const CapabilityFixedBroadband Capability = "FIXED_BROADBAND"

// ─── Operations ──────────────────────────────────────────────────────────────

const (
	OpBroadbandAddressSearch     Operation = "broadband.address.search"
	OpBroadbandAddressRegister   Operation = "broadband.address.register"
	OpBroadbandLineAvailability  Operation = "broadband.line.availability"
	OpBroadbandOfferingQualify   Operation = "broadband.offering.qualify"
	OpBroadbandAppointmentSearch Operation = "broadband.appointment.search"
	OpBroadbandAppointmentBook   Operation = "broadband.appointment.book"
	OpBroadbandOrderSubmit       Operation = "broadband.order.submit"
)

// SideEffect classifies what an operation can change at the provider.
//
// It is about effect, not transport. A supplier may implement a search as a
// POST, and that does not make it a write. Equally, a POST whose effect the
// supplier has not documented is not assumed to be a read.
type SideEffect string

const (
	// SideEffectNone: a read. Repeating it changes nothing.
	SideEffectNone SideEffect = "NONE"
	// SideEffectWrite: creates or changes something at the provider. A
	// duplicate can register a second address, hold a second engineer slot or
	// place a second order.
	SideEffectWrite SideEffect = "WRITE"
	// SideEffectUnconfirmed: the provider has not said whether the call has an
	// effect. It is treated as neither a read nor a write. It does not get the
	// read's automatic retry, and it is not called a provisioning-state change,
	// which would make an idempotency key mandatory for something that may not
	// need one.
	SideEffectUnconfirmed SideEffect = "UNCONFIRMED"
)

// OperationSpec is the fixed metadata for one canonical operation. It is
// derived here, once, so a gateway, an adapter and a capability-matrix seed
// cannot disagree about whether the same operation is safe to repeat.
type OperationSpec struct {
	Operation  Operation  `json:"operation"`
	Capability Capability `json:"capability"`
	SideEffect SideEffect `json:"side_effect"`
	// RequiresIdempotencyKey: the request is invalid without one (INT-API-009).
	RequiresIdempotencyKey bool `json:"requires_idempotency_key"`
	// AutoRetrySafe: an ambiguous failure may be retried automatically. Where
	// this is false, the connection's capability-matrix row for the operation
	// must not be is_retryable, and an unknown outcome is reconciled rather
	// than repeated (INT-API-016).
	AutoRetrySafe bool `json:"auto_retry_safe"`
}

// IsRead reports whether the operation has no side effect at the provider.
func (s OperationSpec) IsRead() bool { return s.SideEffect == SideEffectNone }

var broadbandSpecs = map[Operation]OperationSpec{
	OpBroadbandAddressSearch:    broadbandRead(OpBroadbandAddressSearch),
	OpBroadbandLineAvailability: broadbandRead(OpBroadbandLineAvailability),

	// Appointment search is a search, so it is dispatched as a read. But it is
	// a POST, and the supplier has not confirmed that it holds nothing (a
	// provisional slot reservation would be an effect). Until it does, it is
	// not retried automatically: one attempt, never dead-lettered for replay.
	OpBroadbandAppointmentSearch: {
		Operation:              OpBroadbandAppointmentSearch,
		Capability:             CapabilityFixedBroadband,
		SideEffect:             SideEffectNone,
		RequiresIdempotencyKey: false,
		AutoRetrySafe:          false,
	},

	OpBroadbandAddressRegister: broadbandWrite(OpBroadbandAddressRegister),
	OpBroadbandAppointmentBook: broadbandWrite(OpBroadbandAppointmentBook),
	OpBroadbandOrderSubmit:     broadbandWrite(OpBroadbandOrderSubmit),

	// Qualification is a POST, and the supplier does not say whether it creates
	// a lasting qualification record. Until it does, it is not retried
	// automatically and not called a write.
	OpBroadbandOfferingQualify: {
		Operation:              OpBroadbandOfferingQualify,
		Capability:             CapabilityFixedBroadband,
		SideEffect:             SideEffectUnconfirmed,
		RequiresIdempotencyKey: false,
		AutoRetrySafe:          false,
	},
}

func broadbandRead(op Operation) OperationSpec {
	return OperationSpec{Operation: op, Capability: CapabilityFixedBroadband,
		SideEffect: SideEffectNone, RequiresIdempotencyKey: false, AutoRetrySafe: true}
}

func broadbandWrite(op Operation) OperationSpec {
	return OperationSpec{Operation: op, Capability: CapabilityFixedBroadband,
		SideEffect: SideEffectWrite, RequiresIdempotencyKey: true, AutoRetrySafe: false}
}

// IsBroadband reports whether an operation belongs to this contract.
func IsBroadband(op Operation) bool {
	_, ok := broadbandSpecs[op]
	return ok
}

// BroadbandSpec returns the metadata for a broadband operation.
func BroadbandSpec(op Operation) (OperationSpec, bool) {
	s, ok := broadbandSpecs[op]
	return s, ok
}

// BroadbandOperations lists the operations this contract version covers, in a
// stable order.
func BroadbandOperations() []Operation {
	out := make([]Operation, 0, len(broadbandSpecs))
	for op := range broadbandSpecs {
		out = append(out, op)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// requireBroadbandIdempotency enforces INT-API-009 at the contract boundary for
// the operations whose spec requires a key.
func requireBroadbandIdempotency(op Operation, key string) error {
	spec, ok := broadbandSpecs[op]
	if !ok || !spec.RequiresIdempotencyKey {
		return nil
	}
	if strings.TrimSpace(key) == "" {
		return invalid("idempotency_key is required for %s: the operation can produce a duplicate effect at the provider (INT-API-009)", op)
	}
	return nil
}

func invalid(format string, args ...any) error {
	return NewError(ErrCodeInvalidRequest, fmt.Sprintf(format, args...), "", "")
}

// ─── Address references ──────────────────────────────────────────────────────
//
// A premises has two different identifiers in a UK broadband order, and they
// are not interchangeable:
//
//   - OpenreachAddressRef: the Openreach NAD key, which says which line and
//     which exchange the order is for. Line availability, qualification and
//     appointing are all keyed on it.
//   - SiteAddressRef: the wholesaler's own site-address record, created by
//     registering an address. The order's site address is keyed on it.
//
// They are separate types so the compiler, not a reviewer, stops one being
// passed where the other belongs. That type separation is the enforced rule.
//
// Identifier FORMAT is not enforced. The supplier's samples show NADs starting
// "A" and site ids starting "R", but the supplier has not confirmed either
// format. Validate therefore requires only non-empty identifiers without
// whitespace, and the prefix checks are advisory (PrefixAdvisory): they can be
// logged or surfaced for review, never used to refuse a request. They should
// become validation only once the supplier confirms the formats.

// Prefixes observed in the supplier's samples. Unconfirmed; advisory only.
const (
	observedNADPrefix         = 'A'
	observedSiteAddressPrefix = 'R'
)

// OpenreachAddressRef identifies a premises on the Openreach network.
type OpenreachAddressRef struct {
	// NADID is the Openreach NAD (Network Access Designator) address key.
	NADID string `json:"nad_id"`
	// DistrictCode is the Openreach district the NAD belongs to. A NAD is only
	// unique within its district, so the two always travel together.
	DistrictCode string `json:"district_code"`
	// UPRN is the national Unique Property Reference Number, where known.
	// Used for matching, never as a substitute for the NAD.
	UPRN string `json:"uprn,omitempty"`
}

// Validate requires a NAD and its district. A UPRN, if present, must be numeric.
// The NAD's prefix is not checked here; see PrefixAdvisory.
func (r OpenreachAddressRef) Validate() error {
	nad := strings.TrimSpace(r.NADID)
	if nad == "" {
		return invalid("openreach_address.nad_id is required")
	}
	if strings.ContainsAny(nad, " \t") {
		return invalid("openreach_address.nad_id must not contain whitespace")
	}
	district := strings.TrimSpace(r.DistrictCode)
	if district == "" {
		return invalid("openreach_address.district_code is required: a NAD is only unique within its district")
	}
	if !isAlpha(district) {
		return invalid("openreach_address.district_code must be letters only")
	}
	if u := strings.TrimSpace(r.UPRN); u != "" && (!isDigits(u) || len(u) > 12) {
		return invalid("openreach_address.uprn must be numeric, at most 12 digits")
	}
	return nil
}

// PrefixAdvisory returns a note when the NAD does not start with the prefix
// seen in the supplier's samples, and "" otherwise. Advisory only. It never
// makes a request invalid, because the format is unconfirmed.
func (r OpenreachAddressRef) PrefixAdvisory() string {
	return prefixAdvisory("openreach_address.nad_id", r.NADID, observedNADPrefix)
}

// SiteAddressRef identifies the site-address record a wholesaler created when
// the address was registered (OpBroadbandAddressRegister).
type SiteAddressRef struct {
	// SiteAddressID is the wholesaler's site-address id. Samples show an "R"
	// prefix. That format is unconfirmed and not enforced.
	SiteAddressID string `json:"site_address_id"`
}

// Validate requires a site address id. Its prefix is not checked here; see
// PrefixAdvisory.
func (r SiteAddressRef) Validate() error {
	id := strings.TrimSpace(r.SiteAddressID)
	if id == "" {
		return invalid("site_address.site_address_id is required")
	}
	if strings.ContainsAny(id, " \t") {
		return invalid("site_address.site_address_id must not contain whitespace")
	}
	return nil
}

// PrefixAdvisory returns a note when the site address id does not start with
// the prefix seen in the supplier's samples, and "" otherwise. Advisory only.
func (r SiteAddressRef) PrefixAdvisory() string {
	return prefixAdvisory("site_address.site_address_id", r.SiteAddressID, observedSiteAddressPrefix)
}

func prefixAdvisory(field, id string, want byte) string {
	id = strings.TrimSpace(id)
	if id == "" || id[0] == want || id[0] == want+('a'-'A') {
		return ""
	}
	return fmt.Sprintf("%s does not start with %q as the supplier's samples do; the format is unconfirmed, so this is advisory and the request was not refused", field, want)
}

// PostalAddress is a structured UK postal address. Field names are canonical.
// An adapter maps them to the supplier's address model.
type PostalAddress struct {
	BuildingNumber string `json:"building_number,omitempty"`
	BuildingName   string `json:"building_name,omitempty"`
	SubBuilding    string `json:"sub_building,omitempty"`
	StreetName     string `json:"street_name,omitempty"`
	SubStreet      string `json:"sub_street,omitempty"`
	Locality       string `json:"locality,omitempty"`
	SubLocality    string `json:"sub_locality,omitempty"`
	// PostTown is the post town (city).
	PostTown string `json:"post_town,omitempty"`
	County   string `json:"county,omitempty"`
	POBox    string `json:"po_box,omitempty"`
	Postcode string `json:"postcode"`
	// CountryCode is ISO 3166-1 alpha-2 ("GB"). An adapter converts it to
	// whatever the supplier expects.
	CountryCode string `json:"country_code,omitempty"`
}

// validateForRegistration requires enough of an address to create a record:
// a postcode, a street, a post town and a building number or name.
func (a PostalAddress) validateForRegistration() error {
	if strings.TrimSpace(a.Postcode) == "" {
		return invalid("address.postcode is required")
	}
	if strings.TrimSpace(a.StreetName) == "" {
		return invalid("address.street_name is required")
	}
	if strings.TrimSpace(a.PostTown) == "" {
		return invalid("address.post_town is required")
	}
	if strings.TrimSpace(a.BuildingNumber) == "" && strings.TrimSpace(a.BuildingName) == "" {
		return invalid("address.building_number or address.building_name is required")
	}
	if c := a.CountryCode; c != "" && (len(c) != 2 || !isAlpha(c) || strings.ToUpper(c) != c) {
		return invalid("address.country_code must be an uppercase ISO 3166-1 alpha-2 code")
	}
	return nil
}

// ─── Access technology and line type ─────────────────────────────────────────

// AccessTechnology is the canonical access technology.
type AccessTechnology string

const (
	AccessFTTP   AccessTechnology = "FTTP"
	AccessSOGEA  AccessTechnology = "SOGEA"
	AccessFTTC   AccessTechnology = "FTTC"
	AccessSOADSL AccessTechnology = "SOADSL"
	AccessADSL   AccessTechnology = "ADSL"
	// AccessUnknown is used in responses when the provider names a technology
	// that maps to none of the above. It is never valid in a request.
	AccessUnknown AccessTechnology = "UNKNOWN"
)

func (t AccessTechnology) valid() bool {
	switch t {
	case AccessFTTP, AccessSOGEA, AccessFTTC, AccessSOADSL, AccessADSL:
		return true
	default:
		return false
	}
}

func validateTechnology(t AccessTechnology) error {
	if !t.valid() {
		return invalid("access_technology %q is not one of FTTP, SOGEA, FTTC, SOADSL, ADSL", t)
	}
	return nil
}

// LineType says whether the order provides a new line or takes over an
// existing one. Some suppliers need it to pick an appointment type or install
// type, and the canonical caller knows it, so it is explicit, not inferred.
type LineType string

const (
	LineNew      LineType = "NEW"
	LineExisting LineType = "EXISTING"
)

func validateLineType(l LineType) error {
	if l != LineNew && l != LineExisting {
		return invalid("line_type must be NEW or EXISTING")
	}
	return nil
}

// ─── broadband.address.search (read) ─────────────────────────────────────────

// AddressSearchRequest finds Openreach addresses for a postcode.
type AddressSearchRequest struct {
	Postcode string `json:"postcode"`
	// FuzzyMatch asks for approximate matches where the provider supports it.
	FuzzyMatch bool `json:"fuzzy_match,omitempty"`
	// IncludeTechnologyMarkers asks for per-address technology indicators where
	// the provider supports them.
	IncludeTechnologyMarkers bool `json:"include_technology_markers,omitempty"`
}

func (r *AddressSearchRequest) Validate() error {
	if strings.TrimSpace(r.Postcode) == "" {
		return invalid("postcode is required")
	}
	return nil
}

// AddressSearchResponse lists candidate premises.
type AddressSearchResponse struct {
	Candidates []AddressCandidate `json:"candidates"`
}

// AddressCandidate is one premises. It carries the Openreach reference only. A
// site address does not exist until the address is registered.
type AddressCandidate struct {
	OpenreachAddress OpenreachAddressRef `json:"openreach_address"`
	Address          PostalAddress       `json:"address"`
	// PremisesType is the provider's premises classification mapped to a
	// canonical value ("RESIDENTIAL", "BUSINESS") where known.
	PremisesType string `json:"premises_type,omitempty"`
	// ExchangeGroupCode is the serving Openreach exchange group, where returned.
	ExchangeGroupCode string `json:"exchange_group_code,omitempty"`
	// TechnologyMarkers are indicative only. Line availability is the answer.
	TechnologyMarkers []AccessTechnology `json:"technology_markers,omitempty"`
}

// ─── broadband.address.register (write) ──────────────────────────────────────

// AddressRegisterRequest creates the wholesaler's site-address record for a
// premises. It is a write: repeating it can create a second record.
type AddressRegisterRequest struct {
	IdempotencyKey string        `json:"idempotency_key"`
	Address        PostalAddress `json:"address"`
}

func (r *AddressRegisterRequest) Validate() error {
	if err := r.Address.validateForRegistration(); err != nil {
		return err
	}
	return requireBroadbandIdempotency(OpBroadbandAddressRegister, r.IdempotencyKey)
}

// AddressRegisterResponse returns the site address. It is a SiteAddressRef and
// never an Openreach reference, even where a supplier's own documentation
// calls the returned id an address key.
type AddressRegisterResponse struct {
	SiteAddress SiteAddressRef `json:"site_address"`
	Address     PostalAddress  `json:"address"`
}

// ─── broadband.line.availability (read) ──────────────────────────────────────

// LineAvailabilityRequest asks which access technologies a line supports.
type LineAvailabilityRequest struct {
	OpenreachAddress OpenreachAddressRef `json:"openreach_address"`
}

func (r *LineAvailabilityRequest) Validate() error { return r.OpenreachAddress.Validate() }

// LineAvailabilityResponse is the per-technology answer.
type LineAvailabilityResponse struct {
	OpenreachAddress OpenreachAddressRef      `json:"openreach_address"`
	Technologies     []TechnologyAvailability `json:"technologies"`
}

// TechnologyAvailability is one technology's availability. Available is
// three-valued. "The provider did not say" is not "the provider said no".
type TechnologyAvailability struct {
	Technology AccessTechnology `json:"technology"`
	Available  Capable          `json:"available"`
}

// ─── broadband.offering.qualify (side effect unconfirmed) ────────────────────

// OfferingQualifyRequest asks which product offerings can be supplied at a
// premises.
type OfferingQualifyRequest struct {
	OpenreachAddress OpenreachAddressRef `json:"openreach_address"`
	// ProductFamilyRef is a canonical product-family reference that the adapter
	// maps to the supplier's family through a registered mapping. It is never a
	// supplier catalogue code. There is no configured fallback family: the BT
	// Wholesale adapter refuses a qualification without one, before dispatch.
	ProductFamilyRef string `json:"product_family_ref,omitempty"`
	// IncludeAlternatives asks for alternatives where the requested family is
	// unavailable.
	IncludeAlternatives bool `json:"include_alternatives,omitempty"`
	// AvailableOnly omits unavailable offerings.
	AvailableOnly bool `json:"available_only,omitempty"`
	// IncludeUnavailabilityReasons asks for reasons on unavailable offerings.
	IncludeUnavailabilityReasons bool `json:"include_unavailability_reasons,omitempty"`
	// IdempotencyKey is optional. It is forwarded where the provider supports one,
	// but not required, because the operation's side effect is unconfirmed.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

func (r *OfferingQualifyRequest) Validate() error {
	if err := r.OpenreachAddress.Validate(); err != nil {
		return err
	}
	if r.AvailableOnly && r.IncludeUnavailabilityReasons {
		return invalid("available_only and include_unavailability_reasons cannot both be set: an available-only answer has no unavailable offerings to explain")
	}
	return nil
}

// QualificationState is the canonical state of a qualification.
type QualificationState string

const (
	QualificationComplete   QualificationState = "COMPLETE"
	QualificationInProgress QualificationState = "IN_PROGRESS"
	QualificationUnknown    QualificationState = "UNKNOWN"
)

// OfferingQualifyResponse lists qualified offerings.
type OfferingQualifyResponse struct {
	// QualificationReference is the provider's handle, where one is returned.
	QualificationReference string              `json:"qualification_reference,omitempty"`
	State                  QualificationState  `json:"state"`
	Offerings              []QualifiedOffering `json:"offerings"`
}

// QualifiedOffering is one product offering at the premises.
type QualifiedOffering struct {
	// ProductOfferingRef is the supplier's offering mapped to a canonical
	// product reference through a registered mapping. Empty means "not mapped",
	// never "no product". An unmapped offering cannot be ordered.
	ProductOfferingRef string           `json:"product_offering_ref,omitempty"`
	AccessTechnology   AccessTechnology `json:"access_technology"`
	// Advertised speeds are integer kilobits per second (0.5 Mbit/s = 500), so
	// no floating-point value crosses the contract. Zero means not stated.
	AdvertisedDownloadKbps int64                  `json:"advertised_download_kbps,omitempty"`
	AdvertisedUploadKbps   int64                  `json:"advertised_upload_kbps,omitempty"`
	Availability           Capable                `json:"availability"`
	UnavailabilityReasons  []UnavailabilityReason `json:"unavailability_reasons,omitempty"`
}

// UnavailabilityReasonCode is the canonical reason vocabulary. It is kept to
// what can be stated without a supplier's reason catalogue. An adapter maps a
// supplier reason it can classify, and otherwise reports UNSPECIFIED with the
// supplier's code as a diagnostic.
type UnavailabilityReasonCode string

const UnavailabilityUnspecified UnavailabilityReasonCode = "UNSPECIFIED"

// UnavailabilityReason explains why an offering is unavailable.
type UnavailabilityReason struct {
	Code        UnavailabilityReasonCode `json:"code"`
	Description string                   `json:"description,omitempty"`
	// ProviderCode is diagnostic only. A caller must not branch on it.
	ProviderCode string `json:"provider_code,omitempty"`
}

// ─── Appointments ────────────────────────────────────────────────────────────

// AppointmentSlot is an engineer visit window.
type AppointmentSlot struct {
	// SlotID is the provider's slot handle, where it issues one. Informational:
	// a booking is made by the window, and an adapter sends SlotID only if its
	// provider requires it.
	SlotID string    `json:"slot_id,omitempty"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
}

func (s AppointmentSlot) validate() error {
	if s.Start.IsZero() || s.End.IsZero() {
		return invalid("slot.start and slot.end are required")
	}
	if !s.End.After(s.Start) {
		return invalid("slot.end must be after slot.start")
	}
	return nil
}

// AppointmentSearchRequest asks for engineer slots at a premises.
type AppointmentSearchRequest struct {
	OpenreachAddress OpenreachAddressRef `json:"openreach_address"`
	AccessTechnology AccessTechnology    `json:"access_technology"`
	LineType         LineType            `json:"line_type"`
	// ProductOfferingRef is the canonical offering the visit is for. Optional,
	// and not every adapter uses it: an adapter whose provider configures the
	// appointment product per connection ignores it.
	ProductOfferingRef string `json:"product_offering_ref,omitempty"`
	// EarliestStart is the earliest acceptable appointment start.
	EarliestStart time.Time `json:"earliest_start"`
}

func (r *AppointmentSearchRequest) Validate() error {
	if err := r.OpenreachAddress.Validate(); err != nil {
		return err
	}
	if err := validateTechnology(r.AccessTechnology); err != nil {
		return err
	}
	if err := validateLineType(r.LineType); err != nil {
		return err
	}
	if r.EarliestStart.IsZero() {
		return invalid("earliest_start is required")
	}
	return nil
}

// AppointmentSearchResponse lists available slots.
type AppointmentSearchResponse struct {
	Slots []AppointmentSlot `json:"slots"`
}

// AppointmentBookRequest reserves a slot. It is a write: repeating it can hold
// a second engineer visit.
type AppointmentBookRequest struct {
	IdempotencyKey     string              `json:"idempotency_key"`
	OpenreachAddress   OpenreachAddressRef `json:"openreach_address"`
	AccessTechnology   AccessTechnology    `json:"access_technology"`
	LineType           LineType            `json:"line_type"`
	ProductOfferingRef string              `json:"product_offering_ref,omitempty"`
	Slot               AppointmentSlot     `json:"slot"`
	// DirectoryNumber identifies the existing line on a migration, where the
	// provider needs it. Digits only. Never required by validation: whether a
	// booking is a migration cannot be told from the other fields.
	DirectoryNumber string `json:"directory_number,omitempty"`
}

func (r *AppointmentBookRequest) Validate() error {
	if err := r.OpenreachAddress.Validate(); err != nil {
		return err
	}
	if err := validateTechnology(r.AccessTechnology); err != nil {
		return err
	}
	if err := validateLineType(r.LineType); err != nil {
		return err
	}
	if err := r.Slot.validate(); err != nil {
		return err
	}
	if d := strings.TrimSpace(r.DirectoryNumber); d != "" && !isDigits(d) {
		return invalid("directory_number must be digits only")
	}
	return requireBroadbandIdempotency(OpBroadbandAppointmentBook, r.IdempotencyKey)
}

// AppointmentState is the canonical booking state.
type AppointmentState string

const (
	AppointmentConfirmed AppointmentState = "CONFIRMED"
	AppointmentPending   AppointmentState = "PENDING"
	AppointmentRejected  AppointmentState = "REJECTED"
	// AppointmentUnknown: the provider answered, but its state maps to none of
	// the above. Never coerced to CONFIRMED.
	AppointmentUnknown AppointmentState = "UNKNOWN"
)

// AppointmentRef is a booked appointment, as an order refers to it.
type AppointmentRef struct {
	AppointmentID string    `json:"appointment_id"`
	Start         time.Time `json:"start"`
}

func (r AppointmentRef) validate() error {
	if strings.TrimSpace(r.AppointmentID) == "" {
		return invalid("appointment.appointment_id is required when an appointment is given")
	}
	if r.Start.IsZero() {
		return invalid("appointment.start is required when an appointment is given")
	}
	return nil
}

// AppointmentBookingResult is the outcome of a booking.
type AppointmentBookingResult struct {
	Appointment AppointmentRef   `json:"appointment"`
	Window      AppointmentSlot  `json:"window"`
	State       AppointmentState `json:"state"`
	// Confirmed is true only when the provider confirmed the booking. A
	// request it accepted but has not confirmed is not a booked engineer.
	Confirmed         bool   `json:"confirmed"`
	ProviderReference string `json:"provider_reference,omitempty"`
}

// ─── broadband.order.submit (write) ──────────────────────────────────────────

// EndUserType is who the line is for.
type EndUserType string

const (
	EndUserResidential EndUserType = "RESIDENTIAL"
	EndUserBusiness    EndUserType = "BUSINESS"
)

// TermUnit is a contract-term unit.
type TermUnit string

const TermMonth TermUnit = "MONTH"

// ContractTerm is the minimum term ordered.
type ContractTerm struct {
	Length int      `json:"length"`
	Unit   TermUnit `json:"unit"`
}

// OrderSubmitRequest places a broadband order.
//
// It carries the Openreach reference and the site address side by side,
// because a supplier needs both: one says which line, the other which site
// record. Customer details travel as a reference, never as values. See
// CustomerContactRef for the resolution contract.
type OrderSubmitRequest struct {
	// IdempotencyKey is mandatory. A repeated submission can place a second
	// order (INT-API-009).
	IdempotencyKey string `json:"idempotency_key"`
	// OrderReference is the ZoikoNex order id, sent to the provider as our
	// external reference so callbacks and reconciliation can find the order.
	OrderReference string `json:"order_reference"`

	// ProductOfferingRef is the canonical product being ordered, mapped to the
	// supplier's offering through a registered mapping. An unmapped product is
	// an error, never a default offering.
	ProductOfferingRef string `json:"product_offering_ref"`
	// AddOnOfferingRefs are canonical add-on products (equipment, line
	// options), each mapped the same way.
	AddOnOfferingRefs []string `json:"add_on_offering_refs,omitempty"`
	// BillingReference is the canonical billing reference for the order. The
	// adapter resolves the supplier's wholesale billing account from it through
	// connection mappings. It is never the supplier's account number.
	BillingReference string `json:"billing_reference"`

	SiteAddress      SiteAddressRef      `json:"site_address"`
	OpenreachAddress OpenreachAddressRef `json:"openreach_address"`
	// Appointment is the booked engineer visit, where the order needs one.
	Appointment *AppointmentRef `json:"appointment,omitempty"`
	// CustomerContactRef identifies the site contact in the domain that owns
	// party and contact data. It is an opaque identifier, never a name or an
	// email address.
	//
	// Resolution contract (see SiteContactResolver and OrderSubmission):
	//
	//   - The supplier's order needs the primary site contact's given name,
	//     family name and email address. All three are required. A missing one
	//     refuses the order before dispatch. None is defaulted or replaced by a
	//     placeholder.
	//   - The values are resolved from this reference UPSTREAM of the adapter,
	//     through a SiteContactResolver supplied by whoever wires the gateway.
	//     The adapter receives them in-process, as an OrderSubmission, and only
	//     translates them. It never calls another service. With no resolver
	//     configured, an order is refused before dispatch.
	//   - The resolved values exist only in memory for the duration of one
	//     translation and call. They are never cached, and never written to this
	//     request, the invocation ledger, logs, outbox events, DLQ payloads or
	//     canonical error details. Those carry this reference at most.
	CustomerContactRef string `json:"customer_contact_ref"`

	AccessTechnology AccessTechnology `json:"access_technology"`
	LineType         LineType         `json:"line_type"`
	EndUserType      EndUserType      `json:"end_user_type"`
	ContractTerm     ContractTerm     `json:"contract_term"`
	// RequestedCompletionDate is when the service is wanted live, where the
	// caller has a preference.
	RequestedCompletionDate *time.Time `json:"requested_completion_date,omitempty"`
}

func (r *OrderSubmitRequest) Validate() error {
	if strings.TrimSpace(r.OrderReference) == "" {
		return invalid("order_reference is required: without it a callback cannot be matched to the order")
	}
	if strings.TrimSpace(r.ProductOfferingRef) == "" {
		return invalid("product_offering_ref is required: an order must not fall back to a default offering")
	}
	seen := map[string]bool{strings.TrimSpace(r.ProductOfferingRef): true}
	for i, ref := range r.AddOnOfferingRefs {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return invalid("add_on_offering_refs[%d] is empty", i)
		}
		if seen[ref] {
			return invalid("add_on_offering_refs[%d] %q is repeated or duplicates the main offering", i, ref)
		}
		seen[ref] = true
	}
	if strings.TrimSpace(r.BillingReference) == "" {
		return invalid("billing_reference is required")
	}
	if err := r.SiteAddress.Validate(); err != nil {
		return err
	}
	if err := r.OpenreachAddress.Validate(); err != nil {
		return err
	}
	if r.Appointment != nil {
		if err := r.Appointment.validate(); err != nil {
			return err
		}
	}
	if strings.TrimSpace(r.CustomerContactRef) == "" {
		return invalid("customer_contact_ref is required")
	}
	if err := validateTechnology(r.AccessTechnology); err != nil {
		return err
	}
	if err := validateLineType(r.LineType); err != nil {
		return err
	}
	if r.EndUserType != EndUserResidential && r.EndUserType != EndUserBusiness {
		return invalid("end_user_type must be RESIDENTIAL or BUSINESS")
	}
	if r.ContractTerm.Length <= 0 {
		return invalid("contract_term.length must be positive")
	}
	if r.ContractTerm.Unit != TermMonth {
		return invalid("contract_term.unit must be MONTH")
	}
	return requireBroadbandIdempotency(OpBroadbandOrderSubmit, r.IdempotencyKey)
}

// OrderState is the canonical state of a submitted order as the submission
// response reports it. Later progress arrives asynchronously.
type OrderState string

const (
	// OrderAcknowledged: the provider accepted the order for processing. It is
	// not complete, and nothing is live.
	OrderAcknowledged OrderState = "ACKNOWLEDGED"
	OrderRejected     OrderState = "REJECTED"
	OrderPending      OrderState = "PENDING"
	// OrderUnknown: answered, but the state maps to none of the above.
	OrderUnknown OrderState = "UNKNOWN"
)

// OrderSubmitResponse is the outcome of a submission.
type OrderSubmitResponse struct {
	OrderReference string `json:"order_reference"`
	// ProviderOrderReference is the provider's order id, needed to correlate
	// callbacks.
	ProviderOrderReference string     `json:"provider_order_reference,omitempty"`
	State                  OrderState `json:"state"`
	// Accepted distinguishes "the provider took the order" from "the order is
	// done". A caller that bills on Accepted is billing for a line that is not
	// live.
	Accepted                bool       `json:"accepted"`
	RequestedCompletionDate *time.Time `json:"requested_completion_date,omitempty"`
}

// ─── helpers ─────────────────────────────────────────────────────────────────

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isAlpha(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') {
			return false
		}
	}
	return true
}
