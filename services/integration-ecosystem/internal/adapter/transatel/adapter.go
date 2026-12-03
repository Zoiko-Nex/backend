// Package transatel is the anti-corruption layer for Transatel, the MVNA/MVNE
// serving Zoiko Mobile UK on the EE network (ZN-INT-MVNO-001 §5C, issue #72).
//
// This is the only place Transatel request shapes, field names and status
// strings may appear. Everything above it speaks providercontract.
//
// # Scope
//
//   - provisioning.subscriber.get — read.
//   - provisioning.sim.activate — translation only. The canonical gateway still
//     refuses every provisioning write until idempotency, evidence and
//     compensation are designed (providergateway.dispatch); this adapter is
//     ready for when it stops refusing, as the Nexus adapter is.
//
// The UK MVNA interface pack has not been received. ZN-INT-MVNO-001 §5C is
// explicit that the published France "Light MVNO" guide is not a UK contract,
// so nothing here is derived from it. The activation body is taken from
// Zoiko's own legacy WooCommerce integration (transatel-api-manager v2.0.5),
// which activated live SIMs: `POST …/subscribers/sim-serial/{iccid}/activate`
// with ratePlan / externalReference, answering with a transactionId. That is
// evidence of a working shape, not a UK contract — see README.md.
//
// Suspend and restore are not implemented: the legacy integration never called
// them, so there is no evidence of their shape at all.
//
// # What is deliberately NOT here
//
//   - Authentication. Transatel issues OAuth2 client-credentials tokens; the
//     invocation gateway resolves credentials, and OAUTH2_CLIENT_CREDENTIALS
//     support is tracked separately (#67). An adapter never sees a secret.
//   - Endpoint paths. The adapter names a capability-matrix operation; the
//     matrix maps it to a path. Paths are registered once the UK pack confirms
//     them, so no unverified URL is compiled in.
//   - Status meanings. Transatel line states resolve through the connector's
//     registered STATUS mappings (INT-ARC-012). With none registered every
//     state is UNKNOWN — a wrong ACTIVE is unbilled service.
//   - eSIM profile lifecycle. §5C requires it to be kept separate from the
//     subscriber lifecycle. It needs its own canonical operations (profile
//     get / release / resend), which are a contract change, not a field on
//     SubscriberGetResponse. See README.md.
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

// apiVersion pins the provider API version (INT-API-006 / ED-2026-08 §6.1).
//
// "unconfirmed" until the UK MVNA pack names the version Zoiko is entitled to.
// A placeholder that says so beats a plausible-looking number nobody verified.
const apiVersion = "unconfirmed"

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
)

// Mappings is the slice of the INT-ARC-012 mapping registry this adapter reads.
// The postgres MappingRepository satisfies it; tests supply a fake.
type Mappings interface {
	// ResolveForward maps a canonical value to the provider's (plan on activate).
	ResolveForward(ctx context.Context, connectorID string, kind dommap.Kind, canonicalValue string) (string, error)
	// ResolveReverse maps a provider value to the canonical one (status, plan on read).
	ResolveReverse(ctx context.Context, connectorID string, kind dommap.Kind, providerValue string) (string, error)
}

// Adapter implements providercontract.Adapter for Transatel provisioning.
//
// The registered instance holds only the mapping registry. The gateway binds it
// to the resolved connector per call (ForConnector), so status and plan
// mappings always come from that connector — and, through the repository's
// tenant filter, that tenant.
type Adapter struct {
	mappings    Mappings
	connectorID string
}

// New builds the adapter the gateway registers. mappings may be nil, in which
// case every state reads UNKNOWN and no plan is reported.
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
	return []pc.Operation{pc.OpSubscriberGet, pc.OpSIMActivate}
}

// ─── Build ───────────────────────────────────────────────────────────────────

func (a *Adapter) Build(ctx context.Context, op pc.Operation, canonical any) (*pc.ProviderCall, error) {
	switch op {
	case pc.OpSubscriberGet:
		return a.buildSubscriberGet(canonical)
	case pc.OpSIMActivate:
		return a.buildSIMActivate(ctx, canonical)
	default:
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("transatel adapter does not implement %q", op), "", "")
	}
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

// activateBody is the Transatel activation request, as the legacy integration
// sent it. Only the fields ZoikoNex can fill from the canonical request are
// carried; see buildSIMActivate for what is left out and why.
type activateBody struct {
	RatePlan          string `json:"ratePlan"`
	ExternalReference string `json:"externalReference"`
}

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

	// An unmapped product must not fall through to a default plan: the legacy
	// integration hard-coded one, which activated every SIM on the same tariff
	// whatever the customer bought.
	if a.mappings == nil {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest,
			"no plan mapping is configured, so a canonical product cannot be resolved to a transatel rate plan (INT-ARC-012)", "", "")
	}
	ratePlan, err := a.mappings.ResolveForward(ctx, a.connectorID, dommap.KindPlan, req.PlanReference)
	if err != nil || strings.TrimSpace(ratePlan) == "" {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("no registered transatel rate plan for product %q", req.PlanReference), "", "")
	}

	// externalReference carries the idempotency key, so a Transatel transaction
	// can be traced back to the exact ZoikoNex attempt that caused it, and an
	// OUTCOME_UNKNOWN can be reconciled by looking it up. Whether Transatel
	// deduplicates on it is unknown (README question 10): nothing here assumes
	// it does.
	//
	// Not sent, though the legacy integration did:
	//   - subscriberCountryOfResidence: not on the canonical request, and the
	//     legacy defaults ("FRA", "UK") were wrong. Pending the UK pack.
	//   - options (bundle add-ons) and group: no canonical concept yet.
	// PostalCode is ignored: Transatel numbers come with the SIM, not a pool.
	body, err := json.Marshal(activateBody{RatePlan: strings.TrimSpace(ratePlan), ExternalReference: strings.TrimSpace(req.IdempotencyKey)})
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
// Transatel's public APIs are REST and signal failure through HTTP status, so
// the status is classified here rather than through a result-code registry. If
// the UK pack shows business refusals arriving as 2xx with an error body (as
// Nexus does), this must move to an InterpretedParser instead.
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
	case pc.OpSIMActivate:
		if status < 200 || status > 299 {
			return nil, writeErrorFor(op, status, body)
		}
		return parseActivation(op, status, body)
	default:
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("transatel adapter cannot parse %q", op), "", "")
	}
}

// keysTransaction: the legacy integration read "transactionId" from every
// activation answer; the rest are defensive candidates.
var keysTransaction = []string{"transactionId", "transaction_id", "id"}

// parseActivation reads an accepted activation.
//
// Transatel answers with a transaction id, not the new line state: the
// activation is accepted, not yet applied. So the result is PENDING and
// unconfirmed, and the caller must read the subscriber (or await an event)
// before treating the line as live — a premature ACTIVE is billed service with
// no signal.
func parseActivation(op pc.Operation, status int, body []byte) (any, error) {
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
			fmt.Sprintf("transatel answered %s with HTTP %d but the body is not JSON; the activation may have been accepted, so query subscriber state before retrying", op, status), "", "")
	}
	fields := flatten(body)
	result.Subscriber = pc.SubscriberRef{ICCID: first(fields, keysICCID), MSISDN: first(fields, keysMSISDN)}
	result.ProviderReference = first(fields, keysTransaction)
	return result, nil
}

// Field names are UNVERIFIED. They are the candidates a SIM-centric REST API
// is likely to use, read defensively so that a wrong guess yields an empty
// field (and so UNKNOWN), never a wrong value. Narrow this list to the single
// confirmed key per field once the UK pack or a captured response exists.
var (
	keysICCID  = []string{"iccid", "simSerial", "sim_serial"}
	keysMSISDN = []string{"msisdn", "MSISDN"}
	keysStatus = []string{"status", "lineStatus", "line_status", "simStatus", "sim_status"}
	keysPlan   = []string{"ratePlan", "rate_plan", "offer", "offerCode", "offer_code"}
	keysRef    = []string{"subscriberId", "subscriber_id", "id"}
)

func (a *Adapter) parseSubscriber(ctx context.Context, body []byte) *pc.SubscriberGetResponse {
	fields := flatten(body)
	resp := &pc.SubscriberGetResponse{
		Subscriber: pc.SubscriberRef{
			ICCID:  first(fields, keysICCID),
			MSISDN: first(fields, keysMSISDN),
		},
		State:             a.canonicalState(ctx, first(fields, keysStatus)),
		ProviderReference: first(fields, keysRef),
	}
	// An unmapped plan code is left empty, which means "not mapped" — never
	// passed through, so a Transatel code cannot reach a core domain.
	if plan := first(fields, keysPlan); plan != "" && a.mappings != nil {
		if canonical, err := a.mappings.ResolveReverse(ctx, a.connectorID, dommap.KindPlan, plan); err == nil {
			resp.PlanReference = canonical
		}
	}
	return resp
}

// canonicalState resolves a Transatel line state through registered STATUS
// mappings. No built-in vocabulary, deliberately: see the package comment.
func (a *Adapter) canonicalState(ctx context.Context, providerStatus string) pc.ServiceState {
	if providerStatus == "" || a.mappings == nil {
		return pc.ServiceUnknown
	}
	canonical, err := a.mappings.ResolveReverse(ctx, a.connectorID, dommap.KindStatus, providerStatus)
	if err != nil {
		return pc.ServiceUnknown
	}
	switch s := pc.ServiceState(strings.ToUpper(strings.TrimSpace(canonical))); s {
	case pc.ServiceActive, pc.ServiceSuspended, pc.ServiceDeactivated, pc.ServicePending:
		return s
	default:
		// A mapping to anything else ("LIVE", a typo) is not trusted.
		return pc.ServiceUnknown
	}
}

// errorFor maps a non-2xx answer to the canonical taxonomy. Reads only: a write
// would need OUTCOME_UNKNOWN on 5xx/timeouts, which belongs with the write path.
func errorFor(op pc.Operation, status int, body []byte) *pc.Error {
	code, msg := providerError(body)
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return pc.NewError(pc.ErrCodeAuthentication,
			fmt.Sprintf("transatel rejected our credential on %s", op), code, msg)
	case status == http.StatusNotFound && code != "":
		// Only a 404 that carries a provider error body is read as "no such
		// subscriber". A bare 404 is as likely a wrong path_template as a
		// missing line, so it is reported as an adapter gap instead.
		return pc.NewError(pc.ErrCodeNotFound,
			fmt.Sprintf("transatel has no such subscriber for %s", op), code, msg)
	case status == http.StatusTooManyRequests:
		return pc.NewError(pc.ErrCodeRateLimited, fmt.Sprintf("transatel throttled %s", op), code, msg)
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
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return pc.NewError(pc.ErrCodeAuthentication,
			fmt.Sprintf("transatel rejected our credential on %s", op), code, msg)
	case status == http.StatusTooManyRequests:
		return pc.NewError(pc.ErrCodeRateLimited, fmt.Sprintf("transatel throttled %s", op), code, msg)
	case status == http.StatusNotFound && (code != "" || msg != ""):
		return pc.NewError(pc.ErrCodeNotFound,
			fmt.Sprintf("transatel has no such SIM for %s", op), code, msg)
	case status == http.StatusNotFound:
		// Bare 404: most likely a wrong path_template, so nothing was reached.
		return pc.NewError(pc.ErrCodeUnmapped,
			fmt.Sprintf("transatel answered %s with a bare HTTP 404; check the registered path before assuming the SIM is unknown", op), code, msg)
	case status == http.StatusBadRequest || status == http.StatusConflict || status == http.StatusUnprocessableEntity:
		// A business refusal. The legacy integration saw "…dedicated to
		// activation…" here for a SIM that was already active; that is reported
		// as a refusal with the provider's words, not reinterpreted as success,
		// because "already active" is not "active on the plan we asked for".
		return pc.NewError(pc.ErrCodeDeclined, fmt.Sprintf("transatel refused %s", op), code, msg)
	default:
		return pc.NewError(pc.ErrCodeOutcomeUnknown,
			fmt.Sprintf("transatel answered %s with HTTP %d; the effect is unknown, so query subscriber state before retrying or compensating", op, status),
			code, msg)
	}
}

// providerError pulls a code and message from an error body, if there is one.
// "detail" and "title" are what the legacy integration found in Transatel
// error bodies (problem-JSON style); the rest are unverified candidates.
func providerError(body []byte) (code, msg string) {
	fields := flatten(body)
	return first(fields, []string{"code", "errorCode", "error_code", "error"}),
		first(fields, []string{"detail", "message", "title", "errorMessage", "error_description", "description"})
}

// flatten copies scalar fields from a JSON object, and from one level of a
// nested "data" object, into a string map. Top-level keys win.
func flatten(body []byte) map[string]string {
	out := map[string]string{}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return out
	}
	if data, ok := obj["data"]; ok {
		absorb(out, data)
	}
	absorb(out, body)
	return out
}

func absorb(dst map[string]string, raw json.RawMessage) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return
	}
	for k, v := range obj {
		var s string
		if json.Unmarshal(v, &s) == nil {
			dst[k] = strings.TrimSpace(s)
			continue
		}
		var n json.Number
		if json.Unmarshal(v, &n) == nil {
			dst[k] = n.String()
		}
	}
}

func first(fields map[string]string, keys []string) string {
	for _, k := range keys {
		if v := fields[k]; v != "" {
			return v
		}
	}
	return ""
}

var (
	_ pc.Adapter         = (*Adapter)(nil)
	_ pc.ConnectionBound = (*Adapter)(nil)
)
