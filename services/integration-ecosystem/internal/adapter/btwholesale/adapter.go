// Package btwholesale is the anti-corruption layer for BT Wholesale, the
// fixed-broadband supplier for Zoiko Broadband (issue #69, stage 3).
//
// This is the only place BT request shapes, field names, headers and state
// strings may appear. Everything above it speaks the canonical
// FIXED_BROADBAND contract (providercontract/broadband.go).
//
// # Source
//
// The April 2026 handover document ("BT Wholesale API Endpoints – Integration
// Guide", 06 April 2026) is the primary reference; the HTML flow document is
// supplementary. Where they disagree, the DOCX is followed and the
// disagreement is recorded in API.INTEGRATION.md for BT to confirm. No
// credential value from either document appears in this package.
//
// # What is here
//
//   - Build and Parse for APIs 2-7 and 9, using the documented paths (see
//     catalog.go), methods, headers and request fields.
//   - Interpreter: ledger classification without BT error prose, effect-based
//     retry suppression, and the per-request APIGW-Tracking-Header and
//     operation-scoped apigw-client-id headers (interpreter.go).
//   - ParseNotification for the API 8 order notification (notification.go).
//     It is not wired to any inbound route.
//
// # What is deliberately not here
//
//   - Authentication. The connector is OAUTH2_CLIENT_CREDENTIALS, served by
//     the provider-neutral token source. An adapter never sees a secret.
//   - Provider identifiers. CUG, reseller, billing account, offering, add-on,
//     product family and install-type values are never compiled in. They
//     resolve per connector from its registered mappings (settings.go), and
//     an unmapped value refuses the call.
//   - Contact lookup. An order's site contact arrives resolved, in-process,
//     as a providercontract.OrderSubmission. The adapter calls no service.
//   - Order status and service test. Undocumented, so not implemented.
package btwholesale

import (
	"context"
	"fmt"
	"strings"

	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// ProviderName is the connectors.provider_name this adapter serves.
const ProviderName = "bt-wholesale"

// apiVersion pins what the adapter was built against. BT's paths carry their
// own versions (v1 address and line availability, v4 TMF APIs); this names
// the document those paths come from, because no single BT API version
// covers them all.
const apiVersion = "handover-2026-04-06"

// IsProvider reports whether a connector's provider_name names BT Wholesale.
func IsProvider(providerName string) bool {
	return strings.EqualFold(strings.TrimSpace(providerName), ProviderName)
}

// Mappings is the slice of the INT-ARC-012 mapping registry this adapter
// reads. The postgres MappingRepository satisfies it.
type Mappings interface {
	ResolveForward(ctx context.Context, connectorID string, kind dommap.Kind, canonicalValue string) (string, error)
}

// Adapter implements providercontract.Adapter for BT Wholesale.
//
// The registered instance holds only the mapping registry. The gateway binds
// it to the resolved connector per call (ForConnector), so every BT
// identifier comes from that connector's mappings, and through the
// repository's tenant filter, that tenant's.
type Adapter struct {
	mappings    Mappings
	connectorID string

	// lineQueried is the address a line-availability call asked about, kept
	// for its Parse on the same bound instance. Never set on the shared
	// registered instance, which is never used to Build.
	lineQueried pc.OpenreachAddressRef
}

// New builds the adapter the gateway registers. With nil mappings every call
// that needs a BT identifier is refused.
func New(mappings Mappings) *Adapter { return &Adapter{mappings: mappings} }

// ForConnector returns a fresh adapter bound to one connector.
func (a *Adapter) ForConnector(connectorID string) pc.Adapter {
	return &Adapter{mappings: a.mappings, connectorID: connectorID}
}

func (a *Adapter) Provider() string          { return ProviderName }
func (a *Adapter) Capability() pc.Capability { return pc.CapabilityFixedBroadband }
func (a *Adapter) APIVersion() string        { return apiVersion }

// Operations lists every canonical broadband operation. Which are dispatched
// is the gateway's decision; qualification, for one, is not.
func (a *Adapter) Operations() []pc.Operation {
	out := make([]pc.Operation, 0, len(catalog))
	for _, e := range catalog {
		out = append(out, e.CanonicalOp)
	}
	return out
}

// Build translates a canonical request into a BT call.
func (a *Adapter) Build(ctx context.Context, op pc.Operation, canonical any) (*pc.ProviderCall, error) {
	if a.connectorID == "" {
		// The registered instance is shared across tenants; only a bound one
		// may resolve mappings or hold per-call state.
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			"the BT Wholesale adapter must be bound to a connector before it can build a call", "", "")
	}
	switch op {
	case pc.OpBroadbandAddressSearch:
		return a.buildAddressSearch(canonical)
	case pc.OpBroadbandLineAvailability:
		return a.buildLineAvailability(canonical)
	case pc.OpBroadbandAddressRegister:
		return a.buildAddressRegister(canonical)
	case pc.OpBroadbandOfferingQualify:
		return a.buildQualification(ctx, canonical)
	case pc.OpBroadbandAppointmentSearch:
		return a.buildAppointmentSearch(ctx, canonical)
	case pc.OpBroadbandAppointmentBook:
		return a.buildAppointmentBook(ctx, canonical)
	case pc.OpBroadbandOrderSubmit:
		return a.buildOrder(ctx, canonical)
	default:
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("the BT Wholesale adapter does not implement %q", op), "", "")
	}
}

// Parse translates a BT answer into the canonical response, or a canonical
// error that carries no BT prose.
func (a *Adapter) Parse(_ context.Context, op pc.Operation, status int, body []byte) (any, error) {
	if status < 200 || status > 299 {
		return nil, errorFor(op, status, body)
	}
	switch op {
	case pc.OpBroadbandAddressSearch:
		return parseAddressSearch(body)
	case pc.OpBroadbandLineAvailability:
		return parseLineAvailability(body, a.lineQueried)
	case pc.OpBroadbandAddressRegister:
		return parseAddressRegister(body)
	case pc.OpBroadbandOfferingQualify:
		return parseQualification(body)
	case pc.OpBroadbandAppointmentSearch:
		return parseAppointmentSearch(body)
	case pc.OpBroadbandAppointmentBook:
		return parseAppointmentBook(body)
	case pc.OpBroadbandOrderSubmit:
		return parseOrder(body)
	default:
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("the BT Wholesale adapter cannot parse %q", op), "", "")
	}
}

var (
	_ pc.Adapter         = (*Adapter)(nil)
	_ pc.ConnectionBound = (*Adapter)(nil)
)
