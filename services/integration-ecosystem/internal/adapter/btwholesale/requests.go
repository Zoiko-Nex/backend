package btwholesale

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Request mappings. Field names, @type values and fixed values are the
// handover document's; each builder names the API it follows. Fixed values
// ("Standard", "OrderInformation", "install address", ...) are BT protocol
// constants from the document, not account identifiers.

const contentJSON = "application/json"

func jsonHeaders(extra map[string]string) map[string]string {
	h := map[string]string{"Accept": contentJSON}
	for k, v := range extra {
		h[k] = v
	}
	return h
}

func typeError(want string, got any) error {
	return pc.NewError(pc.ErrCodeInvalidRequest,
		fmt.Sprintf("expected *providercontract.%s, got %T", want, got), "", "")
}

func encode(v any, what string) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "could not encode the BT "+what+" body", "", "")
	}
	return b, nil
}

// btTime is the millisecond form API 6 sends. The DOCX and HTML API 6
// examples differ in precision; which one BT requires is unconfirmed.
func btTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// btTimeSeconds is the form used in the booking and order samples.
func btTimeSeconds(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// ─── API 2: geographic address search (GET) ──────────────────────────────────

func (a *Adapter) buildAddressSearch(canonical any) (*pc.ProviderCall, error) {
	req, ok := canonical.(*pc.AddressSearchRequest)
	if !ok {
		return nil, typeError("AddressSearchRequest", canonical)
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	query := map[string]string{
		"postcode": strings.TrimSpace(req.Postcode),
		// Openreach is the source whose ids are NADs, which line availability
		// and ordering need. The document lists Openreach and Royal Mail.
		"addressSource": "Openreach",
	}
	if req.FuzzyMatch {
		query["isFuzzyMatch"] = "true"
	}
	if req.IncludeTechnologyMarkers {
		// Spelled as the document spells it. If BT's gateway expects the
		// correct spelling this parameter is ignored, not rejected: confirm.
		query["isTechonologyMarkersRequired"] = "true"
	}
	return &pc.ProviderCall{OperationName: opAddressSearch, Query: query, Headers: jsonHeaders(nil)}, nil
}

// ─── API 3: line availability (GET) ──────────────────────────────────────────

func (a *Adapter) buildLineAvailability(canonical any) (*pc.ProviderCall, error) {
	req, ok := canonical.(*pc.LineAvailabilityRequest)
	if !ok {
		return nil, typeError("LineAvailabilityRequest", canonical)
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	a.lineQueried = req.OpenreachAddress
	return &pc.ProviderCall{
		OperationName: opLineAvailability,
		Query: map[string]string{
			"districtCode": strings.TrimSpace(req.OpenreachAddress.DistrictCode),
			"NAD":          strings.TrimSpace(req.OpenreachAddress.NADID),
		},
		// Routes the request to the Openreach XML gateway.
		Headers: jsonHeaders(map[string]string{"Destination-System": "XMLGW"}),
	}, nil
}

// ─── API 4: geographic address registration (POST) ───────────────────────────

type btGeographicAddress struct {
	StreetNr             string                   `json:"streetNr,omitempty"`
	StreetName           string                   `json:"streetName"`
	Postcode             string                   `json:"postcode"`
	Locality             string                   `json:"locality,omitempty"`
	City                 string                   `json:"city"`
	Country              string                   `json:"country"`
	POBox                string                   `json:"poBox,omitempty"`
	Type                 string                   `json:"@type"`
	County               string                   `json:"county,omitempty"`
	GeographicSubAddress []btGeographicSubAddress `json:"geographicSubAddress,omitempty"`
}

type btGeographicSubAddress struct {
	BuildingName string `json:"buildingName,omitempty"`
	SubBuilding  string `json:"subBuilding,omitempty"`
	SubStreet    string `json:"subStreet,omitempty"`
	SubLocality  string `json:"subLocality,omitempty"`
	Type         string `json:"@type"`
}

// btCountry maps the canonical ISO code to the document's "UK". BT Wholesale
// addresses are UK addresses, so any other country is refused.
func btCountry(iso string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(iso)) {
	case "", "GB":
		return "UK", nil
	default:
		return "", pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("BT Wholesale registers UK addresses only; country_code %q is not GB", iso), "", "")
	}
}

func (a *Adapter) buildAddressRegister(canonical any) (*pc.ProviderCall, error) {
	req, ok := canonical.(*pc.AddressRegisterRequest)
	if !ok {
		return nil, typeError("AddressRegisterRequest", canonical)
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	country, err := btCountry(req.Address.CountryCode)
	if err != nil {
		return nil, err
	}
	addr := req.Address
	body := btGeographicAddress{
		StreetNr:   strings.TrimSpace(addr.BuildingNumber),
		StreetName: strings.TrimSpace(addr.StreetName),
		Postcode:   strings.TrimSpace(addr.Postcode),
		Locality:   strings.TrimSpace(addr.Locality),
		City:       strings.TrimSpace(addr.PostTown),
		Country:    country,
		POBox:      strings.TrimSpace(addr.POBox),
		Type:       "BtGeographicAddress",
		County:     strings.TrimSpace(addr.County),
	}
	// postalOrganisation appears in the API 4 sample but has no canonical
	// source, so it is not sent rather than guessed.
	sub := btGeographicSubAddress{
		BuildingName: strings.TrimSpace(addr.BuildingName),
		SubBuilding:  strings.TrimSpace(addr.SubBuilding),
		SubStreet:    strings.TrimSpace(addr.SubStreet),
		SubLocality:  strings.TrimSpace(addr.SubLocality),
		Type:         "BtGeographicSubAddress",
	}
	if sub.BuildingName != "" || sub.SubBuilding != "" || sub.SubStreet != "" || sub.SubLocality != "" {
		body.GeographicSubAddress = []btGeographicSubAddress{sub}
	}
	encoded, err := encode(body, "address registration")
	if err != nil {
		return nil, err
	}
	return &pc.ProviderCall{
		OperationName: opAddressCreate,
		Body:          encoded,
		ContentType:   contentJSON,
		// Routes the address to BT's enterprise ROBT system; the document marks
		// it mandatory for address creation.
		Headers:        jsonHeaders(map[string]string{"target": "Enterprise-ROBT"}),
		IdempotencyKey: req.IdempotencyKey,
	}, nil
}

// ─── API 5: product offering qualification (POST) ────────────────────────────

type btRef struct {
	ID           string `json:"id"`
	ReferredType string `json:"@referredType,omitempty"`
}

type btPlace struct {
	ID           string `json:"id"`
	DistrictID   string `json:"districtId,omitempty"`
	Role         string `json:"role"`
	ReferredType string `json:"@referredType"`
}

type btRelatedParty struct {
	ID           string `json:"id"`
	Role         string `json:"role"`
	Type         string `json:"@type"`
	ReferredType string `json:"@referredType,omitempty"`
	Name         string `json:"name,omitempty"`
}

type btPOQ struct {
	Type                        string           `json:"@type"`
	InstantSyncQualification    bool             `json:"instantSyncQualification"`
	Items                       []btPOQItem      `json:"productOfferingQualificationItem"`
	ProvideAlternative          bool             `json:"provideAlternative"`
	ProvideOnlyAvailable        bool             `json:"provideOnlyAvailable"`
	ProvideUnavailabilityReason bool             `json:"provideUnavailabilityReason"`
	RelatedParty                []btRelatedParty `json:"relatedParty"`
}

type btPOQItem struct {
	ID      string       `json:"id"`
	Action  string       `json:"action"`
	Product btPOQProduct `json:"product"`
	Type    string       `json:"@type"`
}

type btPOQProduct struct {
	Type            string    `json:"@type"`
	ProductOffering btRef     `json:"productOffering"`
	Place           []btPlace `json:"place"`
}

func (a *Adapter) buildQualification(ctx context.Context, canonical any) (*pc.ProviderCall, error) {
	req, ok := canonical.(*pc.OfferingQualifyRequest)
	if !ok {
		return nil, typeError("OfferingQualifyRequest", canonical)
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	family, err := a.translation(ctx, dommap.KindPlan, req.ProductFamilyRef, "product_family_ref")
	if err != nil {
		return nil, err
	}
	cug, err := a.setting(ctx, settingCUG, "the BT CUG id")
	if err != nil {
		return nil, err
	}
	body := btPOQ{
		Type: "btProductOfferingQualification",
		// Synchronous: the canonical response has no callback to wait for.
		InstantSyncQualification: true,
		Items: []btPOQItem{{
			ID: "1", Action: "add", Type: "btProductOfferingQualificationItem",
			Product: btPOQProduct{
				Type:            "Product",
				ProductOffering: btRef{ID: family, ReferredType: "btProductOfferingFamily"},
				Place: []btPlace{{
					ID:           strings.TrimSpace(req.OpenreachAddress.NADID),
					DistrictID:   strings.TrimSpace(req.OpenreachAddress.DistrictCode),
					Role:         "install address",
					ReferredType: "btNADLocationReference",
				}},
			},
		}},
		ProvideAlternative:          req.IncludeAlternatives,
		ProvideOnlyAvailable:        req.AvailableOnly,
		ProvideUnavailabilityReason: req.IncludeUnavailabilityReasons,
		RelatedParty:                []btRelatedParty{{ID: cug, Role: "BtCug", Type: "BTRelatedParty", ReferredType: "Customer"}},
	}
	encoded, err := encode(body, "qualification")
	if err != nil {
		return nil, err
	}
	return &pc.ProviderCall{
		OperationName: opQualification, Body: encoded, ContentType: contentJSON,
		Headers: jsonHeaders(nil), IdempotencyKey: req.IdempotencyKey,
	}, nil
}

// ─── APIs 6 and 7: appointments (POST) ───────────────────────────────────────

type btCharacteristic struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type btValidFor struct {
	StartDateTime string `json:"startDateTime"`
	EndDateTime   string `json:"endDateTime,omitempty"`
}

type btAppointmentProduct struct {
	ProductSpecification btRef              `json:"productSpecification"`
	Characteristic       []btCharacteristic `json:"characteristic"`
	Place                []btPlace          `json:"place,omitempty"`
}

type btAppointmentEntity struct {
	AppointmentType string               `json:"appointmentType"`
	SiteVisitReason string               `json:"siteVisitReason"`
	Product         btAppointmentProduct `json:"product"`
	ID              string               `json:"id"`
	Role            string               `json:"role"`
	ReferredType    string               `json:"@referredType"`
	Type            string               `json:"@type"`
	BaseType        string               `json:"@baseType"`
}

type btTimeSlotRequest struct {
	ValidFor btValidFor `json:"validFor"`
}

type btSearchTimeSlot struct {
	RelatedEntity     []btAppointmentEntity `json:"relatedEntity"`
	RequestedTimeSlot []btTimeSlotRequest   `json:"requestedTimeSlot"`
}

type btAppointment struct {
	RelatedEntity []btAppointmentEntity `json:"relatedEntity"`
	ValidFor      btValidFor            `json:"validFor"`
}

func appointmentEntity(spec string, chars []btCharacteristic, place []btPlace) btAppointmentEntity {
	return btAppointmentEntity{
		AppointmentType: "Standard",
		SiteVisitReason: "Standard",
		Product: btAppointmentProduct{
			ProductSpecification: btRef{ID: spec},
			Characteristic:       chars,
			Place:                place,
		},
		ID:           "1",
		Role:         "OrderInformation",
		ReferredType: "BTProductAppointmentSpecification",
		Type:         "BTProductAppointmentSpecification",
		BaseType:     "RelatedEntity",
	}
}

// appointmentTechnology is the AccessTechnology value APIs 6 and 7 send.
//
// The HTML flow document maps technology and line type onto BT's values:
// SOGEA is "SOGEA New Line" or "SOGEA Existing Line"; FTTP, FTTC and SOADSL
// keep their names for a new or an existing line. ADSL is not in that list,
// but the DOCX API 6 example sends "ADSL", so it is sent as the DOCX shows.
// The two documents conflict on ADSL; that is a question for BT.
func appointmentTechnology(t pc.AccessTechnology, l pc.LineType) (string, error) {
	switch t {
	case pc.AccessFTTP, pc.AccessFTTC, pc.AccessSOADSL, pc.AccessADSL:
		return string(t), nil
	case pc.AccessSOGEA:
		switch l {
		case pc.LineNew:
			return "SOGEA New Line", nil
		case pc.LineExisting:
			return "SOGEA Existing Line", nil
		}
	}
	return "", pc.NewError(pc.ErrCodeInvalidRequest,
		fmt.Sprintf("no documented BT Wholesale appointment value for access_technology %s with line_type %s", t, l), "", "")
}

// appointmentProduct resolves the productFamily header and the
// productSpecification id, both connector settings.
func (a *Adapter) appointmentProduct(ctx context.Context) (family, spec string, err error) {
	if family, err = a.setting(ctx, settingAppointmentProductFamily, "the BT appointment productFamily"); err != nil {
		return "", "", err
	}
	if spec, err = a.setting(ctx, settingAppointmentProductSpec, "the BT appointment productSpecification"); err != nil {
		return "", "", err
	}
	return family, spec, nil
}

func (a *Adapter) buildAppointmentSearch(ctx context.Context, canonical any) (*pc.ProviderCall, error) {
	req, ok := canonical.(*pc.AppointmentSearchRequest)
	if !ok {
		return nil, typeError("AppointmentSearchRequest", canonical)
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	tech, err := appointmentTechnology(req.AccessTechnology, req.LineType)
	if err != nil {
		return nil, err
	}
	family, spec, err := a.appointmentProduct(ctx)
	if err != nil {
		return nil, err
	}
	body := btSearchTimeSlot{
		RelatedEntity: []btAppointmentEntity{appointmentEntity(spec,
			[]btCharacteristic{{Name: "AccessTechnology", Value: tech}},
			[]btPlace{{
				ID:           strings.TrimSpace(req.OpenreachAddress.NADID),
				Role:         "install address",
				ReferredType: "btNADLocationReference",
			}})},
		RequestedTimeSlot: []btTimeSlotRequest{{ValidFor: btValidFor{StartDateTime: btTime(req.EarliestStart)}}},
	}
	encoded, err := encode(body, "appointment search")
	if err != nil {
		return nil, err
	}
	return &pc.ProviderCall{
		OperationName: opAppointmentSearch, Body: encoded, ContentType: contentJSON,
		Headers: jsonHeaders(map[string]string{"productFamily": family}),
	}, nil
}

func (a *Adapter) buildAppointmentBook(ctx context.Context, canonical any) (*pc.ProviderCall, error) {
	req, ok := canonical.(*pc.AppointmentBookRequest)
	if !ok {
		return nil, typeError("AppointmentBookRequest", canonical)
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	tech, err := appointmentTechnology(req.AccessTechnology, req.LineType)
	if err != nil {
		return nil, err
	}
	family, spec, err := a.appointmentProduct(ctx)
	if err != nil {
		return nil, err
	}
	chars := []btCharacteristic{{Name: "AccessTechnology", Value: tech}}
	if dn := strings.TrimSpace(req.DirectoryNumber); dn != "" {
		// The DOCX requires it for FTTC migrations. It is not enforced: the
		// request cannot tell a migration from another existing-line booking.
		chars = append(chars, btCharacteristic{Name: "DirectoryNumber", Value: dn})
	}
	// No address is sent. The DOCX and HTML API 7 examples structure the
	// address differently, so none is sent until BT confirms which, if any,
	// it needs. The slot is booked by its window: both API 7 examples send
	// validFor only, not the slot id API 6 returns.
	body := btAppointment{
		RelatedEntity: []btAppointmentEntity{appointmentEntity(spec, chars, nil)},
		ValidFor: btValidFor{
			StartDateTime: btTimeSeconds(req.Slot.Start),
			EndDateTime:   btTimeSeconds(req.Slot.End),
		},
	}
	encoded, err := encode(body, "appointment booking")
	if err != nil {
		return nil, err
	}
	return &pc.ProviderCall{
		OperationName: opAppointmentCreate, Body: encoded, ContentType: contentJSON,
		Headers:        jsonHeaders(map[string]string{"productFamily": family}),
		IdempotencyKey: req.IdempotencyKey,
	}, nil
}

// ─── API 9: product order (POST) ─────────────────────────────────────────────

type btOrder struct {
	Type                    string           `json:"@type"`
	BaseType                string           `json:"@baseType"`
	ExternalID              string           `json:"externalId"`
	RequestedCompletionDate string           `json:"requestedCompletionDate,omitempty"`
	ProductOrderItem        []btOrderItem    `json:"productOrderItem"`
	RelatedParty            []btRelatedParty `json:"relatedParty"`
}

type btOrderItem struct {
	Type             string            `json:"@type"`
	ID               string            `json:"id"`
	Action           string            `json:"action"`
	BillingAccount   *btRef            `json:"billingAccount,omitempty"`
	Product          btOrderProduct    `json:"product"`
	Appointment      *btAppointmentRef `json:"appointment,omitempty"`
	ProductOrderItem []btOrderItem     `json:"productOrderItem,omitempty"`
}

type btOrderProduct struct {
	Type                  string             `json:"@type"`
	ProductOffering       btRef              `json:"productOffering"`
	Place                 []btOrderPlace     `json:"place,omitempty"`
	ProductCharacteristic []btCharacteristic `json:"productCharacteristic,omitempty"`
	RelatedParty          []btSiteContact    `json:"relatedParty,omitempty"`
}

type btOrderPlace struct {
	Type    string          `json:"@type"`
	ID      string          `json:"id"`
	Role    string          `json:"role"`
	Address *btPlaceAddress `json:"address,omitempty"`
}

type btPlaceAddress struct {
	DistrictCode string `json:"districtCode"`
}

type btSiteContact struct {
	Type          string            `json:"@type"`
	Role          string            `json:"role"`
	GivenName     string            `json:"givenName"`
	FamilyName    string            `json:"familyName"`
	ContactMedium []btContactMedium `json:"contactMedium"`
}

type btContactMedium struct {
	MediumType     string                  `json:"mediumType"`
	Characteristic btContactCharacteristic `json:"characteristic"`
}

type btContactCharacteristic struct {
	ContactType  string `json:"contactType"`
	EmailAddress string `json:"emailAddress"`
}

type btAppointmentRef struct {
	Type             string `json:"@type"`
	ID               string `json:"id"`
	BESAppointmentID string `json:"BESAppointmentId"`
	AppointmentStart string `json:"appointmentStart"`
}

// btEndUserType maps the canonical end-user type. Only "Residential" appears
// in the document; a business value is not guessed.
func btEndUserType(t pc.EndUserType) (string, error) {
	if t == pc.EndUserResidential {
		return "Residential", nil
	}
	return "", pc.NewError(pc.ErrCodeUnsupported,
		fmt.Sprintf("end_user_type %s is not supported for BT Wholesale yet: the document shows only Residential, and BT's value for any other is unconfirmed", t), "", "")
}

func (a *Adapter) buildOrder(ctx context.Context, canonical any) (*pc.ProviderCall, error) {
	sub, ok := canonical.(*pc.OrderSubmission)
	if !ok {
		if _, bare := canonical.(*pc.OrderSubmitRequest); bare {
			// A bare request means no contact was resolved upstream. The order
			// is refused rather than sent without, or with an invented, contact.
			return nil, pc.NewError(pc.ErrCodeInvalidRequest,
				"a BT order needs the site contact resolved upstream (providercontract.OrderSubmission); none was supplied, and none is invented", "", "")
		}
		return nil, typeError("OrderSubmission", canonical)
	}
	if err := sub.Validate(); err != nil {
		return nil, err
	}
	req := sub.Request

	endUser, err := btEndUserType(req.EndUserType)
	if err != nil {
		return nil, err
	}
	offering, err := a.translation(ctx, dommap.KindPlan, req.ProductOfferingRef, "product_offering_ref")
	if err != nil {
		return nil, err
	}
	addOns := make([]string, 0, len(req.AddOnOfferingRefs))
	for i, ref := range req.AddOnOfferingRefs {
		id, err := a.translation(ctx, dommap.KindFeature, ref, fmt.Sprintf("add_on_offering_refs[%d]", i))
		if err != nil {
			return nil, err
		}
		addOns = append(addOns, id)
	}
	billing, err := a.translation(ctx, dommap.KindBillingCode, req.BillingReference, "billing_reference")
	if err != nil {
		return nil, err
	}
	cug, err := a.setting(ctx, settingCUG, "the BT CUG id")
	if err != nil {
		return nil, err
	}
	reseller, err := a.setting(ctx, settingResellerID, "the BT reseller id")
	if err != nil {
		return nil, err
	}
	installType, err := a.setting(ctx, settingInstallTypePrefix+strings.ToLower(string(req.LineType)),
		fmt.Sprintf("the BT install type for line_type %s", req.LineType))
	if err != nil {
		return nil, err
	}

	contact := sub.Contact
	item := btOrderItem{
		Type: "BTProductOrderItem", ID: "1", Action: "add",
		BillingAccount: &btRef{ID: billing},
		Product: btOrderProduct{
			Type:            "BTProductRefOrValue",
			ProductOffering: btRef{ID: offering},
			// Both references, each in its own role: the site address record
			// and the Openreach line. They are never interchanged.
			Place: []btOrderPlace{
				{Type: "btRelatedPlaceRefOrValue", ID: strings.TrimSpace(req.SiteAddress.SiteAddressID), Role: "SiteAddress"},
				{Type: "btRelatedPlaceRefOrValue", ID: strings.TrimSpace(req.OpenreachAddress.NADID), Role: "OpenreachAddress",
					Address: &btPlaceAddress{DistrictCode: strings.TrimSpace(req.OpenreachAddress.DistrictCode)}},
			},
			ProductCharacteristic: []btCharacteristic{
				{Name: "ATT_RT_AccessTechnology", Value: string(req.AccessTechnology)},
				{Name: "ATT_RT_InstallType", Value: installType},
				{Name: "ATT_RT_EndUserType", Value: endUser},
				{Name: "ATT_RT_ContractTerm", Value: strconv.Itoa(req.ContractTerm.Length)},
				{Name: "ATT_RT_ContractTermUnit", Value: "Month"},
				{Name: "ATT_RT_ResellerID", Value: reseller},
			},
			RelatedParty: []btSiteContact{{
				Type:       "BTRelatedParty",
				Role:       "PrimarySiteContact",
				GivenName:  strings.TrimSpace(contact.GivenName),
				FamilyName: strings.TrimSpace(contact.FamilyName),
				ContactMedium: []btContactMedium{{
					MediumType: "email",
					Characteristic: btContactCharacteristic{
						ContactType:  "Primary Work",
						EmailAddress: strings.TrimSpace(contact.Email),
					},
				}},
			}},
		},
	}
	if appt := req.Appointment; appt != nil {
		id := strings.TrimSpace(appt.AppointmentID)
		item.Appointment = &btAppointmentRef{
			Type: "AppointmentRef", ID: id, BESAppointmentID: id,
			AppointmentStart: btTimeSeconds(appt.Start),
		}
	}
	for i, id := range addOns {
		item.ProductOrderItem = append(item.ProductOrderItem, btOrderItem{
			Type: "BTProductOrderItem", ID: fmt.Sprintf("1.%d", i+1), Action: "add",
			Product: btOrderProduct{Type: "BTProductRefOrValue", ProductOffering: btRef{ID: id}},
		})
	}

	body := btOrder{
		Type:             "BTProductOrder",
		BaseType:         "ProductOrder",
		ExternalID:       strings.TrimSpace(req.OrderReference),
		ProductOrderItem: []btOrderItem{item},
		RelatedParty:     []btRelatedParty{{ID: cug, Role: "BtCug", Type: "BTRelatedParty", Name: "BT CUG"}},
	}
	if req.RequestedCompletionDate != nil {
		body.RequestedCompletionDate = btTimeSeconds(*req.RequestedCompletionDate)
	}
	encoded, err := encode(body, "order")
	if err != nil {
		return nil, err
	}
	return &pc.ProviderCall{
		OperationName: opOrderCreate, Body: encoded, ContentType: contentJSON,
		// apigw-client-id is added by the Interpreter from the credential.
		Headers:        jsonHeaders(nil),
		IdempotencyKey: req.IdempotencyKey,
	}, nil
}
