package providercontract

import (
	"fmt"
	"strings"
	"time"
)

// Canonical provisioning contract (INT-ARC-010).
//
// This is what order-management-provisioning, usage-ingestion-mediation and
// custmr-lfc-kyc consume. No MVNE's field names, status vocabulary or result
// codes appear here, and replacing one MVNE with another must not change a line
// of it.
//
// What is deliberately kept, and why it is not a leak: MSISDN, ICCID and IMEI are
// GSMA-standard identifiers, not one supplier's invention, and the identifier
// registry already registers them as external identifier types (§9). A SOC, by
// contrast, is a T-Mobile service-ordering code and appears nowhere in this file —
// it maps to canonical product and feature references inside the adapter through
// a registered MappingDefinition (INT-ARC-012).

// ─── Operations ──────────────────────────────────────────────────────────────

const (
	// Reads. No side effect, so these are the operations a new connection is
	// certified against first.
	OpSubscriberGet Operation = "provisioning.subscriber.get"
	OpDeviceGet     Operation = "provisioning.device.get"
	// OpSubscriberUsage reads a line's allowance buckets: what is included,
	// used and remaining (MVNO-C business flows, section 6).
	OpSubscriberUsage Operation = "provisioning.subscriber.usage"
	// OpESIMCode reads the code a phone scans to install an eSIM.
	OpESIMCode Operation = "provisioning.esim.code"

	// Writes. Each carries duplicate-effect risk and therefore requires
	// idempotency (INT-API-009).
	OpSIMActivate       Operation = "provisioning.sim.activate"
	OpSubscriberSuspend Operation = "provisioning.subscriber.suspend"
	OpSubscriberRestore Operation = "provisioning.subscriber.restore"
	// OpSubscriberTerminate ends the line permanently: the SIM loses network
	// access and the provider may not allow it back. Distinct from suspend so a
	// caller can never reach it by accident.
	OpSubscriberTerminate Operation = "provisioning.subscriber.terminate"
	// OpSubscriberChangeSIM moves the line to another SIM; the old one stops.
	OpSubscriberChangeSIM Operation = "provisioning.subscriber.change_sim"
	// OpSubscriberChangePlan moves the line to another plan.
	OpSubscriberChangePlan Operation = "provisioning.subscriber.change_plan"
	// OpSubscriberChangeNumber gives the line another number; the old one is lost.
	OpSubscriberChangeNumber Operation = "provisioning.subscriber.change_number"
)

// provisioningOperations is the set this contract version covers. It is not the
// provider's whole surface — ZN-INT-IDD-001 catalogues around forty-six
// operations, registered and certified individually in the capability matrix.
var provisioningOperations = map[Operation]bool{
	OpSubscriberGet:       true,
	OpDeviceGet:           true,
	OpSubscriberUsage:     true,
	OpESIMCode:            true,
	OpSIMActivate:         true,
	OpSubscriberSuspend:   true,
	OpSubscriberRestore:   true,
	OpSubscriberTerminate: true,

	OpSubscriberChangeSIM:    true,
	OpSubscriberChangePlan:   true,
	OpSubscriberChangeNumber: true,
}

// IsProvisioning reports whether an operation belongs to this contract.
func IsProvisioning(op Operation) bool { return provisioningOperations[op] }

// MutatesProvisioningState reports whether an operation can change subscriber
// state at the provider.
//
// Callers use this to decide whether an idempotency key is mandatory, and the
// answer is derived here rather than per call site so two callers cannot disagree
// about whether the same operation has an effect.
func MutatesProvisioningState(op Operation) bool {
	switch op {
	case OpSIMActivate, OpSubscriberSuspend, OpSubscriberRestore, OpSubscriberTerminate,
		OpSubscriberChangeSIM, OpSubscriberChangePlan, OpSubscriberChangeNumber:
		return true
	default:
		return false
	}
}

// ─── Subscriber reference ────────────────────────────────────────────────────

// SubscriberRef identifies a subscriber at the provider.
//
// Both identifiers are optional individually and at least one is required. A
// caller holds whichever it holds: an activation flow has an ICCID before the
// subscriber has a number, and a suspension flow has an MSISDN and may never
// have seen the SIM.
//
// SubscriberID is the ZoikoNex canonical id and is carried for lineage
// (INT-MAP-006) — so an integration record can be traced back to the subscriber
// it acted on — not for the provider, which has never heard of it.
type SubscriberRef struct {
	MSISDN       string `json:"msisdn,omitempty"`
	ICCID        string `json:"iccid,omitempty"`
	SubscriberID string `json:"subscriber_id,omitempty"`
}

// Validate requires at least one provider-resolvable identifier.
func (r SubscriberRef) Validate() error {
	if strings.TrimSpace(r.MSISDN) == "" && strings.TrimSpace(r.ICCID) == "" {
		return NewError(ErrCodeInvalidRequest,
			"a subscriber reference requires an MSISDN or an ICCID", "", "")
	}
	return nil
}

// ─── Service state ───────────────────────────────────────────────────────────

// ServiceState is the canonical subscriber service state.
//
// It is deliberately coarse. Every MVNE has its own richer internal vocabulary,
// and mapping all of it northbound would make the canonical model a union of
// supplier models — which is the coupling the ACL exists to prevent. Core domains
// need to know whether service is running, stopped, or gone.
type ServiceState string

const (
	ServiceActive      ServiceState = "ACTIVE"
	ServiceSuspended   ServiceState = "SUSPENDED"
	ServiceDeactivated ServiceState = "DEACTIVATED"
	// ServicePending covers an in-flight change: an activation or port not yet
	// complete at the provider.
	ServicePending ServiceState = "PENDING"
	// ServiceUnknown is returned when the provider answered but its state does
	// not map to any of the above. Never silently coerced to ACTIVE — a wrong
	// ACTIVE is unbilled service or a billed customer with no signal.
	ServiceUnknown ServiceState = "UNKNOWN"
)

// ─── Reads ───────────────────────────────────────────────────────────────────

// SubscriberGetRequest asks for a subscriber's current state.
type SubscriberGetRequest struct {
	Subscriber SubscriberRef `json:"subscriber"`
}

func (r *SubscriberGetRequest) Validate() error { return r.Subscriber.Validate() }

// SubscriberGetResponse is a subscriber's state in canonical terms.
type SubscriberGetResponse struct {
	Subscriber SubscriberRef `json:"subscriber"`
	State      ServiceState  `json:"state"`
	// PlanReference is the provider's plan identifier mapped to a canonical
	// product reference where a mapping is registered, and left empty where it is
	// not. Empty means "not mapped", never "no plan" — the difference matters to
	// revenue assurance.
	PlanReference string `json:"plan_reference,omitempty"`
	// Features are canonical feature references, mapped from provider codes. An
	// unmapped provider code is omitted rather than passed through, so a SOC
	// cannot reach a core domain by riding in a list.
	Features []string    `json:"features,omitempty"`
	Device   *DeviceInfo `json:"device,omitempty"`
	// ProviderReference is the provider's own handle, diagnostic only.
	ProviderReference string `json:"provider_reference,omitempty"`
}

// DeviceGetRequest asks whether a device can work on the network.
type DeviceGetRequest struct {
	// IMEI identifies one device; TAC identifies a model. One is required.
	IMEI string `json:"imei,omitempty"`
	TAC  string `json:"tac,omitempty"`
}

func (r *DeviceGetRequest) Validate() error {
	if strings.TrimSpace(r.IMEI) == "" && strings.TrimSpace(r.TAC) == "" {
		return NewError(ErrCodeInvalidRequest, "an IMEI or a TAC is required", "", "")
	}
	return nil
}

// DeviceInfo is a device's canonical capability set.
//
// Capabilities are tri-state rather than bool, because "the provider did not
// tell us" and "the provider said no" lead to different product decisions and a
// bool cannot hold both.
type DeviceInfo struct {
	IMEI         string `json:"imei,omitempty"`
	TAC          string `json:"tac,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
	Model        string `json:"model,omitempty"`

	NetworkCompatible  Capable `json:"network_compatible"`
	VoLTECapable       Capable `json:"volte_capable"`
	WiFiCallingCapable Capable `json:"wifi_calling_capable"`
	ESIMCapable        Capable `json:"esim_capable"`
	FiveGCapable       Capable `json:"five_g_capable"`
}

// Capable is a three-valued capability answer.
type Capable string

const (
	CapableYes     Capable = "YES"
	CapableNo      Capable = "NO"
	CapableUnknown Capable = "UNKNOWN"
)

// ─── Writes ──────────────────────────────────────────────────────────────────

// SIMActivateRequest activates a SIM — physical or eSIM — for a subscriber.
type SIMActivateRequest struct {
	Subscriber SubscriberRef `json:"subscriber"`
	// PlanReference is the canonical product the subscriber is activating on. The
	// adapter maps it to the provider's plan code; an unmapped product is an
	// error, never a default plan.
	PlanReference string `json:"plan_reference"`
	// BillingReference is the canonical billing arrangement, for providers that
	// bill us by a code of their own. The adapter maps it to that code and
	// refuses the activation when the provider needs one and none is mapped.
	BillingReference string `json:"billing_reference,omitempty"`
	// PostalCode selects a number pool where the provider needs one to allocate
	// an MSISDN.
	PostalCode string `json:"postal_code,omitempty"`
	// EmergencyAddress is where emergency services are sent for calls made over
	// Wi-Fi. Optional: without it a provider may leave Wi-Fi calling off.
	EmergencyAddress *EmergencyAddress `json:"emergency_address,omitempty"`
	// IdempotencyKey is mandatory. An activation is not safe to repeat: a second
	// one can allocate a second number or bill a second time (INT-API-009).
	IdempotencyKey string `json:"idempotency_key"`
	// ExpectedProviderPlan and ExpectedProviderBillingCode (issue #230) are the
	// provider codes the caller verified the product against. Optional, as a
	// pair: when present the adapter's resolved values must equal them or the
	// activation is refused before anything is sent. They never reach the
	// provider, so they are not part of the provider request or its key.
	ExpectedProviderPlan        string `json:"expected_provider_plan,omitempty"`
	ExpectedProviderBillingCode string `json:"expected_provider_billing_code,omitempty"`
}

// EmergencyAddress is a US street address for emergency calls.
type EmergencyAddress struct {
	Street1    string `json:"street1"`
	Street2    string `json:"street2,omitempty"`
	City       string `json:"city"`
	State      string `json:"state"`
	PostalCode string `json:"postal_code"`
}

// Validate refuses a partial address: a wrong one sends help to the wrong place.
// The error names no address content, because it can reach a log.
func (a *EmergencyAddress) Validate() error {
	digits := strings.Trim(a.PostalCode, "0123456789") == ""
	if strings.TrimSpace(a.Street1) == "" || strings.TrimSpace(a.City) == "" ||
		len(strings.TrimSpace(a.State)) != 2 || len(a.PostalCode) != 5 || !digits {
		return NewError(ErrCodeInvalidRequest,
			"emergency_address needs street1, city, a two-letter state and a five-digit postal_code", "", "")
	}
	return nil
}

// blockedManualReferences are internal SKUs that must never reach a provider
// as a plan or billing reference (issue #226).
var blockedManualReferences = map[string]bool{"DXT0001": true, "DXT0002": true}

// IsBlockedManualReference reports whether v is DXT0001 or DXT0002, ignoring
// case and surrounding space.
func IsBlockedManualReference(v string) bool {
	return blockedManualReferences[strings.ToUpper(strings.TrimSpace(v))]
}

func (r *SIMActivateRequest) Validate() error {
	if err := r.Subscriber.Validate(); err != nil {
		return err
	}
	if r.EmergencyAddress != nil {
		if err := r.EmergencyAddress.Validate(); err != nil {
			return err
		}
	}
	if strings.TrimSpace(r.PlanReference) == "" {
		return NewError(ErrCodeInvalidRequest,
			"plan_reference is required: an activation must not fall back to a default plan", "", "")
	}
	// Issue #226: DXT0001 and DXT0002 are internal SKUs (DriverX Voice Boost
	// add-ons), never a plan or billing reference. Refused before any mapping
	// lookup or dispatch, whoever supplies them.
	if IsBlockedManualReference(r.PlanReference) || IsBlockedManualReference(r.BillingReference) {
		return NewError(ErrCodeInvalidRequest,
			"DXT0001 and DXT0002 are internal SKUs and are never accepted as a plan_reference or billing_reference", "", "")
	}
	if err := validateExpectedCodes(r.ExpectedProviderPlan, r.ExpectedProviderBillingCode, false); err != nil {
		return err
	}
	return requireIdempotency(OpSIMActivate, r.IdempotencyKey)
}

// ServiceChangeRequest suspends or restores service. One shape for both, because
// they are the same operation in opposite directions and a caller composing them
// should not have to learn two.
type ServiceChangeRequest struct {
	Subscriber SubscriberRef `json:"subscriber"`
	// Reason is carried for evidence. A suspension with no recorded reason cannot
	// be explained to the customer it affected.
	Reason         string `json:"reason"`
	IdempotencyKey string `json:"idempotency_key"`
}

func (r *ServiceChangeRequest) Validate(op Operation) error {
	if err := r.Subscriber.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(r.Reason) == "" {
		return NewError(ErrCodeInvalidRequest,
			"reason is required: a service change that cannot be explained later is not one worth making", "", "")
	}
	return requireIdempotency(op, r.IdempotencyKey)
}

// ProvisioningResult is the canonical outcome of a state-changing operation.
type ProvisioningResult struct {
	Subscriber SubscriberRef `json:"subscriber"`
	// State is what the provider reports after the change. It is read back rather
	// than assumed from the request, because "I asked it to suspend" and "it is
	// suspended" are different claims.
	State ServiceState `json:"state"`
	// Confirmed distinguishes an applied effect from an accepted request.
	//
	// A provider that queues provisioning has not done the thing yet, and a
	// caller that treats acceptance as completion will bill for service that is
	// not running. Where Confirmed is false, State is expected to be PENDING and
	// the caller must poll or await an event.
	Confirmed bool `json:"confirmed"`
	// AllocatedMSISDN is set where the provider assigned a number during the
	// operation.
	AllocatedMSISDN   string `json:"allocated_msisdn,omitempty"`
	ProviderReference string `json:"provider_reference,omitempty"`
}

// requireIdempotency enforces INT-API-009 at the contract boundary, so a caller
// cannot omit a key on an effectful operation and discover the consequence in
// production.
func requireIdempotency(op Operation, key string) error {
	if !MutatesProvisioningState(op) {
		return nil
	}
	if strings.TrimSpace(key) == "" {
		return NewError(ErrCodeInvalidRequest,
			fmt.Sprintf("idempotency_key is required for %s: the operation can produce a duplicate provisioning effect (INT-API-009)", op),
			"", "")
	}
	return nil
}

// ─── Subscriber usage ────────────────────────────────────────────────────────

// SubscriberUsageRequest asks for a line's allowance buckets. A provider may
// need both identifiers (Nexus does); its adapter says so.
type SubscriberUsageRequest struct {
	Subscriber SubscriberRef `json:"subscriber"`
}

func (r *SubscriberUsageRequest) Validate() error { return r.Subscriber.Validate() }

// Usage categories.
const (
	UsageData  = "DATA"
	UsageVoice = "VOICE"
	UsageSMS   = "SMS"
)

// Usage scopes: where an allowance can be used.
const (
	ScopeHome                 = "HOME"
	ScopeHomeAndDomesticRoam  = "HOME_AND_DOMESTIC_ROAMING"
	ScopeInternationalRoaming = "INTERNATIONAL_ROAMING"
	// ScopeUnmapped marks a provider scope the adapter does not know. It is
	// never guessed.
	ScopeUnmapped = "UNMAPPED"
)

// Usage units. Amounts stay in the provider's unit, as exact decimal strings:
// converting between GB and MB would assume a base the provider has not
// stated, and a float would lose precision.
var usageUnits = map[string]bool{"B": true, "KB": true, "MB": true, "GB": true, "TB": true, "MINUTE": true, "SECOND": true, "MESSAGE": true}

// ValidUsageUnit reports whether u is a canonical usage unit.
func ValidUsageUnit(u string) bool { return usageUnits[u] }

// Quantity is an exact decimal amount in a canonical unit.
type Quantity struct {
	Amount string `json:"amount"`
	Unit   string `json:"unit"`
}

// UsageBucket is one allowance: what it is for, where it applies, how much it
// holds, how much is used and remains, and whether it is blocking use.
type UsageBucket struct {
	Category  string   `json:"category"`
	Scope     string   `json:"scope"`
	Limit     Quantity `json:"limit"`
	Used      Quantity `json:"used"`
	Remaining Quantity `json:"remaining"`
	// Blocked is true when the provider is stopping use of this allowance.
	Blocked   bool       `json:"blocked"`
	AutoRenew bool       `json:"auto_renew"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// ProviderReference is the provider's own bucket id, diagnostic only.
	ProviderReference string `json:"provider_reference,omitempty"`
}

// SubscriberUsageResponse is a line's allowance buckets, as the provider
// reported them at ReadAt.
type SubscriberUsageResponse struct {
	Subscriber SubscriberRef `json:"subscriber"`
	Buckets    []UsageBucket `json:"buckets"`
	ReadAt     time.Time     `json:"read_at"`
}
