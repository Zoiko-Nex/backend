package nexus

import (
	"context"
	"strings"

	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// StatusMapper resolves a provider status string to a canonical service state
// through registered STATUS mappings.
//
// It is separate from PlanMapper so a mapper that knows plans but not statuses
// is still a valid PlanMapper — and an adapter holding one reports UNKNOWN for
// every state rather than guessing.
type StatusMapper interface {
	// ToCanonicalStatus never returns ACTIVE for a status that has no registered
	// mapping. An unmapped or malformed answer is UNKNOWN.
	ToCanonicalStatus(ctx context.Context, providerStatus string) pc.ServiceState
}

// MappingsFor builds the mapper for one connector. The adapter registered at
// startup holds this factory, never a mapper, because a mapper is bound to one
// connector of one tenant and the registry is shared by all of them.
type MappingsFor func(connectorID string) PlanMapper

// RegistryMappings is the production MappingsFor: the INT-ARC-012 mapping
// registry, bound per connector. Every lookup is tenant-filtered by the
// repository from the request context.
func RegistryMappings(repo dommap.Repository) MappingsFor {
	if repo == nil {
		return nil
	}
	return func(connectorID string) PlanMapper { return NewRegisteredPlanMapper(repo, connectorID) }
}

// RegisteredPlanMapper bridges the INT-ARC-012 mapping registry to PlanMapper.
//
// It lives beside the adapter and depends only on the mapping domain, never on a
// repository. The first attempt put it in repository/postgres, which made the
// database layer import a provider adapter to assert it satisfied the interface —
// the dependency running the wrong way, and caught only because the assertion
// made it visible.
//
// The connector is bound at construction rather than passed per call. A mapper
// that could be asked about a different connector's mappings would be one an
// adapter could accidentally resolve through, and a plan code is only meaningful
// against the provider that issued it.
type RegisteredPlanMapper struct {
	mappings    dommap.Repository
	connectorID string
}

// Compile-time proof that the bridge is what the adapter asks for. If the
// interface changes this fails here rather than at a wiring call site.
var (
	_ PlanMapper   = (*RegisteredPlanMapper)(nil)
	_ StatusMapper = (*RegisteredPlanMapper)(nil)
)

// NewRegisteredPlanMapper binds the registry to one connector.
func NewRegisteredPlanMapper(mappings dommap.Repository, connectorID string) *RegisteredPlanMapper {
	return &RegisteredPlanMapper{mappings: mappings, connectorID: connectorID}
}

// ToProviderPlan resolves a canonical product reference to a provider plan code.
//
// An unmapped reference returns an error, and the adapter turns that into a
// refusal rather than a default plan. That chain is the whole point: activating a
// subscriber on whatever the provider treats as a default bills them for
// something nobody chose.
func (m *RegisteredPlanMapper) ToProviderPlan(ctx context.Context, planReference string) (string, error) {
	return m.mappings.ResolveForward(ctx, m.connectorID, dommap.KindPlan, planReference)
}

// ToProviderBillingCode resolves a canonical billing reference to the code Nexus
// bills us under. Unmapped is an error, as for a plan.
func (m *RegisteredPlanMapper) ToProviderBillingCode(ctx context.Context, billingReference string) (string, error) {
	return m.mappings.ResolveForward(ctx, m.connectorID, dommap.KindBillingCode, billingReference)
}

// ToCanonicalPlan resolves a provider plan code back.
//
// An unmapped code returns ("", nil), not an error. The asymmetry with
// ToProviderPlan is deliberate and worth stating: on the way out an unmapped
// product must stop the call, but on the way in a plan code we do not recognise
// must not stop us reading the rest of the subscriber. The adapter leaves
// PlanReference empty, which means "not mapped" rather than "no plan" — a
// distinction revenue assurance needs.
func (m *RegisteredPlanMapper) ToCanonicalPlan(ctx context.Context, providerPlanCode string) (string, error) {
	canonical, err := m.mappings.ResolveReverse(ctx, m.connectorID, dommap.KindPlan, providerPlanCode)
	if err != nil {
		return "", nil
	}
	return canonical, nil
}

// ToCanonicalFeatures maps provider feature codes (T-Mobile SOCs) to canonical
// feature references, dropping any it does not recognise.
//
// Dropping rather than passing through is what keeps a SOC from reaching a core
// domain by riding in a list. An unrecognised code is not silently lost, though:
// it is absent from the canonical response, and the count difference is what a
// reconciliation check would notice.
func (m *RegisteredPlanMapper) ToCanonicalFeatures(ctx context.Context, providerCodes []string) ([]string, error) {
	out := make([]string, 0, len(providerCodes))
	for _, code := range providerCodes {
		canonical, err := m.mappings.ResolveReverse(ctx, m.connectorID, dommap.KindFeature, code)
		if err != nil || canonical == "" {
			continue
		}
		out = append(out, canonical)
	}
	return out, nil
}

// ToCanonicalStatus resolves a provider status through the connector's
// registered STATUS mappings.
//
// The Nexus status vocabulary has never been captured (the G1 corpus is empty),
// so no status string is known to mean ACTIVE until someone records the mapping
// and a second identity registers it. Until then every state is UNKNOWN, which is
// the honest answer: a wrong ACTIVE is unbilled service or a billed customer with
// no signal.
func (m *RegisteredPlanMapper) ToCanonicalStatus(ctx context.Context, providerStatus string) pc.ServiceState {
	providerStatus = strings.TrimSpace(providerStatus)
	if providerStatus == "" {
		return pc.ServiceUnknown
	}
	canonical, err := m.mappings.ResolveReverse(ctx, m.connectorID, dommap.KindStatus, providerStatus)
	if err != nil {
		return pc.ServiceUnknown
	}
	return CanonicalServiceState(canonical)
}

// CanonicalServiceState accepts only the four definite canonical states. A
// mapping whose canonical value is anything else — a typo, "LIVE", "UNKNOWN" —
// is UNKNOWN rather than trusted.
func CanonicalServiceState(value string) pc.ServiceState {
	switch s := pc.ServiceState(strings.ToUpper(strings.TrimSpace(value))); s {
	case pc.ServiceActive, pc.ServiceSuspended, pc.ServiceDeactivated, pc.ServicePending:
		return s
	default:
		return pc.ServiceUnknown
	}
}
