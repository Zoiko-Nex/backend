// Package transatel is the anti-corruption layer for Transatel, the MVNA/MVNE
// serving Zoiko Mobile UK on the EE network (ZN-INT-MVNO-001 §5C, issue #72).
//
// This is the only place Transatel request shapes, field names and status
// strings may appear. Everything above it speaks providercontract.
//
// # Source
//
// Transatel publishes an OpenAPI spec per API. Shapes here follow the
// connectivity-management subscribers spec, version 1.43, retrieved
// 2026-12-16 from developers.transatel.com (ZN-INT-TSL-001 §04). The spec is
// public; what our UK account may call, its service profiles and its test SIMs are
// not, and come from the Transatel account.
//
// # Scope
//
//   - provisioning.subscriber.get — read, by SIM serial or by MSISDN.
//   - provisioning.sim.activate, provisioning.subscriber.suspend,
//     provisioning.subscriber.restore (Transatel "reactivate") and
//     provisioning.subscriber.terminate — translation only. The canonical
//     gateway still refuses every provisioning write
//     (providergateway.dispatch); this adapter is ready for when it stops
//     refusing.
//
// Swaps, modify and the transaction-status read have no canonical operation;
// they are in the catalogue (catalog.go) and invoked directly. Interpreter
// (interpreter.go) classifies every answer for the invocation ledger. UK
// porting and the eSIM profile are catalogue calls too. Inbound events are
// read by CallbackParser (callback.go).
//
// # What is deliberately NOT here
//
//   - Authentication. Transatel issues OAuth2 client-credentials tokens from
//     https://api.transatel.com/authentication/api/token; the invocation
//     gateway fetches and caches them (repository/oauth2cc). An adapter never
//     sees a secret.
//   - Endpoint paths. The adapter names a capability-matrix operation; the
//     connector's registered operation maps it to a path (RUNBOOK §9.1).
//   - Products. The UK account sells by service profile; each product's
//     profile is per account, so it resolves through the connector's PLAN
//     mappings, and the account's wholesale rate plan through the reserved
//     BILLING_CODE setting transatel.rate_plan (INT-ARC-012). Line statuses are a
//     fixed public list, so they are translated here (lineStates).
package transatel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// ProviderName is the connectors.provider_name this adapter serves.
const ProviderName = "transatel"

// apiVersion pins the provider API version (INT-API-006 / ED-2026-08 §6.1): the
// version of the public connectivity-management subscribers spec this adapter
// was checked against.
const apiVersion = "1.43"

// IsProvider reports whether a connector's provider_name names Transatel.
// Operator-entered, so case and surrounding space do not matter.
func IsProvider(providerName string) bool {
	return strings.EqualFold(strings.TrimSpace(providerName), ProviderName)
}

// Capability-matrix operation names. Naming one says which operation this
// adapter needs; registering it in the matrix is what authorises the call and
// maps it to a path.
//
// Two lookups rather than one because a subscriber reference may hold either
// identifier, and Transatel resources are addressed by one of them in the path
// rather than matched on a body.
const (
	opSubscriberGetByICCID  = "transatel_subscriber_get_by_iccid"
	opSubscriberGetByMSISDN = "transatel_subscriber_get_by_msisdn"
	// Activation is addressed by SIM serial only: Transatel activates a SIM, and
	// the number is an outcome of that, not an input.
	opSIMActivateByICCID = "transatel_sim_activate_by_iccid"
	// Lifecycle changes are addressed by SIM serial too, like everything that
	// writes in the subscribers API.
	opSubscriberSuspendByICCID    = "transatel_subscriber_suspend_by_iccid"
	opSubscriberReactivateByICCID = "transatel_subscriber_reactivate_by_iccid"
	opSubscriberTerminateByICCID  = "transatel_subscriber_terminate_by_iccid"
)

// lifecycleOps maps each canonical lifecycle change to the operation that
// performs it.
var lifecycleOps = map[pc.Operation]string{
	pc.OpSubscriberSuspend:   opSubscriberSuspendByICCID,
	pc.OpSubscriberRestore:   opSubscriberReactivateByICCID,
	pc.OpSubscriberTerminate: opSubscriberTerminateByICCID,
}

// Mappings is the slice of the INT-ARC-012 mapping registry this adapter reads.
// The postgres MappingRepository satisfies it; tests supply a fake.
type Mappings interface {
	// ResolveForward maps a canonical value to the provider's (plan on activate).
	ResolveForward(ctx context.Context, connectorID string, kind dommap.Kind, canonicalValue string) (string, error)
	// ResolveReverse maps a provider value to the canonical one (plan on read).
	ResolveReverse(ctx context.Context, connectorID string, kind dommap.Kind, providerValue string) (string, error)
}

// Adapter implements providercontract.Adapter for Transatel provisioning.
//
// The registered instance holds only the mapping registry. The gateway binds it
// to the resolved connector per call (ForConnector), so plan mappings always
// come from that connector — and, through the repository's
// tenant filter, that tenant.
type Adapter struct {
	mappings    Mappings
	connectorID string
}

// New builds the adapter the gateway registers. mappings may be nil, in which
// case no plan is reported on reads and every activation is refused.
func New(mappings Mappings) *Adapter { return &Adapter{mappings: mappings} }

// ForConnector returns a fresh adapter bound to one connector. A new value per
// call: the registered adapter is shared across tenants.
func (a *Adapter) ForConnector(connectorID string) pc.Adapter {
	return &Adapter{mappings: a.mappings, connectorID: connectorID}
}

func (a *Adapter) Provider() string          { return ProviderName }
func (a *Adapter) Capability() pc.Capability { return pc.CapabilityProvisioning }
func (a *Adapter) APIVersion() string        { return apiVersion }

func (a *Adapter) Operations() []pc.Operation {
	return []pc.Operation{pc.OpSubscriberGet, pc.OpSIMActivate,
		pc.OpSubscriberSuspend, pc.OpSubscriberRestore, pc.OpSubscriberTerminate}
}

// ─── Build ───────────────────────────────────────────────────────────────────

func (a *Adapter) Build(ctx context.Context, op pc.Operation, canonical any) (*pc.ProviderCall, error) {
	switch op {
	case pc.OpSubscriberGet:
		return a.buildSubscriberGet(canonical)
	case pc.OpSIMActivate:
		return a.buildSIMActivate(ctx, canonical)
	case pc.OpSubscriberSuspend, pc.OpSubscriberRestore, pc.OpSubscriberTerminate:
		return buildLifecycle(op, canonical)
	default:
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("transatel adapter does not implement %q", op), "", "")
	}
}

// buildLifecycle translates suspend, restore and terminate. Transatel's
// SuspendRequest, ReactivateRequest and TerminateRequest take only an optional
// ratePlan and metadata, and neither is sent: changing the plan is not what
// these operations mean, and metadata persists on the subscriber. The body is
// an empty JSON object. The canonical reason stays in ZoikoNex's own record;
// Transatel has no field for it.
func buildLifecycle(op pc.Operation, canonical any) (*pc.ProviderCall, error) {
	req, ok := canonical.(*pc.ServiceChangeRequest)
	if !ok {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("expected *providercontract.ServiceChangeRequest, got %T", canonical), "", "")
	}
	if err := req.Validate(op); err != nil {
		return nil, err
	}
	iccid := strings.TrimSpace(req.Subscriber.ICCID)
	if iccid == "" {
		// Transatel addresses every write by SIM serial. Looking the SIM up from
		// a number first is the caller's job, so the line acted on is the one
		// the caller checked.
		return nil, pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("transatel %s is addressed by ICCID; the request carries none", op), "", "")
	}
	return &pc.ProviderCall{
		OperationName:  lifecycleOps[op],
		PathParams:     map[string]string{"iccid": iccid},
		Body:           []byte(`{}`),
		ContentType:    "application/json",
		Headers:        map[string]string{"Accept": "application/json"},
		IdempotencyKey: req.IdempotencyKey,
	}, nil
}

func (a *Adapter) buildSubscriberGet(canonical any) (*pc.ProviderCall, error) {
	req, ok := canonical.(*pc.SubscriberGetRequest)
	if !ok {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("expected *providercontract.SubscriberGetRequest, got %T", canonical), "", "")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}

	// ICCID first: Transatel is SIM-centric, and an ICCID cannot be recycled
	// onto another subscriber the way a number can.
	call := &pc.ProviderCall{Headers: map[string]string{"Accept": "application/json"}}
	if iccid := strings.TrimSpace(req.Subscriber.ICCID); iccid != "" {
		call.OperationName = opSubscriberGetByICCID
		call.PathParams = map[string]string{"iccid": iccid}
	} else {
		call.OperationName = opSubscriberGetByMSISDN
		call.PathParams = map[string]string{"msisdn": strings.TrimSpace(req.Subscriber.MSISDN)}
	}
	return call, nil
}

// activateBody is the spec's ActivateRequestWithServiceProfile variant.
//
// The UK account (MVNA_UK_EEL_ZOIKOTELECOM) has seven service profiles on one
// wholesale rate plan (Service Profile & Rate Plan Register, 2026-12-16). Per
// the founder (2026-12-16): every SIM is activated on the profile "Commercial
// Zoiko"; the other six carry the data bundles (1GB to Unlimited). So
// activation sends the account's activation profile, and the customer's
// bundle is applied afterwards with modify (transatel_subscriber_modify_by_iccid,
// body {"serviceProfile": <bundle>}) once the activation is confirmed. Only the
// fields ZoikoNex can fill from the canonical request are carried; see
// buildSIMActivate for what is left out and why.
type activateBody struct {
	ServiceProfile    string `json:"serviceProfile"`
	RatePlan          string `json:"ratePlan,omitempty"`
	ExternalReference string `json:"externalReference"`
}

// Connector settings, held as BILLING_CODE entries under reserved keys. They
// sit in the mapping registry, as BT's do, so they are versioned and approved
// like the product mappings. A product reference may not use the prefix.
//
//	transatel.activation_profile  the service profile every SIM is activated on
//	                              ("Commercial Zoiko"); required
//	transatel.rate_plan           the account's wholesale rate plan, sent with
//	                              every activation when registered
const (
	settingPrefix            = "transatel."
	settingActivationProfile = "transatel.activation_profile"
	settingRatePlan          = "transatel.rate_plan"
)

// resolveActivationBundle maps a canonical product to its Transatel bundle
// profile. Shared by the activation build and ResolveSIMActivation.
func (a *Adapter) resolveActivationBundle(ctx context.Context, planReference string) (string, error) {
	// An unmapped product must not fall through to a default profile: the
	// legacy integration sent one fixed tariff, which activated every SIM on the
	// same product whatever the customer bought.
	if a.mappings == nil {
		return "", pc.NewError(pc.ErrCodeInvalidRequest,
			"no plan mapping is configured, so a canonical product cannot be resolved to a transatel service profile (INT-ARC-012)", "", "")
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(planReference)), settingPrefix) {
		return "", pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("product reference must not start with %q: that prefix is reserved for connector settings", settingPrefix), "", "")
	}
	// The product must map to its bundle profile even though the bundle is not
	// sent here: an activation for a product that cannot get its bundle would
	// leave a live line on no product.
	bundle, err := a.mappings.ResolveForward(ctx, a.connectorID, dommap.KindPlan, planReference)
	bundle = strings.TrimSpace(bundle)
	if err != nil || bundle == "" || strings.ContainsAny(bundle, "\r\n") {
		return "", pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("no registered transatel service profile for product %q", planReference), "", "")
	}
	return bundle, nil
}

// transatelResolution: the product resolves to its bundle; the billing value
// is never product-specific on Transatel.
func transatelResolution(bundle string) *pc.SIMActivationResolution {
	return &pc.SIMActivationResolution{ProviderPlan: bundle, BillingCodeProductSpecific: false}
}

// ResolveSIMActivation resolves an activation's product exactly as the
// activation build does, without building or sending anything (issue #230).
// billingReference is not used: Transatel's billing values are connector
// settings, so the result is never product-specific for billing.
func (a *Adapter) ResolveSIMActivation(ctx context.Context, planReference, _ string) (*pc.SIMActivationResolution, error) {
	bundle, err := a.resolveActivationBundle(ctx, planReference)
	if err != nil {
		return nil, err
	}
	return transatelResolution(bundle), nil
}

// ExpectedCodeVerification declares, as a fixed property, that Transatel's
// billing value is never product-specific, so a verified activation is always
// refused (issue #230 activation readiness). It agrees with
// transatelResolution.
func (a *Adapter) ExpectedCodeVerification() string { return pc.ActivationBillingCodeUnverifiable }

func (a *Adapter) buildSIMActivate(ctx context.Context, canonical any) (*pc.ProviderCall, error) {
	req, ok := canonical.(*pc.SIMActivateRequest)
	if !ok {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("expected *providercontract.SIMActivateRequest, got %T", canonical), "", "")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	iccid := strings.TrimSpace(req.Subscriber.ICCID)
	if iccid == "" {
		// Transatel activates a SIM by its serial. An MSISDN-only request has no
		// SIM to activate, and guessing one from the number is how the wrong SIM
		// goes live.
		return nil, pc.NewError(pc.ErrCodeInvalidRequest,
			"transatel activation is addressed by ICCID; the request carries none", "", "")
	}

	bundle, err := a.resolveActivationBundle(ctx, req.PlanReference)
	if err != nil {
		return nil, err
	}
	// Issue #230: expected codes are compared before anything is built. The
	// billing value below (activation profile, rate plan) is connector-wide,
	// not the product's, so an expected billing code can never be verified
	// here: the activation is refused (fail closed) until a product-specific
	// billing mapping exists.
	if err := pc.VerifyExpectedCodes(transatelResolution(bundle), req); err != nil {
		return nil, err
	}
	profile, err := a.mappings.ResolveForward(ctx, a.connectorID, dommap.KindBillingCode, settingActivationProfile)
	profile = strings.TrimSpace(profile)
	if err != nil || profile == "" || strings.ContainsAny(profile, "\r\n") {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("no activation profile is configured: register the BILLING_CODE setting %q (the profile SIMs are activated on)", settingActivationProfile), "", "")
	}
	// The rate plan is optional in this variant: sent only when the connector
	// has one registered.
	ratePlan, _ := a.mappings.ResolveForward(ctx, a.connectorID, dommap.KindBillingCode, settingRatePlan)
	ratePlan = strings.TrimSpace(ratePlan)
	if strings.ContainsAny(ratePlan, "\r\n") {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "the registered transatel rate plan contains a line break", "", "")
	}

	// externalReference carries the idempotency key, so a Transatel transaction
	// can be traced back to the exact ZoikoNex attempt that caused it, and an
	// OUTCOME_UNKNOWN can be reconciled by looking it up. The spec calls it an
	// optional reference and promises no deduplication on it, so nothing here
	// assumes any.
	//
	// Optional fields not sent:
	//   - subscriberCountryOfResidence: ISO 3166-1 alpha-2 (GB, not UK); not
	//     on the canonical request, and the subscriber's residence is not
	//     implied by the UK account.
	//   - options (bundle add-ons), group, isCorporate, metadata: no canonical
	//     concept yet.
	// PostalCode is ignored: Transatel numbers come with the SIM, not a pool.
	body, err := json.Marshal(activateBody{ServiceProfile: profile, RatePlan: ratePlan, ExternalReference: strings.TrimSpace(req.IdempotencyKey)})
	if err != nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "could not encode the transatel activation body", "", err.Error())
	}
	return &pc.ProviderCall{
		OperationName:  opSIMActivateByICCID,
		PathParams:     map[string]string{"iccid": iccid},
		Body:           body,
		ContentType:    "application/json",
		Headers:        map[string]string{"Accept": "application/json"},
		IdempotencyKey: req.IdempotencyKey,
	}, nil
}

// ─── Parse ───────────────────────────────────────────────────────────────────

// Parse translates a Transatel answer into the canonical response.
//
// Transatel signals failure through HTTP status with an RFC 7807 body
// (developers.transatel.com/docs/errors), so the status and the body's title
// are classified here rather than through a result-code registry.
func (a *Adapter) Parse(ctx context.Context, op pc.Operation, status int, body []byte) (any, error) {
	switch op {
	case pc.OpSubscriberGet:
		if status < 200 || status > 299 {
			return nil, errorFor(op, status, body)
		}
		if !json.Valid(body) {
			// A success we cannot read is not one.
			return nil, pc.NewError(pc.ErrCodeUnmapped,
				fmt.Sprintf("transatel answered %s with HTTP %d but the body is not JSON", op, status), "", "")
		}
		return a.parseSubscriber(ctx, body), nil
	case pc.OpSIMActivate, pc.OpSubscriberSuspend, pc.OpSubscriberRestore, pc.OpSubscriberTerminate:
		if status < 200 || status > 299 {
			return nil, writeErrorFor(op, status, body)
		}
		return parseTransaction(op, status, body)
	default:
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("transatel adapter cannot parse %q", op), "", "")
	}
}

// parseTransaction reads an accepted write: activate, suspend, reactivate or
// terminate all answer 201 with the spec's ProvisioningResponse (simSerial,
// transactionId, transactionStatus).
//
// transactionStatus is PENDING or SUCCESS, and both describe only the
// synchronous step: the transaction's asyncStatus (DONE / ERROR / PENDING) or
// the matching event says whether the change happened. So the result is
// PENDING and unconfirmed either way, and the caller must read the subscriber
// (or await an event) before treating the change as done — a premature ACTIVE
// is billed service with no signal, a premature SUSPENDED is a customer cut off
// on paper only.
func parseTransaction(op pc.Operation, status int, body []byte) (any, error) {
	result := &pc.ProvisioningResult{State: pc.ServicePending, Confirmed: false}
	if len(strings.TrimSpace(string(body))) == 0 {
		// 202/204 with nothing to read: accepted, no reference to trace.
		return result, nil
	}
	if !json.Valid(body) {
		// The provider said yes in a form we cannot read. Treating that as a
		// failure invites a retry, and a retried activation is the duplicate
		// effect INT-API-016 exists to stop.
		return nil, pc.NewError(pc.ErrCodeOutcomeUnknown,
			fmt.Sprintf("transatel answered %s with HTTP %d but the body is not JSON; the change may have been accepted, so query subscriber state before retrying", op, status), "", "")
	}
	fields := flatten(body)
	result.Subscriber = pc.SubscriberRef{ICCID: fields[fieldSIMSerial]}
	result.ProviderReference = fields[fieldTransactionID]
	return result, nil
}

// Field names from the spec's SubscriptionDetailsResponse and
// ProvisioningResponse. subscriberNumber is Transatel's own reference for the
// subscriber; mvnoRef names our MVNO account, not the line, so it is not read.
const (
	fieldSIMSerial        = "simSerial"
	fieldMSISDN           = "msisdn"
	fieldStatus           = "status"
	fieldServiceProfile   = "serviceProfile"
	fieldSubscriberNumber = "subscriberNumber"
	fieldTransactionID    = "transactionId"
)

// lineStates translates the spec's subscriber status enum. A value missing
// from it reads UNKNOWN: a wrong ACTIVE is unbilled service.
//
// Available, Loaded and Pre-Activated are SIMs not yet in service, and TestMode
// is a SIM in Transatel's pre-commercial test mode. None is live service and
// none is a suspension or an ending, so they read UNKNOWN rather than being
// forced onto a canonical state that does not describe them.
var lineStates = map[string]pc.ServiceState{
	"Active":          pc.ServiceActive,
	"Suspended":       pc.ServiceSuspended,
	"Operator_Barred": pc.ServiceSuspended,
	"Tariff_Holiday":  pc.ServiceSuspended,
	"Terminated":      pc.ServiceDeactivated,
	"Available":       pc.ServiceUnknown,
	"Loaded":          pc.ServiceUnknown,
	"Pre-Activated":   pc.ServiceUnknown,
	"TestMode":        pc.ServiceUnknown,
}

func (a *Adapter) parseSubscriber(ctx context.Context, body []byte) *pc.SubscriberGetResponse {
	fields := flatten(body)
	resp := &pc.SubscriberGetResponse{
		Subscriber: pc.SubscriberRef{
			ICCID:  fields[fieldSIMSerial],
			MSISDN: fields[fieldMSISDN],
		},
		State:             canonicalState(fields[fieldStatus]),
		ProviderReference: fields[fieldSubscriberNumber],
	}
	// The product is the service profile: every profile on the account shares
	// one rate plan, so the rate plan cannot tell products apart. An unmapped
	// profile is left empty, which means "not mapped" — never passed through,
	// so a Transatel value cannot reach a core domain.
	if plan := fields[fieldServiceProfile]; plan != "" && a.mappings != nil {
		if canonical, err := a.mappings.ResolveReverse(ctx, a.connectorID, dommap.KindPlan, plan); err == nil {
			resp.PlanReference = canonical
		}
	}
	return resp
}

// canonicalState translates a Transatel status. The match is exact: the spec
// fixes the spelling, and a near miss is not trusted.
func canonicalState(providerStatus string) pc.ServiceState {
	if s, ok := lineStates[providerStatus]; ok {
		return s
	}
	return pc.ServiceUnknown
}

// titleSubscriberNotFound is the one error title that changes the
// classification (the subscribers spec and the errors page). Other titles are
// carried as the provider code for diagnostics.
const titleSubscriberNotFound = "SUBSCRIBER_NOT_FOUND"

// errorFor maps a non-2xx answer to a read.
//
// Transatel's gateway answers 404 NOT_FOUND when the URL maps to no operation,
// so a 404 is a wrong path_template, never a missing line. A missing line is
// the SUBSCRIBER_NOT_FOUND title, whatever the status.
func errorFor(op pc.Operation, status int, body []byte) *pc.Error {
	code, msg := providerError(body)
	if code == titleSubscriberNotFound {
		return pc.NewError(pc.ErrCodeNotFound,
			fmt.Sprintf("transatel has no such subscriber for %s", op), code, msg)
	}
	if e := sharedError(op, status, code, msg); e != nil {
		return e
	}
	switch {
	case status >= 500:
		return pc.NewError(pc.ErrCodeProviderUnavailable,
			fmt.Sprintf("transatel was unavailable for %s (HTTP %d)", op, status), code, msg)
	default:
		return pc.NewError(pc.ErrCodeUnmapped,
			fmt.Sprintf("transatel answered %s with HTTP %d, which this adapter does not classify", op, status), code, msg)
	}
}

// writeErrorFor maps a non-2xx answer to a write.
//
// The rule that differs from reads: anything that does not prove the request
// was refused before taking effect is OUTCOME_UNKNOWN, not "failed" and not
// retryable (INT-API-016). A 5xx after an activation was transmitted may well
// have activated the SIM.
func writeErrorFor(op pc.Operation, status int, body []byte) *pc.Error {
	code, msg := providerError(body)
	if code == titleSubscriberNotFound {
		return pc.NewError(pc.ErrCodeNotFound,
			fmt.Sprintf("transatel has no such SIM for %s", op), code, msg)
	}
	if e := sharedError(op, status, code, msg); e != nil {
		return e
	}
	switch {
	case status == http.StatusBadRequest || status == http.StatusConflict || status == http.StatusUnprocessableEntity:
		// A business refusal (the spec's 400 and 409 on every write). An
		// already-active SIM is reported as a refusal with the provider's words,
		// not reinterpreted as success, because "already active" is not "active
		// on the plan we asked for".
		return pc.NewError(pc.ErrCodeDeclined, fmt.Sprintf("transatel refused %s", op), code, msg)
	default:
		return pc.NewError(pc.ErrCodeOutcomeUnknown,
			fmt.Sprintf("transatel answered %s with HTTP %d; the effect is unknown, so query subscriber state before retrying or compensating", op, status),
			code, msg)
	}
}

// sharedError classifies the answers Transatel's API gateway gives before an
// operation runs, so they mean the same on reads and writes: nothing happened.
func sharedError(op pc.Operation, status int, code, msg string) *pc.Error {
	switch {
	case status == http.StatusUnauthorized:
		return pc.NewError(pc.ErrCodeAuthentication,
			fmt.Sprintf("transatel rejected our credential on %s", op), code, msg)
	case status == http.StatusForbidden:
		// INSUFFICIENT_PERMISSION: the token is valid but the account is not
		// entitled to this API. Only Transatel can change that.
		return pc.NewError(pc.ErrCodeAuthentication,
			fmt.Sprintf("transatel refused %s: the account is not permitted to use this API", op), code, msg)
	case status == http.StatusTooManyRequests:
		return pc.NewError(pc.ErrCodeRateLimited, fmt.Sprintf("transatel throttled %s", op), code, msg)
	case status == http.StatusNotFound, status == http.StatusMethodNotAllowed,
		status == http.StatusNotAcceptable, status == http.StatusUnsupportedMediaType:
		return pc.NewError(pc.ErrCodeUnmapped,
			fmt.Sprintf("transatel answered %s with HTTP %d: the request did not map to a Transatel operation; check the registered path and method", op, status), code, msg)
	case status == http.StatusNotImplemented:
		return pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("transatel does not implement %s for this account (HTTP 501)", op), code, msg)
	}
	return nil
}

// providerError reads an RFC 7807 error body: the code is in title (for
// example SUBSCRIBER_NOT_FOUND), the explanation in detail.
func providerError(body []byte) (code, msg string) {
	fields := flatten(body)
	return fields["title"], fields["detail"]
}

// flatten copies the scalar top-level fields of a JSON object into a string
// map. Transatel's subscriber and error bodies are flat.
func flatten(body []byte) map[string]string {
	out := map[string]string{}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return out
	}
	for k, v := range obj {
		var s string
		if json.Unmarshal(v, &s) == nil {
			out[k] = strings.TrimSpace(s)
			continue
		}
		var n json.Number
		if json.Unmarshal(v, &n) == nil {
			out[k] = n.String()
		}
	}
	return out
}

var (
	_ pc.Adapter         = (*Adapter)(nil)
	_ pc.ConnectionBound = (*Adapter)(nil)
)
