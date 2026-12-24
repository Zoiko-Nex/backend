package btwholesale

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Response mappings. Only fields shown in the document's sample responses are
// read. A field the sample does not show is left empty in the canonical
// response, which means "not reported", never a guessed value.

func unreadable(what string) error {
	return pc.NewError(pc.ErrCodeUnmapped,
		"BT Wholesale answered "+what+" with a 2xx body this adapter cannot read", "", "")
}

// acceptedButUnreadable is for writes: BT said yes in a form we cannot read,
// so the effect may have happened. Reporting a plain failure would invite a
// resubmission.
func acceptedButUnreadable(what string) error {
	return pc.NewError(pc.ErrCodeOutcomeUnknown,
		"BT Wholesale accepted "+what+" but the answer cannot be read; it may have taken effect, so reconcile with BT before repeating it", "", "")
}

func parseTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

// canonicalCountry maps BT's "UK" back to ISO 3166-1 GB. Anything else is not
// reported, rather than passed through as a country code it is not.
func canonicalCountry(bt string) string {
	switch strings.ToUpper(strings.TrimSpace(bt)) {
	case "UK", "GB":
		return "GB"
	default:
		return ""
	}
}

// canonicalTechnology maps a BT technology name onto the canonical set.
func canonicalTechnology(bt string) pc.AccessTechnology {
	switch t := pc.AccessTechnology(strings.ToUpper(strings.TrimSpace(bt))); t {
	case pc.AccessFTTP, pc.AccessSOGEA, pc.AccessFTTC, pc.AccessSOADSL, pc.AccessADSL:
		return t
	default:
		return pc.AccessUnknown
	}
}

// ─── API 2 ───────────────────────────────────────────────────────────────────

type btAddress struct {
	ID         string `json:"id"`
	StreetNr   string `json:"streetNr"`
	StreetName string `json:"streetName"`
	Postcode   string `json:"postcode"`
	City       string `json:"city"`
	Country    string `json:"country"`
	// DistrictCode is not in the API 2 sample. It is read if present, under
	// the name BT uses for it in the order body, because line availability
	// cannot be asked without it.
	DistrictCode string `json:"districtCode"`
}

func (b btAddress) postal() pc.PostalAddress {
	return pc.PostalAddress{
		BuildingNumber: strings.TrimSpace(b.StreetNr),
		StreetName:     strings.TrimSpace(b.StreetName),
		Postcode:       strings.TrimSpace(b.Postcode),
		PostTown:       strings.TrimSpace(b.City),
		CountryCode:    canonicalCountry(b.Country),
	}
}

func parseAddressSearch(body []byte) (any, error) {
	trimmed := bytes.TrimSpace(body)
	var list []btAddress
	if len(trimmed) == 0 || trimmed[0] != '[' || json.Unmarshal(trimmed, &list) != nil {
		return nil, unreadable("an address search")
	}
	resp := &pc.AddressSearchResponse{Candidates: make([]pc.AddressCandidate, 0, len(list))}
	for _, b := range list {
		if strings.TrimSpace(b.ID) == "" {
			// A candidate with no id cannot be checked or ordered against.
			continue
		}
		resp.Candidates = append(resp.Candidates, pc.AddressCandidate{
			OpenreachAddress: pc.OpenreachAddressRef{
				NADID:        strings.TrimSpace(b.ID),
				DistrictCode: strings.TrimSpace(b.DistrictCode),
			},
			Address: b.postal(),
		})
	}
	return resp, nil
}

// ─── API 3 ───────────────────────────────────────────────────────────────────

type btLineAvailability struct {
	LineAvailability *[]struct {
		Technology string `json:"technology"`
		Available  *bool  `json:"available"`
	} `json:"lineAvailability"`
}

func parseLineAvailability(body []byte, queried pc.OpenreachAddressRef) (any, error) {
	var b btLineAvailability
	if json.Unmarshal(body, &b) != nil || b.LineAvailability == nil {
		return nil, unreadable("a line availability check")
	}
	resp := &pc.LineAvailabilityResponse{
		OpenreachAddress: queried,
		Technologies:     make([]pc.TechnologyAvailability, 0, len(*b.LineAvailability)),
	}
	for _, t := range *b.LineAvailability {
		avail := pc.CapableUnknown
		if t.Available != nil {
			avail = pc.CapableNo
			if *t.Available {
				avail = pc.CapableYes
			}
		}
		resp.Technologies = append(resp.Technologies, pc.TechnologyAvailability{
			Technology: canonicalTechnology(t.Technology),
			Available:  avail,
		})
	}
	return resp, nil
}

// ─── API 4 ───────────────────────────────────────────────────────────────────

func parseAddressRegister(body []byte) (any, error) {
	var b btAddress
	if json.Unmarshal(body, &b) != nil || strings.TrimSpace(b.ID) == "" {
		return nil, acceptedButUnreadable("the address registration")
	}
	return &pc.AddressRegisterResponse{
		SiteAddress: pc.SiteAddressRef{SiteAddressID: strings.TrimSpace(b.ID)},
		Address:     b.postal(),
	}, nil
}

// ─── API 5 ───────────────────────────────────────────────────────────────────

// The two documents show different qualification answers. Both are read.
//
//	DOCX: {"id","state":"done","productOfferingQualificationItem":[
//	        {"id","state":"approved","eligibilityUnavailabilityReason":[…]}]}
//	HTML: {"productOfferingQualificationItem":[
//	        {"id","product":{"productOffering":{"id"},"productCharacteristic":[{"name","value"}]}}]}
//
// Each answer item is one offering at the premises: the requested family's,
// or with provideAlternative an alternative. An answer item's id is BT's
// (the HTML answers id "1" to a request item "74"), so it is not read and is
// never related to the request item.
//
// The answer's offering id is not translated. No registered mapping takes a
// qualification answer's offering back to a canonical reference: PLAN maps
// canonical references to the offering ids an order sends and to the
// families a qualification asks about, and the HTML answer's offering ids
// ("SOGEA 0.5_0.5M") are neither. Reversing PLAN could name the wrong
// product, so ProductOfferingRef stays empty, which the contract reads as
// "not mapped".
type btPOQResponse struct {
	ID    string            `json:"id"`
	State string            `json:"state"`
	Items []btPOQAnswerItem `json:"productOfferingQualificationItem"`
}

type btPOQAnswerItem struct {
	State   string            `json:"state"`
	Reasons []json.RawMessage `json:"eligibilityUnavailabilityReason"`
	// Product is read on its own, so a malformed product leaves that
	// offering's characteristics unknown instead of failing the answer.
	Product json.RawMessage `json:"product"`
}

// The productCharacteristic names the HTML documents for a qualification.
const (
	poqTechnology   = "AccessTechnology"
	poqDownloadMbps = "productAdvertisedDownloadSpeed"
	poqUploadMbps   = "productAdvertisedUploadSpeed"
	poqAvailability = "AVAILABILITY_FLAG"
)

// poqValue is one characteristic as the answer gave it. ok is false when it
// was given a value that is not text or a number, or given more than once
// with different values: either way its value is unknown.
type poqValue struct {
	value string
	ok    bool
}

// poqCharacteristics reads a product's documented characteristics. A product
// or characteristic list that is not the documented shape reads as none.
func poqCharacteristics(raw json.RawMessage) map[string]poqValue {
	out := map[string]poqValue{}
	var p struct {
		Characteristics []json.RawMessage `json:"productCharacteristic"`
	}
	if len(bytes.TrimSpace(raw)) == 0 || json.Unmarshal(raw, &p) != nil {
		return out
	}
	for _, c := range p.Characteristics {
		var obj map[string]json.RawMessage
		var name string
		if json.Unmarshal(c, &obj) != nil || json.Unmarshal(obj["name"], &name) != nil {
			continue
		}
		key := ""
		for _, documented := range []string{poqTechnology, poqDownloadMbps, poqUploadMbps, poqAvailability} {
			if strings.EqualFold(strings.TrimSpace(name), documented) {
				key = documented
			}
		}
		if key == "" {
			continue
		}
		v, ok := characteristicValue(obj["value"])
		if prev, seen := out[key]; seen && (!prev.ok || !ok || prev.value != v) {
			out[key] = poqValue{}
			continue
		}
		out[key] = poqValue{value: v, ok: ok}
	}
	return out
}

// characteristicValue reads a value given as JSON text or as a JSON number,
// keeping a number's literal digits so no precision is lost.
func characteristicValue(raw json.RawMessage) (string, bool) {
	var s string
	if len(raw) > 0 && json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s), true
	}
	var n json.Number
	if len(raw) > 0 && json.Unmarshal(raw, &n) == nil {
		return n.String(), true
	}
	return "", false
}

// qualificationTechnology maps the AccessTechnology values the HTML lists for
// a qualification (FTTP, SOGEA, FTTC, SOADSL). Anything else is unknown.
func qualificationTechnology(v poqValue) pc.AccessTechnology {
	if !v.ok {
		return pc.AccessUnknown
	}
	switch t := pc.AccessTechnology(strings.ToUpper(v.value)); t {
	case pc.AccessFTTP, pc.AccessSOGEA, pc.AccessFTTC, pc.AccessSOADSL:
		return t
	default:
		return pc.AccessUnknown
	}
}

// availabilityFlag maps AVAILABILITY_FLAG: Y is YES, N is NO, anything else
// is UNKNOWN.
func availabilityFlag(v poqValue) pc.Capable {
	switch {
	case v.ok && strings.EqualFold(v.value, "Y"):
		return pc.CapableYes
	case v.ok && strings.EqualFold(v.value, "N"):
		return pc.CapableNo
	default:
		return pc.CapableUnknown
	}
}

// decimalMbps is a plain non-negative decimal: digits, optionally a point and
// more digits. No sign, exponent, separator or bare point.
var decimalMbps = regexp.MustCompile(`^([0-9]{1,9})(?:\.([0-9]{1,18}))?$`)

// mbpsToKbps converts a decimal Mbit/s value to integer kbit/s exactly, by
// shifting its digits: "0.5" is 500, "80" is 80000, "0.0625" is not a whole
// number of kbit/s and is refused. A value it cannot convert exactly is
// reported as not convertible, never rounded.
func mbpsToKbps(v poqValue) (int64, bool) {
	m := decimalMbps.FindStringSubmatch(v.value)
	if !v.ok || m == nil {
		return 0, false
	}
	frac := m[2]
	if len(frac) > 3 {
		if strings.Trim(frac[3:], "0") != "" {
			return 0, false
		}
		frac = frac[:3]
	}
	frac += strings.Repeat("0", 3-len(frac))
	whole, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, false
	}
	thousandths, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, false
	}
	return whole*1000 + thousandths, true
}

// qualificationAvailability combines what an item says about availability:
// its state (DOCX: "approved" is the only one shown) and AVAILABILITY_FLAG
// (HTML). Each that is present must give a definite answer, and they must
// agree; otherwise availability is unknown. An unrecognised state is never
// read as a refusal.
func qualificationAvailability(state string, chars map[string]poqValue) pc.Capable {
	var said []pc.Capable
	if s := strings.TrimSpace(state); s != "" {
		if strings.EqualFold(s, "approved") {
			said = append(said, pc.CapableYes)
		} else {
			said = append(said, pc.CapableUnknown)
		}
	}
	if flag, present := chars[poqAvailability]; present {
		said = append(said, availabilityFlag(flag))
	}
	if len(said) == 0 {
		return pc.CapableUnknown
	}
	for _, c := range said {
		if c == pc.CapableUnknown || c != said[0] {
			return pc.CapableUnknown
		}
	}
	return said[0]
}

func parseQualification(body []byte) (any, error) {
	var b btPOQResponse
	if json.Unmarshal(body, &b) != nil {
		return nil, unreadable("a qualification")
	}
	resp := &pc.OfferingQualifyResponse{
		QualificationReference: strings.TrimSpace(b.ID),
		State:                  pc.QualificationUnknown,
		Offerings:              make([]pc.QualifiedOffering, 0, len(b.Items)),
	}
	// "done" is the only state the document shows.
	if strings.EqualFold(strings.TrimSpace(b.State), "done") {
		resp.State = pc.QualificationComplete
	}
	for _, item := range b.Items {
		chars := poqCharacteristics(item.Product)
		o := pc.QualifiedOffering{
			AccessTechnology: qualificationTechnology(chars[poqTechnology]),
			Availability:     qualificationAvailability(item.State, chars),
		}
		// A speed that is absent or not exactly convertible stays zero, which
		// the contract reads as "not stated".
		if kbps, ok := mbpsToKbps(chars[poqDownloadMbps]); ok {
			o.AdvertisedDownloadKbps = kbps
		}
		if kbps, ok := mbpsToKbps(chars[poqUploadMbps]); ok {
			o.AdvertisedUploadKbps = kbps
		}
		for _, raw := range item.Reasons {
			var obj map[string]json.RawMessage
			code := ""
			if json.Unmarshal(raw, &obj) == nil {
				code = tokenAt(obj, "code")
			}
			// Descriptions are not copied: prose stays at the boundary.
			o.UnavailabilityReasons = append(o.UnavailabilityReasons,
				pc.UnavailabilityReason{Code: pc.UnavailabilityUnspecified, ProviderCode: code})
		}
		resp.Offerings = append(resp.Offerings, o)
	}
	return resp, nil
}

// ─── API 6 ───────────────────────────────────────────────────────────────────

type btSlot struct {
	ID       string `json:"id"`
	ValidFor struct {
		StartDateTime string `json:"startDateTime"`
		EndDateTime   string `json:"endDateTime"`
	} `json:"validFor"`
}

func parseAppointmentSearch(body []byte) (any, error) {
	var b struct {
		AvailableTimeSlot *[]btSlot `json:"availableTimeSlot"`
	}
	if json.Unmarshal(body, &b) != nil || b.AvailableTimeSlot == nil {
		return nil, unreadable("an appointment search")
	}
	resp := &pc.AppointmentSearchResponse{Slots: make([]pc.AppointmentSlot, 0, len(*b.AvailableTimeSlot))}
	for _, s := range *b.AvailableTimeSlot {
		start, okS := parseTime(s.ValidFor.StartDateTime)
		end, okE := parseTime(s.ValidFor.EndDateTime)
		if !okS || !okE || !end.After(start) {
			// A slot whose window cannot be read cannot be offered to anyone.
			return nil, unreadable("an appointment search")
		}
		resp.Slots = append(resp.Slots, pc.AppointmentSlot{SlotID: strings.TrimSpace(s.ID), Start: start, End: end})
	}
	return resp, nil
}

// ─── API 7 ───────────────────────────────────────────────────────────────────

func parseAppointmentBook(body []byte) (any, error) {
	var b struct {
		ID               string `json:"id"`
		BESAppointmentID string `json:"BESAppointmentId"`
		State            string `json:"state"`
		Status           string `json:"status"`
		ValidFor         struct {
			StartDateTime string `json:"startDateTime"`
			EndDateTime   string `json:"endDateTime"`
		} `json:"validFor"`
	}
	if json.Unmarshal(body, &b) != nil {
		return nil, acceptedButUnreadable("the appointment booking")
	}
	id := strings.TrimSpace(b.BESAppointmentID)
	if id == "" {
		id = strings.TrimSpace(b.ID)
	}
	if id == "" {
		return nil, acceptedButUnreadable("the appointment booking")
	}
	// Both API 7 examples carry validFor. A booking whose window cannot be
	// read cannot be offered or ordered against, but BT accepted it and may
	// hold an engineer, so it is an unknown outcome: never confirmed, never a
	// plain failure that invites a second booking.
	start, okS := parseTime(b.ValidFor.StartDateTime)
	end, okE := parseTime(b.ValidFor.EndDateTime)
	if !okS || !okE || !end.After(start) {
		return nil, acceptedButUnreadable("the appointment booking")
	}
	res := &pc.AppointmentBookingResult{
		Appointment:       pc.AppointmentRef{AppointmentID: id, Start: start},
		Window:            pc.AppointmentSlot{Start: start, End: end},
		State:             pc.AppointmentUnknown,
		ProviderReference: strings.TrimSpace(b.ID),
	}
	if bookingConfirmed(b.State, b.Status) {
		res.State = pc.AppointmentConfirmed
		res.Confirmed = true
	}
	return res, nil
}

// bookingConfirmed reads API 7's confirmation. The DOCX example reports
// state "confirmed" and the HTML example status "confirmed", so either field
// alone may confirm. When both are present they must both say "confirmed":
// a disagreement is not a confirmation. "confirmed" is the only value either
// document shows; anything else is not a booked engineer.
func bookingConfirmed(state, status string) bool {
	state, status = strings.TrimSpace(state), strings.TrimSpace(status)
	switch {
	case state != "" && status != "":
		return strings.EqualFold(state, "confirmed") && strings.EqualFold(status, "confirmed")
	case state != "":
		return strings.EqualFold(state, "confirmed")
	default:
		return strings.EqualFold(status, "confirmed")
	}
}

// ─── API 9 ───────────────────────────────────────────────────────────────────

// orderAcknowledged reports whether an order answer's state is
// "acknowledged", the only state BT's document shows for an accepted order.
func orderAcknowledged(state string) bool {
	return strings.EqualFold(strings.TrimSpace(state), "acknowledged")
}

func parseOrder(body []byte) (any, error) {
	var b struct {
		ID                      string `json:"id"`
		ExternalID              string `json:"externalId"`
		State                   string `json:"state"`
		RequestedCompletionDate string `json:"requestedCompletionDate"`
	}
	if json.Unmarshal(body, &b) != nil || strings.TrimSpace(b.ID) == "" {
		return nil, acceptedButUnreadable("the order")
	}
	resp := &pc.OrderSubmitResponse{
		OrderReference:         strings.TrimSpace(b.ExternalID),
		ProviderOrderReference: strings.TrimSpace(b.ID),
		State:                  pc.OrderUnknown,
	}
	// "acknowledged" is the only state the document shows: BT took the order.
	// It is not complete, and nothing is live.
	if orderAcknowledged(b.State) {
		resp.State = pc.OrderAcknowledged
		resp.Accepted = true
	}
	if t, ok := parseTime(b.RequestedCompletionDate); ok {
		resp.RequestedCompletionDate = &t
	}
	return resp, nil
}
