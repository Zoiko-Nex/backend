// Package transatel is the anti-corruption layer for Transatel, the MVNA/MVNE
// serving Zoiko Mobile UK on the EE network (ZN-INT-MVNO-001 §5C, issue #72).
//
// This is the only place Transatel request shapes, field names and status
// strings may appear. Everything above it speaks providercontract.
//
// # Scope of this first slice
//
// Read-only: provisioning.subscriber.get. The canonical gateway refuses every
// provisioning write until idempotency, evidence and compensation are designed,
// and the UK MVNA interface pack has not been received. ZN-INT-MVNO-001 §5C is
// explicit that the published France "Light MVNO" guide is not a UK contract,
// so nothing here is derived from it.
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
)

// Mappings is the slice of the INT-ARC-012 mapping registry this adapter reads.
// dommap.Repository satisfies it; tests supply a fake.
type Mappings interface {
	ResolveReverse(ctx context.Context, connectorID string, kind dommap.Kind, providerValue string) (string, error)
}

// Adapter implements providercontract.Adapter for Transatel provisioning reads.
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
	return []pc.Operation{pc.OpSubscriberGet}
}

// ─── Build ───────────────────────────────────────────────────────────────────

func (a *Adapter) Build(_ context.Context, op pc.Operation, canonical any) (*pc.ProviderCall, error) {
	if op != pc.OpSubscriberGet {
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("transatel adapter does not implement %q", op), "", "")
	}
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

// ─── Parse ───────────────────────────────────────────────────────────────────

// Parse translates a Transatel answer into the canonical response.
//
// Transatel's public APIs are REST and signal failure through HTTP status, so
// the status is classified here rather than through a result-code registry. If
// the UK pack shows business refusals arriving as 2xx with an error body (as
// Nexus does), this must move to an InterpretedParser instead.
func (a *Adapter) Parse(ctx context.Context, op pc.Operation, status int, body []byte) (any, error) {
	if op != pc.OpSubscriberGet {
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("transatel adapter cannot parse %q", op), "", "")
	}
	if status < 200 || status > 299 {
		return nil, errorFor(op, status, body)
	}
	if !json.Valid(body) {
		// A success we cannot read is not one.
		return nil, pc.NewError(pc.ErrCodeUnmapped,
			fmt.Sprintf("transatel answered %s with HTTP %d but the body is not JSON", op, status), "", "")
	}
	return a.parseSubscriber(ctx, body), nil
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

// providerError pulls a code and message from an error body, if there is one.
// Keys are unverified candidates, as above.
func providerError(body []byte) (code, msg string) {
	fields := flatten(body)
	return first(fields, []string{"code", "errorCode", "error_code", "error"}),
		first(fields, []string{"message", "errorMessage", "error_description", "description"})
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
