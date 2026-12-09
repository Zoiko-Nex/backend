package btwholesale

import (
	"bytes"
	"encoding/json"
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

type btPOQResponse struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Items []struct {
		ID      string            `json:"id"`
		State   string            `json:"state"`
		Reasons []json.RawMessage `json:"eligibilityUnavailabilityReason"`
	} `json:"productOfferingQualificationItem"`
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
		o := pc.QualifiedOffering{AccessTechnology: pc.AccessUnknown, Availability: pc.CapableUnknown}
		// "approved" is the only item state the document shows. No other is
		// read as a refusal: an unrecognised state is unknown.
		if strings.EqualFold(strings.TrimSpace(item.State), "approved") {
			o.Availability = pc.CapableYes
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
	start, _ := parseTime(b.ValidFor.StartDateTime)
	end, _ := parseTime(b.ValidFor.EndDateTime)
	res := &pc.AppointmentBookingResult{
		Appointment:       pc.AppointmentRef{AppointmentID: id, Start: start},
		Window:            pc.AppointmentSlot{Start: start, End: end},
		State:             pc.AppointmentUnknown,
		ProviderReference: strings.TrimSpace(b.ID),
	}
	// "confirmed" is the only state the document shows. Anything else is not
	// a booked engineer.
	if strings.EqualFold(strings.TrimSpace(b.State), "confirmed") {
		res.State = pc.AppointmentConfirmed
		res.Confirmed = true
	}
	return res, nil
}

// ─── API 9 ───────────────────────────────────────────────────────────────────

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
	if strings.EqualFold(strings.TrimSpace(b.State), "acknowledged") {
		resp.State = pc.OrderAcknowledged
		resp.Accepted = true
	}
	if t, ok := parseTime(b.RequestedCompletionDate); ok {
		resp.RequestedCompletionDate = &t
	}
	return resp, nil
}
