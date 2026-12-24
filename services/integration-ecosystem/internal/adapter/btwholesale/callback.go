package btwholesale

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	callbackUC "zoikonex/integration-ecosystem/internal/usecase/callback"
)

// CallbackParser reads BT order notifications (API 8) for the provider
// callback receiver.
//
// It is NOT registered with the receiver (callbackUC.WithProvider) and must
// not be until BT confirms how its calls to us are authenticated. Verify
// therefore refuses every notification: BT's request carries an
// Authorization bearer token and an apigw-client-id, but what either is
// checked against on our side is not documented, and the receiver reads
// neither header. Accepting a notification on the URL secret alone would
// treat an unconfirmed sender as BT.
//
// Even if registered, Parse never sets an Outcome, so a notification would be
// stored and published but would complete no invocation: matching a
// notification to the order it reports needs BT's state vocabulary and
// ordering rules, which are not confirmed either.
type CallbackParser struct{}

var _ callbackUC.Parser = CallbackParser{}

// ErrCallbackAuthUnconfirmed refuses every BT notification until BT's
// authentication of its calls to us is confirmed.
var ErrCallbackAuthUnconfirmed = errors.New("bt wholesale notifications are refused: how BT authenticates its calls to us is not confirmed")

// Column limits of integration.provider_callbacks. A value that does not fit
// is refused, never truncated: a truncated id would match the wrong order.
const (
	maxRequestType   = 80
	maxCallbackIDLen = 64
)

// Event names the receiver publishes under. Fixed per documented event type,
// never derived from the provider's text.
const (
	eventNameStateChange = "integration.bt_wholesale.product_order_state_change.received.v1"
	eventNameCreation    = "integration.bt_wholesale.product_order_creation.received.v1"
	eventNameUnknown     = "integration.bt_wholesale.unknown_event.received.v1"
)

// Verify refuses every notification. See ErrCallbackAuthUnconfirmed.
func (CallbackParser) Verify(string, string, []byte) error { return ErrCallbackAuthUnconfirmed }

// Parse reads one notification through ParseNotification, so only what that
// keeps is stored or published: identifiers, the event type and time, the
// canonical order state and error subCodes. BT's message and reason text are
// already dropped.
func (CallbackParser) Parse(body []byte) (callbackUC.Parsed, error) {
	n, err := ParseNotification(body)
	if err != nil {
		return callbackUC.Parsed{}, err
	}
	if len(n.EventType) > maxRequestType {
		return callbackUC.Parsed{}, fmt.Errorf("bt notification eventType is longer than %d characters", maxRequestType)
	}
	for name, v := range map[string]string{"eventId": n.EventID, "productOrder.id": n.ProviderOrderReference} {
		if len(v) > maxCallbackIDLen {
			return callbackUC.Parsed{}, fmt.Errorf("bt notification %s is longer than %d characters", name, maxCallbackIDLen)
		}
	}
	stored, err := json.Marshal(n)
	if err != nil {
		return callbackUC.Parsed{}, err
	}
	var payload map[string]any
	if err := json.Unmarshal(stored, &payload); err != nil {
		return callbackUC.Parsed{}, err
	}
	return callbackUC.Parsed{
		RequestType: n.EventType,
		// BT's order id: what the order submission's answer is recorded
		// under (Interpreter.SentTransactionID). With no Outcome it
		// completes nothing.
		ProviderTransactionID: n.ProviderOrderReference,
		// The event id is kept where the receiver keeps a provider's own
		// delivery reference. Redeliveries are still recognised by the body
		// digest only: eventId's uniqueness across retries is unconfirmed.
		BatchID:      n.EventID,
		Known:        n.Known,
		EventName:    callbackEventName(n.EventType, n.Known),
		Stored:       stored,
		EventPayload: payload,
	}, nil
}

func callbackEventName(eventType string, known bool) string {
	switch {
	case known && eventType == EventOrderStateChange:
		return eventNameStateChange
	case known && eventType == EventOrderCreation:
		return eventNameCreation
	default:
		return eventNameUnknown
	}
}

// Ack is a placeholder. The handover describes a successful acknowledgement,
// but its exact status and body are not recorded here. It cannot be reached
// while Verify refuses every notification, and must be replaced with BT's
// documented answer before the parser is registered.
func (CallbackParser) Ack(time.Time) (int, []byte) { return http.StatusOK, nil }

// BT sends no synchronous port-out validation. These exist only to satisfy
// the receiver.
func (CallbackParser) PortOutAnswer(string) []byte  { return nil }
func (CallbackParser) ValidPortOutCode(string) bool { return false }
