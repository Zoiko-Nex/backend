package nexus

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// The anti-corruption layer for Nexus provisioning (ZN-INT-IDD-001 §2).
//
// This file is the only place Nexus request shapes, field names, status strings
// and result codes may appear. Everything above it speaks providercontract.
//
// The test that matters for this boundary is not a unit test: if replacing Nexus
// with another MVNE would require changing order-management-provisioning, this
// has been implemented wrongly.

// apiVersion pins the provider API version (INT-API-006 / §6.1). Nexus exposes
// v1; recorded here so a provider-side default change cannot silently alter
// behaviour.
const apiVersion = "v1"

// ProviderName is the connectors.provider_name this adapter serves. It is how
// the gateway, the seeder and the readiness report recognise a Nexus connector.
const ProviderName = "nexus"

// IsProvider reports whether a connector's provider_name names Nexus. The name
// is operator-entered data, so case and surrounding space do not matter: a
// connector registered as "Nexus" is still a Nexus connector.
func IsProvider(providerName string) bool { return NormalizeProviderName(providerName) == ProviderName }

// NormalizeProviderName is the comparison form of a provider_name.
func NormalizeProviderName(providerName string) string {
	return strings.ToLower(strings.TrimSpace(providerName))
}

// Operation names in the capability matrix. Naming one here only says which
// operation this adapter needs; registering it in the matrix is what authorises
// the call and maps it to a path, so an adapter cannot reach an unregistered
// endpoint (INT-ARC-012).
const (
	opSubscriberInformation = "nexus_subscriber_information"
	opDeviceInfo            = "nexus_device_info"
	opSubscriberSIM         = "nexus_subscriber_sim"
	opSubscriberSuspend     = "nexus_subscriber_suspend"
	opSubscriberRestore     = "nexus_subscriber_restore"
)

// PlanMapper resolves canonical product references to provider plan codes and
// back.
//
// It is an interface rather than a map literal because INT-ARC-012 requires
// mapping to be a registered, versioned MappingDefinition — "unregistered
// mappings embedded only in code are a certification failure". A hardcoded table
// here would be exactly that.
type PlanMapper interface {
	// ToProviderPlan resolves a canonical product reference to a provider plan
	// code. An unmapped reference is an error, never a default plan.
	ToProviderPlan(ctx context.Context, planReference string) (string, error)
	// ToCanonicalPlan resolves a provider plan code back. An unmapped code
	// returns ("", nil) — omitted northbound rather than passed through, so a
	// provider code cannot reach a core domain by riding in a response.
	ToCanonicalPlan(ctx context.Context, providerPlanCode string) (string, error)
	// ToCanonicalFeatures maps provider feature codes (T-Mobile SOCs) to
	// canonical feature references, dropping any it does not recognise.
	ToCanonicalFeatures(ctx context.Context, providerCodes []string) ([]string, error)
}

// Adapter implements providercontract.Adapter for Nexus provisioning.
type Adapter struct {
	plans PlanMapper
}

// New builds the adapter. plans may be nil, in which case any operation needing
// a plan mapping fails rather than guessing one.
func New(plans PlanMapper) *Adapter { return &Adapter{plans: plans} }

func (a *Adapter) Provider() string          { return ProviderName }
func (a *Adapter) Capability() pc.Capability { return pc.CapabilityProvisioning }
func (a *Adapter) APIVersion() string        { return apiVersion }

func (a *Adapter) Operations() []pc.Operation {
	return []pc.Operation{
		pc.OpSubscriberGet,
		pc.OpDeviceGet,
		pc.OpSIMActivate,
		pc.OpSubscriberSuspend,
		pc.OpSubscriberRestore,
	}
}

// ─── Build ───────────────────────────────────────────────────────────────────

// Build translates a canonical request into a Nexus-shaped call.
func (a *Adapter) Build(ctx context.Context, op pc.Operation, canonical any) (*pc.ProviderCall, error) {
	switch op {
	case pc.OpSubscriberGet:
		return a.buildSubscriberGet(canonical)
	case pc.OpDeviceGet:
		return a.buildDeviceGet(canonical)
	case pc.OpSIMActivate:
		return a.buildSIMActivate(ctx, canonical)
	case pc.OpSubscriberSuspend:
		return a.buildServiceChange(op, opSubscriberSuspend, canonical)
	case pc.OpSubscriberRestore:
		return a.buildServiceChange(op, opSubscriberRestore, canonical)
	default:
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("nexus adapter does not implement %q", op), "", "")
	}
}

func (a *Adapter) buildSubscriberGet(canonical any) (*pc.ProviderCall, error) {
	req, err := cast[*pc.SubscriberGetRequest](canonical)
	if err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return jsonCall(opSubscriberInformation, "", subscriberKey(req.Subscriber))
}

func (a *Adapter) buildDeviceGet(canonical any) (*pc.ProviderCall, error) {
	req, err := cast[*pc.DeviceGetRequest](canonical)
	if err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	body := map[string]string{}
	if req.IMEI != "" {
		body["imei"] = req.IMEI
	}
	if req.TAC != "" {
		body["tac"] = req.TAC
	}
	return jsonCall(opDeviceInfo, "", body)
}

func (a *Adapter) buildSIMActivate(ctx context.Context, canonical any) (*pc.ProviderCall, error) {
	req, err := cast[*pc.SIMActivateRequest](canonical)
	if err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	if a.plans == nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest,
			"no plan mapping is configured, so a canonical product cannot be resolved to a provider plan (INT-ARC-012)", "", "")
	}
	providerPlan, err := a.plans.ToProviderPlan(ctx, req.PlanReference)
	if err != nil || strings.TrimSpace(providerPlan) == "" {
		// An unmapped product must not fall through to whatever the provider
		// treats as a default: that activates a subscriber on a plan nobody chose
		// and bills them for it.
		return nil, pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("no registered plan mapping for product %q", req.PlanReference), "", "")
	}

	body := subscriberKey(req.Subscriber)
	body["planCode"] = providerPlan
	if req.PostalCode != "" {
		body["zipCode"] = req.PostalCode
	}
	return jsonCall(opSubscriberSIM, req.IdempotencyKey, body)
}

func (a *Adapter) buildServiceChange(op pc.Operation, operationName string, canonical any) (*pc.ProviderCall, error) {
	req, err := cast[*pc.ServiceChangeRequest](canonical)
	if err != nil {
		return nil, err
	}
	if err := req.Validate(op); err != nil {
		return nil, err
	}
	// The reason is not sent to the provider. It is ZoikoNex evidence about why
	// we acted, recorded on the invocation, and forwarding it would put an
	// internal note into a partner's system with no purpose there (INT-DPR-002:
	// minimum required fields).
	return jsonCall(operationName, req.IdempotencyKey, subscriberKey(req.Subscriber))
}

// subscriberKey renders whichever identifiers the caller holds.
//
// Nexus keys most endpoints off MSISDN and ICCID, and both are sent when both are
// known: the provider is then matching on the pair rather than on one identifier
// that might belong to a recycled number.
func subscriberKey(ref pc.SubscriberRef) map[string]string {
	body := map[string]string{}
	if ref.MSISDN != "" {
		body["msisdn"] = ref.MSISDN
	}
	if ref.ICCID != "" {
		body["iccid"] = ref.ICCID
	}
	return body
}

// jsonCall encodes a Nexus request body.
//
// The idempotency key rides as partnerTransactionId, which most Nexus endpoints
// accept. ZN-INT-IDD-001 §6 records it as unconfirmed whether Nexus actually
// deduplicates on it or merely echoes it for tracing, and this adapter assumes
// the weaker of the two: nothing here treats sending it as making an operation
// safe to repeat. Retryability is decided in resultcode.go, which classifies
// every uncertain write as OUTCOME_UNKNOWN rather than retryable.
func jsonCall(operationName, idempotencyKey string, body map[string]string) (*pc.ProviderCall, error) {
	if idempotencyKey != "" {
		body["partnerTransactionId"] = idempotencyKey
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest,
			"could not encode the nexus request body", "", err.Error())
	}
	return &pc.ProviderCall{
		OperationName:  operationName,
		Body:           encoded,
		ContentType:    "application/json",
		Headers:        map[string]string{"Accept": "application/json"},
		IdempotencyKey: idempotencyKey,
	}, nil
}

// ─── Parse ───────────────────────────────────────────────────────────────────

// nexusResponse is the envelope Nexus wraps answers in.
//
// Field names are read defensively for the same reason the login response is
// (ZN-INT-IDD-001 §3): the observed response was recorded as "105 — subscriber
// is not valid" without the exact JSON keys being captured. Every alternative
// here is a variant seen in the catalogue or its examples, and the set narrows
// once the golden corpus for gate G1 exists.
type nexusResponse struct {
	ResultCode    string          `json:"resultCode"`
	ResultCodeAlt string          `json:"result_code"`
	Code          json.Number     `json:"code"`
	Message       string          `json:"message"`
	MessageAlt    string          `json:"resultMessage"`
	Data          json.RawMessage `json:"data"`

	// Subscriber fields appear either at the top level or under data, depending
	// on the endpoint. The top-level ones are declared; anything else is picked
	// up by mergedFields, which flattens both levels.
	MSISDN string `json:"msisdn"`
	ICCID  string `json:"iccid"`
	Status string `json:"status"`
}

func (r nexusResponse) resultCode() string {
	if code := strings.TrimSpace(r.ResultCode); code != "" {
		return code
	}
	if code := strings.TrimSpace(r.ResultCodeAlt); code != "" {
		return code
	}
	return strings.TrimSpace(r.Code.String())
}

func (r nexusResponse) message() string {
	return firstNonEmptyString(r.Message, r.MessageAlt)
}

// Parse translates a Nexus response into the canonical response for op, or a
// canonical error.
func (a *Adapter) Parse(ctx context.Context, op pc.Operation, status int, body []byte) (any, error) {
	var raw nexusResponse
	// A body that will not decode is not a business answer. On a write that means
	// the effect is unknown, which ToCanonicalError decides — so the failure is
	// routed through the same classifier rather than short-circuited here.
	if len(body) > 0 {
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, ToCanonicalError(op, status,
				Classification{Class: classUnknown, Message: "response was not decodable JSON"})
		}
	}

	class := ClassifyResult(status, raw.resultCode(), raw.message())
	if err := ToCanonicalError(op, status, class); err != nil {
		return nil, err
	}

	switch op {
	case pc.OpSubscriberGet:
		return a.parseSubscriber(ctx, body, raw)
	case pc.OpDeviceGet:
		return a.parseDevice(body, raw)
	case pc.OpSIMActivate, pc.OpSubscriberSuspend, pc.OpSubscriberRestore:
		return a.parseProvisioningResult(op, body, raw, class)
	default:
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("nexus adapter cannot parse %q", op), "", "")
	}
}

func (a *Adapter) parseSubscriber(ctx context.Context, body []byte, raw nexusResponse) (any, error) {
	fields := raw.mergedFields(body)

	resp := &pc.SubscriberGetResponse{
		Subscriber: pc.SubscriberRef{
			MSISDN: firstNonEmptyString(raw.MSISDN, fields["msisdn"]),
			ICCID:  firstNonEmptyString(raw.ICCID, fields["iccid"]),
		},
		State:             mapServiceState(firstNonEmptyString(raw.Status, fields["status"], fields["subscriberStatus"], fields["serviceStatus"])),
		ProviderReference: fields["subscriberId"],
	}

	// A plan code the mapper does not recognise is left empty rather than passed
	// through. Empty means "not mapped", which is a different fact from "no plan"
	// and one revenue assurance needs to be able to tell apart — hence the
	// distinction being documented on the field rather than inferred.
	if a.plans != nil {
		if providerPlan := firstNonEmptyString(fields["planCode"], fields["plan"]); providerPlan != "" {
			if canonical, err := a.plans.ToCanonicalPlan(ctx, providerPlan); err == nil {
				resp.PlanReference = canonical
			}
		}
		if socs := splitCodes(fields["socs"]); len(socs) > 0 {
			if features, err := a.plans.ToCanonicalFeatures(ctx, socs); err == nil {
				resp.Features = features
			}
		}
	}
	return resp, nil
}

func (a *Adapter) parseDevice(body []byte, raw nexusResponse) (any, error) {
	// Device capability flags are read from the raw body rather than the merged
	// string map, because they are booleans and flattening them to strings would
	// lose the difference between false and absent — which is the whole reason
	// Capable is tri-state.
	var flags struct {
		IMEI              string `json:"imei"`
		TAC               string `json:"tac"`
		Manufacturer      string `json:"manufacturer"`
		Model             string `json:"model"`
		NetworkCompatible *bool  `json:"networkCompatible"`
		VoLTE             *bool  `json:"volteCapable"`
		WiFiCalling       *bool  `json:"wfcCapable"`
		ESIM              *bool  `json:"esimCapable"`
		FiveG             *bool  `json:"fiveGCapable"`
	}
	source := body
	if len(raw.Data) > 0 {
		source = raw.Data
	}
	_ = json.Unmarshal(source, &flags)

	return &pc.DeviceInfo{
		IMEI:               flags.IMEI,
		TAC:                flags.TAC,
		Manufacturer:       flags.Manufacturer,
		Model:              flags.Model,
		NetworkCompatible:  capableFrom(flags.NetworkCompatible),
		VoLTECapable:       capableFrom(flags.VoLTE),
		WiFiCallingCapable: capableFrom(flags.WiFiCalling),
		ESIMCapable:        capableFrom(flags.ESIM),
		FiveGCapable:       capableFrom(flags.FiveG),
	}, nil
}

func (a *Adapter) parseProvisioningResult(op pc.Operation, body []byte, raw nexusResponse, class Classification) (any, error) {
	fields := raw.mergedFields(body)

	state := mapServiceState(firstNonEmptyString(raw.Status, fields["status"], fields["subscriberStatus"]))
	confirmed := !class.Pending()

	if class.Pending() {
		state = pc.ServicePending
	} else if state == pc.ServiceUnknown {
		// The provider accepted the operation but did not report a state we
		// recognise. Reporting the requested outcome here — suspended because we
		// asked for suspended — would be asserting a thing we were not told, and
		// billing decisions are made from this field.
		confirmed = false
		state = pc.ServicePending
	}

	return &pc.ProvisioningResult{
		Subscriber: pc.SubscriberRef{
			MSISDN: firstNonEmptyString(raw.MSISDN, fields["msisdn"]),
			ICCID:  firstNonEmptyString(raw.ICCID, fields["iccid"]),
		},
		State:             state,
		Confirmed:         confirmed,
		AllocatedMSISDN:   firstNonEmptyString(fields["allocatedMsisdn"], fields["assignedMsisdn"]),
		ProviderReference: firstNonEmptyString(fields["partnerTransactionId"], fields["transactionId"]),
	}, nil
}

// mergedFields flattens the nested data object and the top level into one string
// map.
//
// Nexus places subscriber fields at either level depending on the endpoint, and
// a caller of this adapter should not have to know which. data is absorbed first
// so that top-level values win where both carry the same key: the outer one is
// the endpoint's own answer about the thing that was asked for.
func (r nexusResponse) mergedFields(body []byte) map[string]string {
	out := map[string]string{}
	if len(r.Data) > 0 {
		absorb(out, r.Data)
	}
	if len(body) > 0 {
		absorb(out, body)
	}
	// data is the one key never worth flattening: it is the nested object itself,
	// already absorbed, and as a string it would be a JSON blob.
	delete(out, "data")
	return out
}

// absorb copies scalar fields out of a JSON object as strings.
func absorb(dst map[string]string, raw json.RawMessage) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return
	}
	for k, v := range obj {
		var s string
		if err := json.Unmarshal(v, &s); err == nil {
			dst[k] = strings.TrimSpace(s)
			continue
		}
		var n json.Number
		if err := json.Unmarshal(v, &n); err == nil {
			dst[k] = n.String()
		}
	}
}

// mapServiceState translates a provider status string to canonical state.
//
// An unrecognised status becomes UNKNOWN, never ACTIVE. A wrong ACTIVE is either
// unbilled service or a billed customer with no signal, and both are worse than
// admitting we could not read the answer.
func mapServiceState(providerStatus string) pc.ServiceState {
	switch strings.ToUpper(strings.TrimSpace(providerStatus)) {
	case "ACTIVE", "A", "ACTIVATED":
		return pc.ServiceActive
	case "SUSPENDED", "S", "SUSPEND":
		return pc.ServiceSuspended
	case "DEACTIVATED", "D", "CANCELLED", "CANCELED", "TERMINATED":
		return pc.ServiceDeactivated
	case "PENDING", "P", "IN_PROGRESS", "PROCESSING":
		return pc.ServicePending
	default:
		return pc.ServiceUnknown
	}
}

func capableFrom(v *bool) pc.Capable {
	switch {
	case v == nil:
		return pc.CapableUnknown
	case *v:
		return pc.CapableYes
	default:
		return pc.CapableNo
	}
}

func splitCodes(joined string) []string {
	if strings.TrimSpace(joined) == "" {
		return nil
	}
	parts := strings.FieldsFunc(joined, func(r rune) bool {
		return r == ',' || r == ';' || r == ' '
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// cast reports a wrong canonical type as an invalid request rather than
// panicking, so a caller that passes the wrong shape gets a diagnosable answer.
func cast[T any](canonical any) (T, error) {
	typed, ok := canonical.(T)
	if !ok {
		var zero T
		return zero, pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("expected %T, got %T", zero, canonical), "", "")
	}
	return typed, nil
}

var _ pc.Adapter = (*Adapter)(nil)
