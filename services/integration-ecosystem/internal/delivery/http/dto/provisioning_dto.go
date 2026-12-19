package dto

import "time"

// Canonical provisioning read responses (ED-2026-08 §6 / D-4).
//
// Explicit DTOs so nothing reaches the wire by accident (ZN-ADR-018). MSISDN,
// ICCID and IMEI are personal data (INT-DPR-006): the caller already holds the
// full values it asked about, so the response carries only the last four digits
// — enough to correlate, not enough to re-identify. A TAC identifies a device
// model, not a person, and is returned as is.

// ProviderCallMeta is the provenance every canonical provider response carries.
type ProviderCallMeta struct {
	// Provider is diagnostic only; a caller must not branch on it.
	Provider           string `json:"provider"`
	ProviderAPIVersion string `json:"provider_api_version"`
	ContractVersion    string `json:"contract_version"`
	InvocationID       string `json:"invocation_id"`
	Attempts           int    `json:"attempts"`
	DurationMs         int    `json:"duration_ms"`
	// UAT is true when the call ran in UAT on production (ZN-INT-IDD-001 §15).
	UAT bool `json:"uat,omitempty"`
}

// SubscriberRefResponse identifies the subscriber without disclosing it.
type SubscriberRefResponse struct {
	MSISDNLast4 string `json:"msisdn_last4,omitempty"`
	ICCIDLast4  string `json:"iccid_last4,omitempty"`
}

// SubscriberLookupResult is a subscriber's canonical provisioning state.
type SubscriberLookupResult struct {
	Subscriber SubscriberRefResponse `json:"subscriber"`
	// State is ACTIVE, SUSPENDED, DEACTIVATED, PENDING or UNKNOWN. UNKNOWN means
	// the provider's status has no registered STATUS mapping — never ACTIVE.
	State string `json:"state"`
	// PlanReference is empty when the provider plan has no registered mapping:
	// "not mapped", not "no plan".
	PlanReference string              `json:"plan_reference,omitempty"`
	Features      []string            `json:"features,omitempty"`
	Device        *DeviceLookupResult `json:"device,omitempty"`
	// ProviderReference is diagnostic only, with long digit runs masked.
	ProviderReference string `json:"provider_reference,omitempty"`
}

// DeviceLookupResult is a device's canonical capability set. Each capability is
// YES, NO or UNKNOWN.
type DeviceLookupResult struct {
	IMEILast4          string `json:"imei_last4,omitempty"`
	TAC                string `json:"tac,omitempty"`
	Manufacturer       string `json:"manufacturer,omitempty"`
	Model              string `json:"model,omitempty"`
	NetworkCompatible  string `json:"network_compatible"`
	VoLTECapable       string `json:"volte_capable"`
	WiFiCallingCapable string `json:"wifi_calling_capable"`
	ESIMCapable        string `json:"esim_capable"`
	FiveGCapable       string `json:"five_g_capable"`
}

// SubscriberLookupResponse is the body of POST /v1/providers/provisioning/subscribers/lookup.
type SubscriberLookupResponse struct {
	Response SubscriberLookupResult `json:"response"`
	ProviderCallMeta
}

// DeviceLookupResponse is the body of POST /v1/providers/provisioning/devices/lookup.
type DeviceLookupResponse struct {
	Response DeviceLookupResult `json:"response"`
	ProviderCallMeta
}

// SubscriberUsageResponse is the body of POST /v1/providers/provisioning/subscribers/usage.
type SubscriberUsageResponse struct {
	Response SubscriberUsageResult `json:"response"`
	ProviderCallMeta
}

// SubscriberUsageResult is a line's allowance buckets in canonical terms.
// Identifiers are masked to their last four digits.
type SubscriberUsageResult struct {
	Subscriber SubscriberRefResponse `json:"subscriber"`
	Buckets    []UsageBucketResponse `json:"buckets"`
	ReadAt     time.Time             `json:"read_at"`
}

// UsageQuantity is an exact decimal amount in a canonical unit.
type UsageQuantity struct {
	Amount string `json:"amount"`
	Unit   string `json:"unit"`
}

// UsageBucketResponse is one allowance. ProviderReference is the provider's
// bucket id, diagnostic only.
type UsageBucketResponse struct {
	Category          string        `json:"category"`
	Scope             string        `json:"scope"`
	Limit             UsageQuantity `json:"limit"`
	Used              UsageQuantity `json:"used"`
	Remaining         UsageQuantity `json:"remaining"`
	Blocked           bool          `json:"blocked"`
	AutoRenew         bool          `json:"auto_renew"`
	ExpiresAt         *time.Time    `json:"expires_at,omitempty"`
	ProviderReference string        `json:"provider_reference,omitempty"`
}
