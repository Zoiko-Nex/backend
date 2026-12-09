package btwholesale

import (
	"fmt"
	"strings"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// The BT Wholesale capability matrix.
//
// Every path and method here is taken from the April 2026 handover document
// ("BT Wholesale API Endpoints – Integration Guide", 06 April 2026), APIs 2 to 7
// and 9. Registering an operation is what authorises the platform to call it
// with the connector's credential; an operation absent from here cannot be
// invoked at all.
//
// Deliberately absent:
//
//   - API 1 (POST /oauth/accesstoken). It is how the connection authenticates,
//     handled by the OAuth2 client-credentials token source, not a business
//     operation. Registered, it would be sent with a bearer token already
//     attached.
//   - API 8 (order notification). It is inbound: BT calls us. See
//     notification.go.
//   - API 10. It is a second example of API 4 against another address, not a
//     separate operation.
//   - Order status and service test. No document describes them, so no path
//     is guessed.

// Capability-matrix operation names. Prefixed bt_ because each names a
// provider path, not a canonical action.
const (
	opAddressSearch     = "bt_geographic_address_search"
	opLineAvailability  = "bt_line_availability"
	opAddressCreate     = "bt_geographic_address_create"
	opQualification     = "bt_product_offering_qualification"
	opAppointmentSearch = "bt_appointment_search_time_slot"
	opAppointmentCreate = "bt_appointment_create"
	opOrderCreate       = "bt_product_order_create"
)

// CatalogEntry is one registrable BT operation.
type CatalogEntry struct {
	Name   string
	Method string
	Path   string
	// DocRef is the API number in the handover document.
	DocRef      string
	CanonicalOp pc.Operation
	Description string
	// RequiresClientID marks an operation the document shows carrying the
	// apigw-client-id header. The value is held in the connector's Vault
	// credential and attached by the RequestDecorator, never by the adapter.
	RequiresClientID bool
}

// Spec is the canonical operation spec this entry inherits. Retry and effect
// classification come from the canonical contract, so the matrix, the
// adapter and the gateway cannot disagree.
func (e CatalogEntry) Spec() pc.OperationSpec {
	s, _ := pc.BroadbandSpec(e.CanonicalOp)
	return s
}

// Retryable reports whether the operation may be retried automatically. Only
// address search and line availability are.
func (e CatalogEntry) Retryable() bool { return e.Spec().AutoRetrySafe }

var catalog = []CatalogEntry{
	{
		Name: opAddressSearch, Method: "GET", DocRef: "API 2",
		Path:        "/common/geographicAddressManagement/v1/geographicAddress",
		CanonicalOp: pc.OpBroadbandAddressSearch,
		Description: "Geographic address search by postcode. Returns the Openreach address id (NAD) used by line availability and ordering. Read.",
	},
	{
		Name: opLineAvailability, Method: "GET", DocRef: "API 3",
		Path:        "/v1/line-availability/line",
		CanonicalOp: pc.OpBroadbandLineAvailability,
		Description: "Line availability by NAD and district code, routed to the Openreach XML gateway (Destination-System: XMLGW). Read.",
	},
	{
		Name: opAddressCreate, Method: "POST", DocRef: "API 4 (API 10 is a second example)",
		Path:        "/common/geographicAddressManagement/v1/geographicAddress",
		CanonicalOp: pc.OpBroadbandAddressRegister,
		Description: "Registers a full address in BT's address repository (target: Enterprise-ROBT). Returns the site address id ordered against. Write: never retried.",
	},
	{
		Name: opQualification, Method: "POST", DocRef: "API 5",
		Path:        "/hubco/tmf/productOfferingQualification/v4/productOfferingQualification",
		CanonicalOp: pc.OpBroadbandOfferingQualify,
		Description: "Product offering qualification. Side effect unconfirmed by BT: never retried, and refused by the canonical gateway until confirmed.",
	},
	{
		Name: opAppointmentSearch, Method: "POST", DocRef: "API 6",
		Path:        "/common/appointmentManagement/v4/searchTimeSlot",
		CanonicalOp: pc.OpBroadbandAppointmentSearch,
		Description: "Engineer time-slot search. A POST whose lack of effect BT has not confirmed: never retried automatically.",
	},
	{
		Name: opAppointmentCreate, Method: "POST", DocRef: "API 7",
		Path:        "/common/appointmentManagement/v4/appointment",
		CanonicalOp: pc.OpBroadbandAppointmentBook,
		Description: "Books an engineer appointment. Write: never retried.",
	},
	{
		Name: opOrderCreate, Method: "POST", DocRef: "API 9",
		Path:             "/hubco/tmf/productOrderingManagement/v4/productOrder",
		CanonicalOp:      pc.OpBroadbandOrderSubmit,
		RequiresClientID: true,
		Description:      "Places a broadband product order. Carries apigw-client-id from the connector credential. Write: never retried.",
	},
}

// Catalog returns every registrable BT operation, reads first.
func Catalog() []CatalogEntry {
	out := make([]CatalogEntry, 0, len(catalog))
	for _, e := range catalog {
		if e.Retryable() {
			out = append(out, e)
		}
	}
	for _, e := range catalog {
		if !e.Retryable() {
			out = append(out, e)
		}
	}
	return out
}

// Lookup finds a catalogue entry by capability-matrix operation name.
func Lookup(name string) (CatalogEntry, bool) {
	for _, e := range catalog {
		if e.Name == name {
			return e, true
		}
	}
	return CatalogEntry{}, false
}

func entryFor(op pc.Operation) (CatalogEntry, bool) {
	for _, e := range catalog {
		if e.CanonicalOp == op {
			return e, true
		}
	}
	return CatalogEntry{}, false
}

// ValidateCatalog checks the catalogue's own invariants. Run from a test: a
// malformed catalogue is a source defect.
func ValidateCatalog() error {
	seenName := map[string]bool{}
	seenRoute := map[string]bool{}
	seenOp := map[pc.Operation]bool{}
	for _, e := range catalog {
		switch {
		case !strings.HasPrefix(e.Name, "bt_"):
			return fmt.Errorf("%s: operation name must be prefixed bt_", e.Name)
		case seenName[e.Name]:
			return fmt.Errorf("%s: duplicate operation name", e.Name)
		case !strings.HasPrefix(e.Path, "/") || strings.Contains(e.Path, ".."):
			return fmt.Errorf("%s: path must start with / and must not contain ..", e.Name)
		case e.Method != "GET" && e.Method != "POST":
			return fmt.Errorf("%s: method %q is not one the document uses", e.Name, e.Method)
		case !pc.IsBroadband(e.CanonicalOp):
			return fmt.Errorf("%s: canonical operation %q is not a broadband operation", e.Name, e.CanonicalOp)
		case seenOp[e.CanonicalOp]:
			return fmt.Errorf("%s: canonical operation %q is implemented twice", e.Name, e.CanonicalOp)
		case strings.TrimSpace(e.Description) == "":
			return fmt.Errorf("%s: description is required", e.Name)
		case e.Method == "GET" && !e.Spec().IsRead():
			return fmt.Errorf("%s: a GET must implement a read", e.Name)
		}
		route := e.Method + " " + e.Path
		if seenRoute[route] {
			return fmt.Errorf("%s: %s is already registered under another name", e.Name, route)
		}
		seenName[e.Name], seenRoute[route], seenOp[e.CanonicalOp] = true, true, true
	}
	if len(seenOp) != len(pc.BroadbandOperations()) {
		return fmt.Errorf("catalogue implements %d of %d broadband operations", len(seenOp), len(pc.BroadbandOperations()))
	}
	return nil
}
