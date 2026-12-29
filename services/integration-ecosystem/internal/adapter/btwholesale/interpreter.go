package btwholesale

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

// Interpreter is BT Wholesale's hook into the invocation gateway, registered
// under ProviderName in invocation Options.Interpreters and Options.Decorators.
//
// As a ResponseInterpreter it does two things the generic path cannot:
//
//   - Mutates comes from this catalogue, not from the operator-set
//     is_retryable. Every operation that is not auto-retry-safe is reported
//     as effectful, so it is attempted once and never dead-lettered for
//     replay, whatever its capability-matrix row says.
//   - Interpret classifies by HTTP status and keeps a code token only, so the
//     ledger's error_summary and a DLQ failure_reason never carry BT's error
//     prose, which may echo a site contact's name or email.
//
// As a RequestDecorator it adds the headers BT's gateway requires on every
// request: a fresh APIGW-Tracking-Header, and apigw-client-id where the
// document shows it.
type Interpreter struct {
	newTrackingID func() string
}

// NewInterpreter builds the interpreter.
func NewInterpreter() *Interpreter { return &Interpreter{newTrackingID: newTrackingID} }

// PrepareBody sends the body unchanged. BT has no per-request body field.
func (*Interpreter) PrepareBody(_ string, body []byte) ([]byte, string, error) {
	return body, "", nil
}

// Interpret classifies an answer by HTTP status. See errors.go.
func (*Interpreter) Interpret(_ context.Context, _ *connector.Connector, _ *capability.Operation, status int, body []byte, mutates bool) resultcode.Interpretation {
	return interpret(status, body, mutates)
}

// SentTransactionID records BT's order id (API 9's productOrder.id) on the
// ledger row of an accepted order submission, so a later notification naming
// that order can be correlated with it, and a repeated submission under the
// same idempotency key can be answered from the ledger
// (invocation.SentTransactionReader).
//
// The invocation layer asks for every BT answer and does not say which
// operation it was, so the order is recognised by what was sent: a
// BTProductOrder body. Its answer is recorded only when it is a 2xx JSON
// object whose externalId is exactly the order reference we sent and whose
// state is "acknowledged", the one state the document shows. A missing or
// different externalId may be an answer about another order, and is recorded
// under nothing, so it can neither complete this invocation nor be matched
// to a notification. An id longer than the ledger column records nothing.
func (*Interpreter) SentTransactionID(sent []byte, status int, body []byte) string {
	if status < 200 || status >= 300 {
		return ""
	}
	var asked struct {
		Type       string `json:"@type"`
		ExternalID string `json:"externalId"`
	}
	if json.Unmarshal(sent, &asked) != nil || asked.Type != "BTProductOrder" {
		return ""
	}
	ref := strings.TrimSpace(asked.ExternalID)
	var v struct {
		ID         string `json:"id"`
		ExternalID string `json:"externalId"`
		State      string `json:"state"`
	}
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	id := strings.TrimSpace(v.ID)
	if id == "" || len(id) > maxCallbackIDLen || ref == "" ||
		strings.TrimSpace(v.ExternalID) != ref || !orderAcknowledged(v.State) {
		return ""
	}
	return id
}

// maxReplaySiteAddressIDLen bounds the site address id kept for a replay.
// It is this service's storage bound, not a BT rule: a longer id is still
// returned by the live call, but a repeat of it is answered OUTCOME_UNKNOWN.
const maxReplaySiteAddressIDLen = 64

// ReplayReference keeps the site address id an address registration (API 4)
// was answered with, so a repeat of the same request under the same
// idempotency key returns it without registering again
// (invocation.ReplayReferenceReader).
//
// The registration is recognised by what was sent, a BtGeographicAddress
// body, and its answer must be a 2xx JSON object with a non-empty id: the id
// the live call reports (parseAddressRegister). The id's format is not
// checked; BT has not confirmed it. It is never a transaction id: it is not
// recorded on the ledger row and never correlated with an order notification.
func (*Interpreter) ReplayReference(sent []byte, status int, body []byte) string {
	if status < 200 || status >= 300 {
		return ""
	}
	var asked struct {
		Type string `json:"@type"`
	}
	if json.Unmarshal(sent, &asked) != nil || asked.Type != "BtGeographicAddress" {
		return ""
	}
	var v struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	id := strings.TrimSpace(v.ID)
	if id == "" || len(id) > maxReplaySiteAddressIDLen {
		return ""
	}
	return id
}

// Mutates reports whether an operation may have an effect at BT. Unknown
// operations are effectful.
func (*Interpreter) Mutates(op *capability.Operation) bool {
	if op == nil {
		return true
	}
	entry, ok := Lookup(op.OperationName)
	if !ok {
		return true
	}
	return effectful(entry.CanonicalOp)
}

// UATUnverifiable refuses every BT operation on a connector in UAT on
// production. That mode confines calls to registered test subscribers by
// MSISDN or ICCID, and no BT request names one, so the allowlist could
// confine nothing.
func (*Interpreter) UATUnverifiable(*capability.Operation) bool { return true }

// headerTracking is BT's per-request audit header (handover document, every
// API). headerClientID is the operation-scoped client id (APIs 8 and 9).
const (
	headerTracking = "APIGW-Tracking-Header"
	headerClientID = "apigw-client-id"
)

// ErrNoClientID: an operation that needs apigw-client-id was asked of a
// connector whose credential does not hold one.
var ErrNoClientID = fmt.Errorf("%s is required for this BT Wholesale operation, and the connector's credential holds none: store it as the credential's value (header_name %s)", headerClientID, headerClientID)

// CanonicalOnly applies BroadbandPolicy to a BT connector's operations.
func (*Interpreter) CanonicalOnly(op *capability.Operation) bool {
	return BroadbandPolicy{}.CanonicalOnly(op)
}

// BroadbandPolicy is the FIXED_BROADBAND capability's dispatch policy. It is
// registered by connector type (invocation Options.CapabilityPolicies), so it
// applies to every broadband connector whatever its provider_name, and by
// provider through the Interpreter.
//
// It reserves for the canonical gateway, which applies the write gate, the
// site-contact resolver and a mandatory idempotency key, every operation
// that is not exactly one of this catalogue's reads: address registration,
// appointment booking, order submission, qualification, and anything
// unknown. "Exactly" means the registered row's name, method and path all
// match the catalogue entry, so a row named like a read but pointed at a
// write endpoint is reserved too.
type BroadbandPolicy struct{}

// CanonicalOnly reports whether op may be dispatched only by the canonical
// gateway.
func (BroadbandPolicy) CanonicalOnly(op *capability.Operation) bool {
	if op == nil {
		return true
	}
	entry, ok := Lookup(op.OperationName)
	if !ok || !strings.EqualFold(strings.TrimSpace(op.HTTPMethod), entry.Method) || op.PathTemplate != entry.Path {
		return true
	}
	spec, ok := pc.BroadbandSpec(entry.CanonicalOp)
	return !ok || !spec.IsRead()
}

// Prepare returns apigw-client-id for an operation that needs it, from the
// connector's credential.
//
// Only one form is accepted: the value stored under the credential's "value"
// key (as onboarding writes it), with header_name exactly apigw-client-id.
// Anything else fails closed with nothing sent. In particular a value read
// from a legacy alias (api_key, secret, token), or one whose header name is
// missing, is refused: either could be some other secret, such as the OAuth2
// client secret, which would then leave in a header. The OAuth2 client id and
// secret are separate fields and are never read here.
func (*Interpreter) Prepare(op *capability.Operation, cred *domcred.Credential) (map[string]string, error) {
	if op == nil {
		return nil, nil
	}
	entry, ok := Lookup(op.OperationName)
	if !ok || !entry.RequiresClientID {
		return nil, nil
	}
	if cred == nil || strings.TrimSpace(cred.Value) == "" {
		return nil, ErrNoClientID
	}
	if cred.ValueKey != domcred.ValueKeyCanonical {
		return nil, fmt.Errorf("the connector credential's value was not stored under %q, so it is not sent as %s: resubmit the credential through onboarding", domcred.ValueKeyCanonical, headerClientID)
	}
	if h := strings.TrimSpace(cred.HeaderName); h != headerClientID {
		return nil, fmt.Errorf("the connector credential's header_name must be %s for its value to be sent as one", headerClientID)
	}
	if strings.ContainsAny(cred.Value, "\r\n") {
		return nil, fmt.Errorf("the connector credential's %s contains a line break", headerClientID)
	}
	return map[string]string{headerClientID: strings.TrimSpace(cred.Value)}, nil
}

// PerRequest returns a fresh tracking id. Called for every HTTP request,
// retries and the re-send after a token refresh included.
func (i *Interpreter) PerRequest() map[string]string {
	return map[string]string{headerTracking: i.newTrackingID()}
}

// newTrackingID returns a random UUID v4, the form the document's samples use.
func newTrackingID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// A predictable id would defeat BT's per-request audit trail.
		panic("crypto/rand unavailable: " + err.Error())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
