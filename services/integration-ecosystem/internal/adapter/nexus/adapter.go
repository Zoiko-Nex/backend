package nexus

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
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
	opSubscriberDeactivate  = "nexus_subscriber_deactivate"
	opSubscriberSIMChange   = "nexus_subscriber_sim_change"

	opSubscriberMSISDNChange = "nexus_subscriber_msisdn_change"
	opSubscriberPlanChange   = "nexus_subscriber_plan_change"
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
	// ToProviderBillingCode resolves a canonical billing reference to a billing
	// code Nexus has set up. An unmapped reference is an error.
	ToProviderBillingCode(ctx context.Context, billingReference string) (string, error)
	// ToCanonicalPlan resolves a provider plan code back. An unmapped code
	// returns ("", nil) — omitted northbound rather than passed through, so a
	// provider code cannot reach a core domain by riding in a response.
	ToCanonicalPlan(ctx context.Context, providerPlanCode string) (string, error)
	// ToCanonicalFeatures maps provider feature codes (T-Mobile SOCs) to
	// canonical feature references, dropping any it does not recognise.
	ToCanonicalFeatures(ctx context.Context, providerCodes []string) ([]string, error)
}

// Adapter implements providercontract.Adapter for Nexus provisioning.
//
// The instance registered at startup holds only a MappingsFor factory. The
// gateway binds it to the resolved connector per call (ForConnector), so plan,
// feature and status mappings always come from that connector's registered
// mappings, filtered to the caller's tenant.
type Adapter struct {
	mappings MappingsFor
	plans    PlanMapper
}

// New builds an adapter over one fixed mapper. plans may be nil, in which case
// any operation needing a plan mapping fails rather than guessing one and every
// subscriber state reads UNKNOWN. Production wiring uses NewRegistered.
func New(plans PlanMapper) *Adapter { return &Adapter{plans: plans} }

// NewRegistered builds the adapter the gateway registers: it resolves mappings
// per connector through mappings, and holds none itself until bound.
func NewRegistered(mappings MappingsFor) *Adapter { return &Adapter{mappings: mappings} }

// ForConnector returns a fresh adapter bound to one connector's mappings.
//
// A new value every call: the registered adapter is shared by every tenant, and
// a bound mapper cached on it would let one tenant's mappings answer for
// another's. An adapter built with New keeps its fixed mapper (tests only).
func (a *Adapter) ForConnector(connectorID string) pc.Adapter {
	bound := &Adapter{mappings: a.mappings, plans: a.plans}
	if a.mappings != nil {
		bound.plans = a.mappings(connectorID)
	}
	return bound
}

func (a *Adapter) Provider() string          { return ProviderName }
func (a *Adapter) Capability() pc.Capability { return pc.CapabilityProvisioning }
func (a *Adapter) APIVersion() string        { return apiVersion }

func (a *Adapter) Operations() []pc.Operation {
	return []pc.Operation{
		pc.OpSubscriberGet,
		pc.OpDeviceGet,
		pc.OpSubscriberUsage,
		pc.OpSIMActivate,
		pc.OpSubscriberSuspend,
		pc.OpSubscriberRestore,
		pc.OpSubscriberTerminate,
		pc.OpSubscriberChangeSIM,
		pc.OpSubscriberChangePlan,
		pc.OpSubscriberChangeNumber,
		pc.OpESIMCode,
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
	case pc.OpSubscriberUsage:
		return a.buildSubscriberUsage(canonical)
	case pc.OpSIMActivate:
		return a.buildSIMActivate(ctx, canonical)
	case pc.OpSubscriberSuspend:
		return a.buildServiceChange(op, opSubscriberSuspend, canonical)
	case pc.OpSubscriberRestore:
		return a.buildServiceChange(op, opSubscriberRestore, canonical)
	case pc.OpSubscriberTerminate:
		return a.buildServiceChange(op, opSubscriberDeactivate, canonical)
	case pc.OpESIMCode:
		return a.buildESIMCode(canonical)
	case pc.OpSubscriberChangeSIM, pc.OpSubscriberChangePlan, pc.OpSubscriberChangeNumber:
		return a.buildLineChange(ctx, op, canonical)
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
	body := map[string]any{}
	if req.IMEI != "" {
		body["imei"] = req.IMEI
	}
	if req.TAC != "" {
		body["tac"] = req.TAC
	}
	return jsonCall(opDeviceInfo, "", body)
}

// resolveActivationPlan maps a canonical product to the Nexus plan. Shared by
// the activation build and ResolveSIMActivation, so both resolve alike.
func (a *Adapter) resolveActivationPlan(ctx context.Context, planReference string) (string, error) {
	if a.plans == nil {
		return "", pc.NewError(pc.ErrCodeInvalidRequest,
			"no plan mapping is configured, so a canonical product cannot be resolved to a provider plan (INT-ARC-012)", "", "")
	}
	providerPlan, err := a.plans.ToProviderPlan(ctx, planReference)
	if err != nil || strings.TrimSpace(providerPlan) == "" {
		// An unmapped product must not fall through to whatever the provider
		// treats as a default: that activates a subscriber on a plan nobody chose
		// and bills them for it.
		return "", pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("no registered plan mapping for product %q", planReference), "", "")
	}
	return providerPlan, nil
}

// resolveActivationBilling maps a canonical billing reference to the Nexus
// billing code. Shared like resolveActivationPlan.
func (a *Adapter) resolveActivationBilling(ctx context.Context, billingReference string) (string, error) {
	if strings.TrimSpace(billingReference) == "" {
		return "", pc.NewError(pc.ErrCodeInvalidRequest, "billing_reference is required: Nexus refuses an activation without a billing code", "", "")
	}
	if a.plans == nil {
		return "", pc.NewError(pc.ErrCodeInvalidRequest,
			"no plan mapping is configured, so a billing reference cannot be resolved (INT-ARC-012)", "", "")
	}
	billingCode, err := a.plans.ToProviderBillingCode(ctx, billingReference)
	if err != nil || strings.TrimSpace(billingCode) == "" {
		return "", pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("no registered billing code mapping for %q", billingReference), "", "")
	}
	return billingCode, nil
}

// ResolveSIMActivation resolves an activation's references exactly as the
// activation build does, without building or sending anything (issue #230).
// Nexus bills by a per-product code, so the billing value is product-specific.
func (a *Adapter) ResolveSIMActivation(ctx context.Context, planReference, billingReference string) (*pc.SIMActivationResolution, error) {
	providerPlan, err := a.resolveActivationPlan(ctx, planReference)
	if err != nil {
		return nil, err
	}
	billingCode, err := a.resolveActivationBilling(ctx, billingReference)
	if err != nil {
		return nil, err
	}
	return &pc.SIMActivationResolution{
		ProviderPlan: providerPlan, ProviderBillingCode: billingCode, BillingCodeProductSpecific: true,
	}, nil
}

// ExpectedCodeVerification declares, as a fixed property, that Nexus verifies
// both expected codes per product (issue #230 activation readiness). It agrees
// with ResolveSIMActivation, which always reports a product-specific billing
// code.
func (a *Adapter) ExpectedCodeVerification() string { return pc.ActivationSupported }

func (a *Adapter) buildSIMActivate(ctx context.Context, canonical any) (*pc.ProviderCall, error) {
	req, err := cast[*pc.SIMActivateRequest](canonical)
	if err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	providerPlan, err := a.resolveActivationPlan(ctx, req.PlanReference)
	if err != nil {
		return nil, err
	}

	// ActivateSubscriberDto (swagger 2026-12-12) requires all four fields, and
	// the live API refuses an unknown billing code with 107. The MSISDN is not
	// sent: Nexus allocates it.
	iccid, zip := strings.TrimSpace(req.Subscriber.ICCID), strings.TrimSpace(req.PostalCode)
	if iccid == "" {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "subscriber.iccid is required to activate a SIM on Nexus", "", "")
	}
	if zip == "" {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "postal_code is required: Nexus allocates the number from it", "", "")
	}
	billingCode, err := a.resolveActivationBilling(ctx, req.BillingReference)
	if err != nil {
		return nil, err
	}
	// Issue #230: the values just resolved, and nothing else, are compared with
	// the caller's expected codes. A difference refuses the activation here,
	// before the invocation gateway claims a key or sends anything.
	if err := pc.VerifyExpectedCodes(&pc.SIMActivationResolution{
		ProviderPlan: providerPlan, ProviderBillingCode: billingCode, BillingCodeProductSpecific: true,
	}, req); err != nil {
		return nil, err
	}
	body := map[string]any{"iccid": iccid, "planId": providerPlan, "billingCode": billingCode, "zip": zip}
	if ea := req.EmergencyAddress; ea != nil {
		// Without it Nexus activates the line but leaves Wi-Fi calling off.
		address := map[string]string{"street1": ea.Street1, "city": ea.City, "state": ea.State, "zip": ea.PostalCode}
		if ea.Street2 != "" {
			address["street2"] = ea.Street2
		}
		body["e911Address"] = address
	}
	return jsonCall(opSubscriberSIM, req.IdempotencyKey, body)
}

// providerPlan resolves a canonical plan to its Nexus code. An unmapped one is
// refused: whatever Nexus treats as a default is a plan nobody chose.
func (a *Adapter) providerPlan(ctx context.Context, planReference string) (string, error) {
	if a.plans == nil {
		return "", pc.NewError(pc.ErrCodeInvalidRequest,
			"no plan mapping is configured, so a canonical product cannot be resolved to a provider plan (INT-ARC-012)", "", "")
	}
	code, err := a.plans.ToProviderPlan(ctx, planReference)
	if err != nil || strings.TrimSpace(code) == "" {
		return "", pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("no registered plan mapping for product %q", planReference), "", "")
	}
	return code, nil
}

// buildLineChange builds a SIM, plan or number change. A plan change takes effect at
// once and starts the plan's allowances again; no end date is sent, because
// Nexus refuses one on a plan that renews by itself.
func (a *Adapter) buildLineChange(ctx context.Context, op pc.Operation, canonical any) (*pc.ProviderCall, error) {
	req, err := cast[*pc.LineChangeRequest](canonical)
	if err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	body, name := subscriberKey(req.Subscriber), opSubscriberSIMChange
	switch op {
	case pc.OpSubscriberChangePlan:
		name = opSubscriberPlanChange
		if body["newPlanId"], err = a.providerPlan(ctx, req.PlanReference); err != nil {
			return nil, err
		}
	case pc.OpSubscriberChangeNumber:
		name, body["newZip"] = opSubscriberMSISDNChange, strings.TrimSpace(req.PostalCode)
	default:
		body["newIccid"] = strings.TrimSpace(req.NewICCID)
	}
	return jsonCall(name, req.IdempotencyKey, body)
}

// buildESIMCode asks for the code as a base64 picture (flag B).
func (a *Adapter) buildESIMCode(canonical any) (*pc.ProviderCall, error) {
	req, err := cast[*pc.ESIMCodeRequest](canonical)
	if err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return jsonCall(opESIMQR, "", map[string]any{"iccid": strings.TrimSpace(req.ICCID), "outputFileBase64Flag": "B"})
}

func parseESIMCode(body []byte) (any, error) {
	image, mediaType := readImage(body)
	if mediaType == "" {
		return nil, pc.NewError(pc.ErrCodeUnmapped, "the eSIM code was not a picture", "", "")
	}
	return &pc.ESIMCode{MediaType: mediaType, Image: image}, nil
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
func subscriberKey(ref pc.SubscriberRef) map[string]any {
	body := map[string]any{}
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
// The idempotency key stays on the call, where the gateway claims it so a
// replay of the same request returns the first answer instead of reaching
// Nexus again. It is never sent as partnerTransactionId: every replay repeats
// the key, and Nexus does not deduplicate on that field (ZN-INT-IDD-001 §6).
// The gateway's interpreter stamps a fresh id per request, records it on the
// invocation ledger, and matches callbacks on it. Retryability is decided by
// the result-code registry and canonical.go, which classify every uncertain
// write as OUTCOME_UNKNOWN rather than retryable.
func jsonCall(operationName, idempotencyKey string, body map[string]any) (*pc.ProviderCall, error) {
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
// The Nexus API v1 swagger (MVNOC, 2026-12-12) defines every synchronous answer
// as {"resultCode": {...}, "result": {...}}: the data is under result. The
// data and top-level alternatives are older readings kept for answers that
// predate it; the set narrows once the golden corpus for gate G1 exists.
//
// Result codes are deliberately absent: where Nexus puts them is the
// interpreter's concern (interpreter.go ExtractResults), and what they mean is
// the registry's.
type nexusResponse struct {
	// Result is the answer's data in the v1 swagger. Callbacks use the same key
	// for an array of results, which absorb ignores.
	Result json.RawMessage `json:"result"`
	Data   json.RawMessage `json:"data"`

	// Subscriber fields appear either at the top level or under data, depending
	// on the endpoint. The top-level ones are declared; anything else is picked
	// up by mergedFields, which flattens both levels.
	MSISDN string `json:"msisdn"`
	ICCID  string `json:"iccid"`
	Status string `json:"status"`
}

// Parse exists to satisfy pc.Adapter and refuses every answer.
//
// A Nexus answer cannot be read honestly from the HTTP status and body alone:
// business refusals arrive as HTTP 200, and what each result code means lives in
// the connector's result-code registry (ZN-INT-IDD-001 §8). The gateway calls
// ParseInterpreted with the registry's classification instead. Reaching this
// method means that classification was skipped, which is reported loudly rather
// than guessed around.
func (a *Adapter) Parse(_ context.Context, op pc.Operation, _ int, _ []byte) (any, error) {
	return nil, pc.NewError(pc.ErrCodeUnmapped,
		fmt.Sprintf("nexus answers to %s must be interpreted against the connector's result-code registry", op), "", "")
}

// ParseInterpreted translates a Nexus response into the canonical response for
// op, given the invocation gateway's registry classification of that response.
func (a *Adapter) ParseInterpreted(ctx context.Context, op pc.Operation, in resultcode.Interpretation, _ int, body []byte) (any, error) {
	if err := canonicalError(op, in); err != nil {
		return nil, err
	}

	if op == pc.OpESIMCode {
		return parseESIMCode(body)
	}
	var raw nexusResponse
	if len(body) > 0 {
		if !json.Valid(body) {
			// The interpreter already classifies an undecodable 2xx as unmapped, so
			// this is defence in depth: a success we cannot read is not one.
			unreadable := resultcode.Interpretation{Class: resultcode.ClassUnmapped, Code: in.Code, Message: "response was not decodable JSON"}
			return nil, canonicalError(op, unreadable)
		}
		// Best effort: a field of an unexpected type (status as an object, say)
		// leaves that field empty — and so UNKNOWN — instead of failing a success.
		_ = json.Unmarshal(body, &raw)
	}

	switch op {
	case pc.OpSubscriberGet:
		return a.parseSubscriber(ctx, body, raw)
	case pc.OpDeviceGet:
		return a.parseDevice(body, raw)
	case pc.OpSubscriberUsage:
		return a.parseUsage(body, time.Now())
	case pc.OpSIMActivate, pc.OpSubscriberSuspend, pc.OpSubscriberRestore,
		pc.OpSubscriberTerminate, pc.OpSubscriberChangeSIM, pc.OpSubscriberChangePlan, pc.OpSubscriberChangeNumber:
		return a.parseProvisioningResult(ctx, body, raw, in.Class == resultcode.ClassPending)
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
		// nexusSubscriberStatus is Nexus's own status for the line (swagger
		// SubscriberInformationResult). The carrier's carrierStatus and
		// carrierSubscriberStatus are a different vocabulary and can disagree
		// with it, so they never stand in for it: without a Nexus status the
		// state is UNKNOWN.
		State: a.canonicalState(ctx, firstNonEmptyString(raw.Status, fields["status"], fields["nexusSubscriberStatus"],
			fields["subscriberStatus"], fields["serviceStatus"])),
		ProviderReference: fields["subscriberId"],
	}

	// A plan code the mapper does not recognise is left empty rather than passed
	// through. Empty means "not mapped", which is a different fact from "no plan"
	// and one revenue assurance needs to be able to tell apart — hence the
	// distinction being documented on the field rather than inferred.
	if a.plans != nil {
		if providerPlan := firstNonEmptyString(fields["planId"], fields["planCode"], fields["plan"]); providerPlan != "" {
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

// nexusDevice is one swagger DeviceInfo entry, as far as the canonical
// response needs it.
type nexusDevice struct {
	IMEI         string `json:"imei"`
	TAC          string `json:"tac"`
	Manufacturer string `json:"manufacturer"`
	Model        string `json:"model"`
}

func (a *Adapter) parseDevice(body []byte, raw nexusResponse) (any, error) {
	// Swagger QueryDeviceResponseDto: result.deviceInfo is a list (one device
	// for an IMEI, possibly several for a TAC). The answer does not say which
	// entry was asked about, so a field is reported only when every entry
	// agrees on it: a model belonging to another handset is worse than none.
	var device nexusDevice
	var result struct {
		DeviceInfo []nexusDevice `json:"deviceInfo"`
	}
	switch {
	case len(raw.Result) > 0 && json.Unmarshal(raw.Result, &result) == nil && len(result.DeviceInfo) > 0:
		device = agreedDevice(result.DeviceInfo)
	case len(raw.Result) > 0 && json.Unmarshal(raw.Result, &device) == nil && (device.IMEI != "" || device.TAC != ""):
		// A device object directly under result.
	default:
		device = nexusDevice{}
		source := body
		if len(raw.Data) > 0 {
			source = raw.Data
		}
		_ = json.Unmarshal(source, &device)
	}

	// Capabilities stay UNKNOWN. The swagger carries them only as name/value
	// pairs under deviceInfo[].deviceGroup[].specification, and which names mean
	// VoLTE, Wi-Fi calling, eSIM or 5G is not documented. Guessing a name would
	// turn "not told" into a yes or no that product decisions rely on.
	return &pc.DeviceInfo{
		IMEI:               device.IMEI,
		TAC:                device.TAC,
		Manufacturer:       device.Manufacturer,
		Model:              device.Model,
		NetworkCompatible:  pc.CapableUnknown,
		VoLTECapable:       pc.CapableUnknown,
		WiFiCallingCapable: pc.CapableUnknown,
		ESIMCapable:        pc.CapableUnknown,
		FiveGCapable:       pc.CapableUnknown,
	}, nil
}

// agreedDevice keeps each field only if every entry carries the same value.
func agreedDevice(entries []nexusDevice) nexusDevice {
	out := entries[0]
	for _, e := range entries[1:] {
		if e.IMEI != out.IMEI {
			out.IMEI = ""
		}
		if e.TAC != out.TAC {
			out.TAC = ""
		}
		if e.Manufacturer != out.Manufacturer {
			out.Manufacturer = ""
		}
		if e.Model != out.Model {
			out.Model = ""
		}
	}
	return out
}

func (a *Adapter) parseProvisioningResult(ctx context.Context, body []byte, raw nexusResponse, pending bool) (any, error) {
	fields := raw.mergedFields(body)

	state := a.canonicalState(ctx, firstNonEmptyString(raw.Status, fields["status"], fields["subscriberStatus"]))
	confirmed := !pending

	if pending {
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
		State:           state,
		Confirmed:       confirmed,
		AllocatedMSISDN: firstNonEmptyString(fields["allocatedMsisdn"], fields["assignedMsisdn"]),
		// The provider's own transaction id first. partnerTransactionId is the id
		// we sent, echoed back; it is a reference only when Nexus gives no other.
		ProviderReference: firstNonEmptyString(fields["transactionId"], fields["partnerTransactionId"]),
	}, nil
}

// mergedFields flattens the nested data and result objects and the top level
// into one string map.
//
// The v1 swagger puts an answer's fields under result; older readings put them
// under data or at the top level. A caller of this adapter should not have to
// know which. The nested objects are absorbed first so that top-level values win
// where both carry the same key: the outer one is the endpoint's own answer
// about the thing that was asked for.
func (r nexusResponse) mergedFields(body []byte) map[string]string {
	out := map[string]string{}
	if len(r.Data) > 0 {
		absorb(out, r.Data)
	}
	if len(r.Result) > 0 {
		absorb(out, r.Result)
	}
	if len(body) > 0 {
		absorb(out, body)
	}
	// data and result are never worth flattening: they are the nested objects
	// themselves, already absorbed, and as strings they would be JSON blobs.
	delete(out, "data")
	delete(out, "result")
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

// canonicalState translates a provider status string to canonical state through
// the bound connector's registered STATUS mappings.
//
// There is no built-in vocabulary. The table that used to live here ("A" →
// ACTIVE and so on) was never verified against a real Nexus answer, and a wrong
// ACTIVE is either unbilled service or a billed customer with no signal. Any
// status without a registered mapping — and every status when the adapter is
// unbound or its mapper cannot resolve statuses — is UNKNOWN, never ACTIVE.
// knownStates are the nexusSubscriberStatus values Nexus returned on our live
// test lines (ZM USA and DriverX, 2026-12-15/16). Their meaning is Nexus's and
// the same for every tenant, so they are translated here rather than approved
// per connector (#173). The swagger gives the field no enum, so a value not
// seen yet still goes to the connector's registered STATUS mappings, and with
// none it is UNKNOWN, never guessed.
var knownStates = map[string]pc.ServiceState{
	"ACTIVE":      pc.ServiceActive,
	"SUSPEND":     pc.ServiceSuspended,
	"DEACTIVATED": pc.ServiceDeactivated,
}

func (a *Adapter) canonicalState(ctx context.Context, providerStatus string) pc.ServiceState {
	if strings.TrimSpace(providerStatus) == "" {
		return pc.ServiceUnknown
	}
	if s, ok := knownStates[strings.TrimSpace(providerStatus)]; ok {
		return s
	}
	statuses, ok := a.plans.(StatusMapper)
	if !ok || statuses == nil {
		return pc.ServiceUnknown
	}
	return CanonicalServiceState(string(statuses.ToCanonicalStatus(ctx, providerStatus)))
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

var (
	_ pc.Adapter           = (*Adapter)(nil)
	_ pc.ConnectionBound   = (*Adapter)(nil)
	_ pc.InterpretedParser = (*Adapter)(nil)
)
