package btwholesale

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

// ─── CallbackParser (API 8) ──────────────────────────────────────────────────

// Every notification is refused until BT confirms how it authenticates its
// calls: no secret, signature or body gets through.
func TestCallbackParserRefusesEveryNotificationUntilAuthIsConfirmed(t *testing.T) {
	for _, c := range []struct{ secret, signature, body string }{
		{"", "", ""},
		{"url-secret", "", sampleNotification},
		{"url-secret", "Bearer synthetic-token", sampleNotification},
		{"url-secret", "sha256=00", sampleNotification},
	} {
		if err := (CallbackParser{}).Verify(c.secret, c.signature, []byte(c.body)); !errors.Is(err, ErrCallbackAuthUnconfirmed) {
			t.Errorf("Verify(%q, %q) = %v, want ErrCallbackAuthUnconfirmed", c.secret, c.signature, err)
		}
	}
}

func TestCallbackParserReadsTheDocumentedNotification(t *testing.T) {
	p, err := CallbackParser{}.Parse([]byte(sampleNotification))
	if err != nil {
		t.Fatal(err)
	}
	if p.RequestType != EventOrderStateChange || !p.Known || p.EventName != eventNameStateChange {
		t.Errorf("type = %q known=%v name=%q", p.RequestType, p.Known, p.EventName)
	}
	if p.ProviderTransactionID != "BT-ORD-1" || p.BatchID != "evt-0001" {
		t.Errorf("ids: txn=%q batch=%q", p.ProviderTransactionID, p.BatchID)
	}
	// Matching stays off: no outcome, so the receiver completes no invocation.
	if p.Outcome != "" || p.OutcomeFinal || len(p.Results) != 0 || p.PortOut != nil {
		t.Errorf("parser set an outcome: %+v", p)
	}
	if p.EventPayload["order_reference"] != "ZN-ORDER-1" || p.EventPayload["provider_order_reference"] != "BT-ORD-1" {
		t.Errorf("payload = %v", p.EventPayload)
	}
	// Only what ParseNotification keeps is stored or published: no prose, no
	// CUG, no offering.
	published, _ := json.Marshal(p.EventPayload)
	for _, kept := range []string{string(p.Stored), string(published)} {
		for _, dropped := range []string{"Zelda", "zelda", "refused", "CUG-TEST", "OFFER-MAIN", "relatedParty"} {
			if strings.Contains(kept, dropped) {
				t.Errorf("%q kept: %s", dropped, kept)
			}
		}
	}
	if !strings.Contains(string(p.Stored), `"error_sub_codes":["400-02"]`) {
		t.Errorf("stored = %s", p.Stored)
	}
}

// Event names are fixed per documented type, never built from BT's text, and
// no state, documented or not, produces an outcome.
func TestCallbackParserEventNamesAndNoOutcome(t *testing.T) {
	for body, want := range map[string]string{
		`{"eventId":"e1","eventType":"ProductOrderCreationNotification","event":{"productOrder":{"id":"BT-1","state":"acknowledged"}}}`: eventNameCreation,
		`{"eventId":"e2","eventType":"ProductOrderStateChangeEvent","event":{"productOrder":{"id":"BT-1","state":"completed"}}}`:        eventNameStateChange,
		`{"eventId":"e3","eventType":"Injected.Name/../x","event":{"productOrder":{"externalId":"ZN-1"}}}`:                              eventNameUnknown,
	} {
		p, err := CallbackParser{}.Parse([]byte(body))
		if err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		if p.EventName != want {
			t.Errorf("%s: name = %q, want %q", body, p.EventName, want)
		}
		if p.Outcome != "" || p.OutcomeFinal {
			t.Errorf("%s: outcome = %q final=%v", body, p.Outcome, p.OutcomeFinal)
		}
	}
}

func TestCallbackParserRefusesMalformedAndOversizedNotifications(t *testing.T) {
	long := func(n int) string { return strings.Repeat("x", n) }
	for name, body := range map[string]string{
		"not JSON":                `not json`,
		"no event id":             `{"eventType":"ProductOrderStateChangeEvent","event":{"productOrder":{"id":"x"}}}`,
		"no order identifier":     `{"eventId":"e","eventType":"ProductOrderStateChangeEvent","event":{}}`,
		"eventType over 80":       `{"eventId":"e","eventType":"` + long(81) + `","event":{"productOrder":{"id":"x"}}}`,
		"eventId over 64":         `{"eventId":"` + long(65) + `","eventType":"ProductOrderStateChangeEvent","event":{"productOrder":{"id":"x"}}}`,
		"productOrder.id over 64": `{"eventId":"e","eventType":"ProductOrderStateChangeEvent","event":{"productOrder":{"id":"` + long(65) + `"}}}`,
	} {
		if _, err := (CallbackParser{}).Parse([]byte(body)); err == nil {
			t.Errorf("%s: parsed, want refused", name)
		}
	}
	// At the column limits exactly, it fits.
	body := `{"eventId":"` + long(64) + `","eventType":"` + long(80) + `","event":{"productOrder":{"id":"` + long(64) + `"}}}`
	if _, err := (CallbackParser{}).Parse([]byte(body)); err != nil {
		t.Errorf("values at the column limits refused: %v", err)
	}
}

func TestCallbackParserAnswersNoPortOut(t *testing.T) {
	p := CallbackParser{}
	if p.PortOutAnswer("7A") != nil || p.ValidPortOutCode("7A") || p.ValidPortOutCode("6H") {
		t.Error("BT has no port-out validation")
	}
	if status, _ := p.Ack(time.Time{}); status < 200 || status > 299 {
		t.Errorf("ack status = %d", status)
	}
}

// The parser must not be registered with the callback receiver until BT's
// authentication is confirmed: registering it makes
// /v1/callbacks/bt-wholesale/... reachable.
func TestCallbackParserIsNotRegisteredInProduction(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "cmd", "server", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`btadapter\.CallbackParser`),
		regexp.MustCompile(`WithProvider\(\s*btadapter\.`),
	} {
		if re.Match(src) {
			t.Errorf("cmd/server/main.go matches %s: the BT callback parser must stay unregistered", re)
		}
	}
}

// ─── SentTransactionID (API 9) ───────────────────────────────────────────────

var _ invocationUC.SentTransactionReader = (*Interpreter)(nil)

// BT's interpreter is asked only through the request-bound reader, so an
// answer can never be recorded without being compared with what was sent.
func TestInterpreterHasNoRequestBlindTransactionReader(t *testing.T) {
	if _, ok := any(NewInterpreter()).(invocationUC.ResponseTransactionReader); ok {
		t.Error("the BT interpreter reads transaction ids without seeing the request")
	}
}

const (
	sentOrder  = `{"@type":"BTProductOrder","@baseType":"ProductOrder","externalId":"ZN-ORDER-1","productOrderItem":[]}`
	orderReply = `{"id":"BT-ORD-1","externalId":"ZN-ORDER-1","state":"acknowledged","requestedCompletionDate":"2026-02-20T08:00:00Z"}`
)

func TestSentTransactionIDRecordsAnAcceptedOrderThatEchoesOurReference(t *testing.T) {
	in := NewInterpreter()
	for _, status := range []int{200, 201, 202} {
		if got := in.SentTransactionID([]byte(sentOrder), status, []byte(orderReply)); got != "BT-ORD-1" {
			t.Errorf("status %d: %q, want BT-ORD-1", status, got)
		}
	}
	for name, reply := range map[string]string{
		"trimmed id":         `{"id":"  BT-ORD-2  ","externalId":"ZN-ORDER-1","state":"acknowledged"}`,
		"trimmed externalId": `{"id":"BT-ORD-2","externalId":" ZN-ORDER-1 ","state":"acknowledged"}`,
		"state case":         `{"id":"BT-ORD-2","externalId":"ZN-ORDER-1","state":"Acknowledged"}`,
	} {
		if got := in.SentTransactionID([]byte(sentOrder), 201, []byte(reply)); got != "BT-ORD-2" {
			t.Errorf("%s: %q, want BT-ORD-2", name, got)
		}
	}
	long := `{"id":"` + strings.Repeat("9", 64) + `","externalId":"ZN-ORDER-1","state":"acknowledged"}`
	if got := in.SentTransactionID([]byte(sentOrder), 201, []byte(long)); len(got) != 64 {
		t.Errorf("a 64-character id was not recorded: %q", got)
	}
}

func TestSentTransactionIDNeverRecordsAMismatchedOrUnacceptedOrder(t *testing.T) {
	in := NewInterpreter()
	for name, c := range map[string]struct {
		status int
		body   string
	}{
		"order refused":       {400, orderReply},
		"order failed":        {500, orderReply},
		"redirect":            {302, orderReply},
		"other externalId":    {201, `{"id":"BT-ORD-1","externalId":"ZN-ORDER-2","state":"acknowledged"}`},
		"externalId case":     {201, `{"id":"BT-ORD-1","externalId":"zn-order-1","state":"acknowledged"}`},
		"externalId prefix":   {201, `{"id":"BT-ORD-1","externalId":"ZN-ORDER-1X","state":"acknowledged"}`},
		"no externalId":       {201, `{"id":"BT-ORD-1","state":"acknowledged"}`},
		"blank externalId":    {201, `{"id":"BT-ORD-1","externalId":"  ","state":"acknowledged"}`},
		"externalId not text": {201, `{"id":"BT-ORD-1","externalId":1,"state":"acknowledged"}`},
		"no state":            {201, `{"id":"BT-ORD-1","externalId":"ZN-ORDER-1"}`},
		"other state":         {201, `{"id":"BT-ORD-1","externalId":"ZN-ORDER-1","state":"rejected"}`},
		"no id":               {201, `{"externalId":"ZN-ORDER-1","state":"acknowledged"}`},
		"id over 64":          {201, `{"id":"` + strings.Repeat("9", 65) + `","externalId":"ZN-ORDER-1","state":"acknowledged"}`},
		"not JSON":            {201, `<html>ok</html>`},
		"empty":               {201, ``},
	} {
		if got := in.SentTransactionID([]byte(sentOrder), c.status, []byte(c.body)); got != "" {
			t.Errorf("%s: recorded %q, want nothing", name, got)
		}
	}

	// What was sent must itself be an order carrying a reference.
	for name, sent := range map[string]string{
		"no reference sent":    `{"@type":"BTProductOrder"}`,
		"blank reference sent": `{"@type":"BTProductOrder","externalId":"  "}`,
		"nothing sent":         ``,
		"not JSON sent":        `externalId=ZN-ORDER-1`,
	} {
		if got := in.SentTransactionID([]byte(sent), 201, []byte(orderReply)); got != "" {
			t.Errorf("%s: recorded %q, want nothing", name, got)
		}
	}
}

// The other BT operations never record an order id, even when BT's answer
// looks like an order.
func TestOtherBTOperationsNeverRecordAnOrderID(t *testing.T) {
	in := NewInterpreter()
	for name, c := range map[string]struct {
		sent, reply string
		status      int
	}{
		"address search (API 2)":  {``, `[{"id":"A00000000001","postcode":"AB1 2CD"}]`, 200},
		"line availability (3)":   {``, `{"lineAvailability":[{"technology":"FTTC","available":true}]}`, 200},
		"address register (4)":    {`{"@type":"GeographicAddress","streetNr":"1","externalId":"ZN-ORDER-1"}`, `{"id":"R00000000001","streetNr":"1","postcode":"AB1 2CD"}`, 201},
		"qualification (5)":       {`{"@type":"ProductOfferingQualification","externalId":"ZN-ORDER-1"}`, `{"id":"POQ-1","state":"done"}`, 200},
		"appointment search (6)":  {`{"@type":"SearchTimeSlot"}`, `{"availableTimeSlot":[{"id":"TS001"}]}`, 200},
		"appointment booking (7)": {`{"@type":"Appointment"}`, `{"id":"APPT-1","BESAppointmentId":"APPT-1","state":"confirmed"}`, 201},
		// An order-shaped answer to anything but an order is still not an order.
		"order-shaped answer to a registration": {`{"@type":"GeographicAddress","externalId":"ZN-ORDER-1"}`, orderReply, 201},
	} {
		if got := in.SentTransactionID([]byte(c.sent), c.status, []byte(c.reply)); got != "" {
			t.Errorf("%s: recorded %q, want nothing", name, got)
		}
	}
}

// ─── ReplayReference (API 4) ─────────────────────────────────────────────────

var _ invocationUC.ReplayReferenceReader = (*Interpreter)(nil)

const (
	sentRegistration  = `{"streetNr":"1","streetName":"Example Lane","postcode":"AB1 2CD","city":"London","country":"UK","@type":"BtGeographicAddress"}`
	registrationReply = `{"id":"R00000000001","streetNr":"1","streetName":"Example Lane","postcode":"AB1 2CD","city":"London","country":"UK"}`
)

func TestReplayReferenceKeepsASuccessfulRegistrationsSiteAddress(t *testing.T) {
	in := NewInterpreter()
	for _, status := range []int{200, 201, 202} {
		if got := in.ReplayReference([]byte(sentRegistration), status, []byte(registrationReply)); got != "R00000000001" {
			t.Errorf("status %d: %q, want R00000000001", status, got)
		}
	}
	// The format is BT's to confirm: no prefix is required.
	for reply, want := range map[string]string{
		`{"id":"  R00000000002  "}`:                            "R00000000002",
		`{"id":"X-9"}`:                                         "X-9",
		`{"id":"` + strings.Repeat("9", 64) + `"}`:             strings.Repeat("9", 64),
		`{"id":"R1","externalId":"ZN","state":"acknowledged"}`: "R1",
	} {
		if got := in.ReplayReference([]byte(sentRegistration), 201, []byte(reply)); got != want {
			t.Errorf("%s: %q, want %q", reply, got, want)
		}
	}
}

func TestReplayReferenceKeepsNothingUncertainOrForAnotherOperation(t *testing.T) {
	in := NewInterpreter()
	for name, c := range map[string]struct {
		sent, reply string
		status      int
	}{
		"refused":                 {sentRegistration, registrationReply, 400},
		"failed":                  {sentRegistration, registrationReply, 503},
		"redirect":                {sentRegistration, registrationReply, 302},
		"no id":                   {sentRegistration, `{"streetNr":"1"}`, 201},
		"blank id":                {sentRegistration, `{"id":"  "}`, 201},
		"id not text":             {sentRegistration, `{"id":7}`, 201},
		"id over the bound":       {sentRegistration, `{"id":"` + strings.Repeat("9", 65) + `"}`, 201},
		"not JSON":                {sentRegistration, `<html>ok</html>`, 201},
		"a list":                  {sentRegistration, `[` + registrationReply + `]`, 201},
		"empty":                   {sentRegistration, ``, 201},
		"an order":                {sentOrder, orderReply, 201},
		"an appointment booking":  {`{"@type":"Appointment"}`, `{"id":"APPT-1","state":"confirmed"}`, 201},
		"a qualification":         {`{"@type":"btProductOfferingQualification"}`, `{"id":"POQ-1","state":"done"}`, 200},
		"nothing sent":            {``, registrationReply, 201},
		"sent body not JSON":      {`streetName=Example`, registrationReply, 201},
		"other address type sent": {`{"@type":"GeographicAddress"}`, registrationReply, 201},
	} {
		if got := in.ReplayReference([]byte(c.sent), c.status, []byte(c.reply)); got != "" {
			t.Errorf("%s: kept %q, want nothing", name, got)
		}
	}
	// A registration's id is never an order transaction id.
	if got := in.SentTransactionID([]byte(sentRegistration), 201, []byte(registrationReply)); got != "" {
		t.Errorf("a registration recorded transaction id %q", got)
	}
}
