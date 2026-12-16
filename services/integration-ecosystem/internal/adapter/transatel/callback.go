package transatel

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	callbackUC "zoikonex/integration-ecosystem/internal/usecase/callback"
)

// Inbound events (#178), from Transatel's public connectivity-management
// events spec (version 1.6, retrieved 2026-12-16).
//
// Transatel POSTs {"header": {eventId, eventType, eventDate}, "body": {...}}
// to the webhook URL registered with its webhooks API, and signs the raw body
// with the webhook's secret: X-TSL-Signature-256 = "sha256=" +
// hex(HMAC-SHA256(secret, body)). The webhook is registered with our callback
// URL and, as its secret, the same token that URL carries, so the signature is
// checked with the secret the URL has just proved. A 204 tells Transatel the
// event is stored.

// SignatureHeader is the header Transatel signs events in.
const SignatureHeader = "X-TSL-Signature-256"

// eventPrefix is shared by every connectivity-management event type.
const eventPrefix = "CONNECTIVITY-MANAGEMENT/"

// knownEvents are the event types this integration expects on a UK account:
// subscriber lifecycle and UK portability. France and Belgium portability
// events are not, and are stored as unknown so they alert.
var knownEvents = map[string]bool{}

func init() {
	for _, t := range []string{
		"SUBSCRIBER/PREACTIVATED", "SUBSCRIBER/ACTIVATED", "SUBSCRIBER/MODIFIED",
		"SUBSCRIBER/SIMCARD/SWAPPED", "SUBSCRIBER/MSISDN/SWAPPED",
		"SUBSCRIBER/SUSPENDED", "SUBSCRIBER/REACTIVATED", "SUBSCRIBER/TERMINATED",
		"SUBSCRIBER/ROAMING/ALERT", "SUBSCRIBER/TEST_MODE/EXITED",
		"SUBSCRIBER/HOLIDAY/ENTERED", "SUBSCRIBER/HOLIDAY/EXITED",
		"PORTABILITY/UK/PORT_IN/ATTACH/REQUESTED", "PORTABILITY/UK/PORT_IN/ATTACH/RECEIVED",
		"PORTABILITY/UK/PORT_IN/ATTACH/FAILED", "PORTABILITY/UK/PORT_IN/VALIDATED",
		"PORTABILITY/UK/PORT_IN/INVALIDATED", "PORTABILITY/UK/PORT_IN/DONE", "PORTABILITY/UK/PORT_IN/CANCELED",
		"PORTABILITY/UK/SWITCH_IN/ATTACH/REQUESTED", "PORTABILITY/UK/SWITCH_IN/ATTACH/RECEIVED",
		"PORTABILITY/UK/SWITCH_IN/ATTACH/FAILED", "PORTABILITY/UK/SWITCH_IN/VALIDATED",
		"PORTABILITY/UK/SWITCH_IN/INVALIDATED", "PORTABILITY/UK/SWITCH_IN/DONE", "PORTABILITY/UK/SWITCH_IN/CANCELED",
		"PORTABILITY/UK/PORT_OUT/VALIDATED",
	} {
		knownEvents[eventPrefix+t] = true
	}
}

// completingEvents are the events that report a write of ours as done. Each
// carries the transactionId the write answered with, so it completes that
// invocation as SUCCESS. (A failed transaction raises no event: its
// asyncStatus ERROR is read with transatel_transaction_get.)
var completingEvents = map[string]bool{
	eventPrefix + "SUBSCRIBER/ACTIVATED":       true,
	eventPrefix + "SUBSCRIBER/SUSPENDED":       true,
	eventPrefix + "SUBSCRIBER/REACTIVATED":     true,
	eventPrefix + "SUBSCRIBER/TERMINATED":      true,
	eventPrefix + "SUBSCRIBER/MODIFIED":        true,
	eventPrefix + "SUBSCRIBER/SIMCARD/SWAPPED": true,
	eventPrefix + "SUBSCRIBER/MSISDN/SWAPPED":  true,
}

// portOutcomes are the UK portability events that end a port-in or switch we
// requested, with the outcome each reports. VALIDATED and the ATTACH
// REQUESTED / RECEIVED steps are progress, not an end, and complete nothing.
var portOutcomes = map[string]string{}

func init() {
	for _, kind := range []string{"PORT_IN", "SWITCH_IN"} {
		base := eventPrefix + "PORTABILITY/UK/" + kind + "/"
		portOutcomes[base+"DONE"] = resultcode.OutcomeSuccess
		portOutcomes[base+"CANCELED"] = resultcode.OutcomeProviderRejected
		portOutcomes[base+"INVALIDATED"] = resultcode.OutcomeProviderRejected
		portOutcomes[base+"ATTACH/FAILED"] = resultcode.OutcomeProviderRejected
	}
}

// keptFields is everything of an event body this integration stores. A field
// not listed is dropped and named in "_omitted", so a new one shows up
// without its value being kept. Deliberately absent: authorizationCode (a
// PAC or STAC is a credential to move the number), primaryImsi, metadata,
// options, group and mvnoRef.
var keptFields = map[string]bool{
	"transactionId": true, "externalReference": true, "subscriberNumber": true, "source": true,
	"status": true, "statusDate": true, "activationDate": true, "terminationDate": true,
	"endCommitmentDate": true, "holidayRemainingDays": true, "ratePlan": true,
	"portabilityStatus": true, "portabilityDate": true, "attachDate": true,
	"dno": true, "rno": true, "country": true, "mcc": true, "mnc": true,
	"msisdn": true, "portabilityMsisdn": true, "simSerial": true,
}

// identifiers are the kept fields that name a subscriber. They are stored only
// as last four digits and a keyed hash, the form the rest of the platform uses.
var identifiers = map[string]guardrail.IdentifierType{
	"msisdn":            guardrail.IdentifierMSISDN,
	"portabilityMsisdn": guardrail.IdentifierMSISDN,
	"simSerial":         guardrail.IdentifierICCID,
}

// CallbackParser reads Transatel events for the callback receiver. Hasher keys
// the subscriber identifiers it stores; nil keeps only their last four digits.
type CallbackParser struct {
	Hasher *guardrail.Hasher
}

type event struct {
	Header struct {
		EventID   string `json:"eventId"`
		EventType string `json:"eventType"`
		EventDate string `json:"eventDate"`
	} `json:"header"`
	Body map[string]any `json:"body"`
}

var (
	errNoSignature  = errors.New("no " + SignatureHeader + " header")
	errBadSignature = errors.New(SignatureHeader + " does not match the body")
)

// Verify checks X-TSL-Signature-256. It is required: the webhook is always
// registered with a secret, so an unsigned event did not come from it.
func (CallbackParser) Verify(secret, signature string, body []byte) error {
	signature = strings.TrimSpace(signature)
	if signature == "" {
		return errNoSignature
	}
	got, ok := strings.CutPrefix(signature, "sha256=")
	if !ok {
		return errBadSignature
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(strings.ToLower(got)), []byte(want)) {
		return errBadSignature
	}
	return nil
}

// Parse reads one event.
func (p CallbackParser) Parse(body []byte) (callbackUC.Parsed, error) {
	var e event
	if err := json.Unmarshal(body, &e); err != nil {
		return callbackUC.Parsed{}, err
	}
	if strings.TrimSpace(e.Header.EventType) == "" || strings.TrimSpace(e.Header.EventID) == "" {
		return callbackUC.Parsed{}, errors.New("transatel event has no eventType or eventId")
	}
	known := knownEvents[e.Header.EventType]
	stored := p.stored(e)
	payload := map[string]any{}
	for k, v := range stored {
		if k != "_omitted" {
			payload[k] = v
		}
	}
	storedJSON, _ := json.Marshal(stored)
	txn, _ := e.Body["transactionId"].(string)
	outcome := ""
	if txn != "" {
		if completingEvents[e.Header.EventType] {
			outcome = resultcode.OutcomeSuccess
		} else if o, ok := portOutcomes[e.Header.EventType]; ok {
			outcome = o
		}
	}
	return callbackUC.Parsed{
		Outcome:               outcome,
		OutcomeFinal:          outcome != "",
		RequestType:           e.Header.EventType,
		ProviderTransactionID: txn,
		// The event id is what Transatel redelivers under; kept where the
		// receiver keeps a provider's own delivery reference.
		BatchID:      e.Header.EventID,
		Known:        known,
		EventName:    eventName(e.Header.EventType, known),
		Stored:       storedJSON,
		EventPayload: payload,
	}, nil
}

// eventName is the canonical name an event is published under, for example
// CONNECTIVITY-MANAGEMENT/SUBSCRIBER/ACTIVATED ->
// integration.transatel.subscriber_activated.received.v1.
func eventName(eventType string, known bool) string {
	if !known {
		return "integration.transatel.unknown_event.received.v1"
	}
	slug := strings.ToLower(strings.TrimPrefix(eventType, eventPrefix))
	slug = strings.NewReplacer("/", "_", "-", "_").Replace(slug)
	return "integration.transatel." + slug + ".received.v1"
}

// stored is the event as it may be persisted: the header, the allowlisted body
// fields with identifiers pseudonymised, and the names of what was dropped.
func (p CallbackParser) stored(e event) map[string]any {
	out := map[string]any{
		"eventId": e.Header.EventID, "eventType": e.Header.EventType, "eventDate": e.Header.EventDate,
	}
	var omitted []string
	for k, v := range e.Body {
		if !keptFields[k] {
			omitted = append(omitted, "body."+k)
			continue
		}
		if t, ok := identifiers[k]; ok {
			raw, isString := v.(string)
			if !isString {
				continue
			}
			if value := guardrail.Normalize(t, raw); len(value) >= 4 {
				out[k+"Last4"] = value[len(value)-4:]
			}
			if p.Hasher != nil {
				if key, err := p.Hasher.Key(guardrail.SubscriberRef{Type: t, Value: raw}); err == nil {
					out[k+"Hmac"] = key.HMAC
				}
			}
			continue
		}
		switch v.(type) {
		case map[string]any, []any:
			omitted = append(omitted, "body."+k)
		default:
			out[k] = v
		}
	}
	if len(omitted) > 0 {
		sort.Strings(omitted)
		out["_omitted"] = omitted
	}
	return out
}

// Ack is an empty 204, which the events spec gives as the receipt.
func (CallbackParser) Ack(time.Time) (int, []byte) { return http.StatusNoContent, nil }

// Transatel sends no synchronous port-out validation: a UK port-out arrives
// as an event. These exist only to satisfy the receiver.
func (CallbackParser) PortOutAnswer(string) []byte  { return nil }
func (CallbackParser) ValidPortOutCode(string) bool { return false }

var _ callbackUC.Parser = CallbackParser{}
