package transatel

import (
	"context"
	"strings"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

func TestCatalogIsValid(t *testing.T) {
	if err := ValidateCatalog(); err != nil {
		t.Fatal(err)
	}
	if len(Catalog()) != 21 {
		t.Errorf("catalogue has %d entries", len(Catalog()))
	}
}

func catOp(name string) *capability.Operation {
	for _, e := range catalog {
		if e.Name == name {
			return &capability.Operation{OperationName: e.Name, HTTPMethod: e.Method, PathTemplate: e.Path}
		}
	}
	panic(name)
}

// A row is trusted as a catalogue entry only when name, method and path all
// match: a read's name on a write's path is a write.
func TestMutatesTrustsOnlyExactCatalogueRows(t *testing.T) {
	i := NewInterpreter()
	if i.Mutates(catOp(opSubscriberGetByICCID)) || !i.Mutates(catOp(opSubscriberTerminateByICCID)) {
		t.Fatal("catalogue reads and writes misclassified")
	}
	disguised := &capability.Operation{OperationName: opSubscriberGetByICCID, HTTPMethod: "POST",
		PathTemplate: "/api/subscribers/sim-serial/{iccid}/terminate"}
	if !i.Mutates(disguised) || i.Effect(disguised) != "" {
		t.Error("a read's name on the terminate path must be treated as an unknown write")
	}
	if i.Effect(catOp(opSubscriberTerminateByICCID)) != "MUTATE_IRREVERSIBLE" || i.Effect(catOp(opTransactionGet)) != "READ" {
		t.Error("effect classes wrong")
	}
}

func TestInterpret(t *testing.T) {
	i := NewInterpreter()
	cases := []struct {
		name    string
		status  int
		body    string
		mutates bool
		outcome string
		code    string
	}{
		{"read ok", 200, `{"status":"Active"}`, false, resultcode.OutcomeSuccess, ""},
		{"write accepted is pending", 201, `{"transactionId":"t1","transactionStatus":"SUCCESS"}`, true, resultcode.OutcomePending, ""},
		{"not found", 400, `{"title":"SUBSCRIBER_NOT_FOUND","detail":"Subscriber is unknown"}`, true, resultcode.OutcomeProviderRejected, "SUBSCRIBER_NOT_FOUND"},
		{"pending on SIM", 409, `{"title":"CONFLICT","detail":"Another request is still pending on this SIM card"}`, true, resultcode.OutcomeProviderRejected, "CONFLICT"},
		{"unknown 4xx title", 400, `{"title":"SOMETHING_NEW","detail":"x"}`, true, resultcode.OutcomeProviderRejected, "SOMETHING_NEW"},
		{"wrong path", 404, `{"title":"NOT_FOUND"}`, true, resultcode.OutcomeProviderRejected, "NOT_FOUND"},
		{"not permitted is a refusal", 501, `{"title":"NOT_IMPLEMENTED","detail":"Service access is not permitted"}`, true, resultcode.OutcomeProviderRejected, "NOT_IMPLEMENTED"},
		{"auth", 401, `{"title":"UNAUTHORIZED"}`, true, resultcode.OutcomeProviderRejected, "UNAUTHORIZED"},
		{"server error on a write", 500, `{"title":"INTERNAL_ERROR"}`, true, resultcode.OutcomeOutcomeUnknown, "INTERNAL_ERROR"},
		{"server error on a read", 503, ``, false, resultcode.OutcomeProviderError, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := i.Interpret(context.Background(), nil, nil, c.status, []byte(c.body), c.mutates)
			if got.Outcome != c.outcome || got.Code != c.code {
				t.Errorf("got %s %q, want %s %q", got.Outcome, got.Code, c.outcome, c.code)
			}
			if c.mutates && got.Retryable {
				t.Error("a write is never retryable")
			}
		})
	}
	if got := i.Interpret(context.Background(), nil, nil, 503, nil, false); !got.Retryable {
		t.Error("a read on a 5xx may be retried")
	}
}

func TestResponseTransactionID(t *testing.T) {
	i := NewInterpreter()
	if id := i.ResponseTransactionID(201, specBody(t, "activate_201.json")); id != "c1e2fac8-0572-4e2c-a487-c3cc5cbbc85c" {
		t.Errorf("id = %q", id)
	}
	for name, c := range map[string]struct {
		status int
		body   string
	}{
		"error":    {409, `{"transactionId":"t1"}`},
		"no id":    {201, `{}`},
		"not json": {201, `x`},
		"too long": {201, `{"transactionId":"` + string(make([]byte, 65)) + `"}`},
	} {
		if id := i.ResponseTransactionID(c.status, []byte(c.body)); id != "" {
			t.Errorf("%s: read %q", name, id)
		}
	}
}

func TestSubscribersInBody(t *testing.T) {
	i := NewInterpreter()
	refs, ok := i.Subscribers([]byte(`{"newSimSerial":"8944000000000000002"}`))
	if !ok || len(refs) != 1 || refs[0].Type != guardrail.IdentifierICCID {
		t.Errorf("sim swap: %+v %v", refs, ok)
	}
	refs, ok = i.Subscribers([]byte(`{"msisdn":"447700900002"}`))
	if !ok || len(refs) != 1 || refs[0].Type != guardrail.IdentifierMSISDN {
		t.Errorf("number swap: %+v %v", refs, ok)
	}
	if refs, ok := i.Subscribers([]byte(`{}`)); !ok || len(refs) != 0 {
		t.Errorf("empty: %+v %v", refs, ok)
	}
	for _, bad := range []string{`not json`, `{"newSimSerial":123}`, `{"msisdn":""}`} {
		if _, ok := i.Subscribers([]byte(bad)); ok {
			t.Errorf("%s read as complete", bad)
		}
	}
}

func TestPathSubscribers(t *testing.T) {
	refs, rec := NewInterpreter().PathSubscribers(map[string]string{"iccid": "8944000000000000001", "transactionId": "t1"})
	if len(refs) != 1 || !rec["iccid"] || rec["transactionId"] {
		t.Errorf("%+v %v", refs, rec)
	}
	if refs, rec := NewInterpreter().PathSubscribers(map[string]string{"iccid": " "}); len(refs) != 0 || rec["iccid"] {
		t.Error("an empty SIM serial is not recognised")
	}
}

// ACTIVATED with a transaction id completes our activation.
func TestCompletingEventCarriesOutcome(t *testing.T) {
	got, err := CallbackParser{}.Parse(specBody(t, "event_subscriber_activated.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != resultcode.OutcomeSuccess || !got.OutcomeFinal {
		t.Errorf("outcome %q final %v", got.Outcome, got.OutcomeFinal)
	}
	port, _ := CallbackParser{}.Parse(specBody(t, "event_uk_port_in_done.json"))
	if port.Outcome != resultcode.OutcomeSuccess || !port.OutcomeFinal {
		t.Errorf("a done port-in completes its request: %q", port.Outcome)
	}
}

func TestPortEventOutcomes(t *testing.T) {
	for typ, want := range map[string]string{
		"PORTABILITY/UK/PORT_IN/DONE":            resultcode.OutcomeSuccess,
		"PORTABILITY/UK/SWITCH_IN/DONE":          resultcode.OutcomeSuccess,
		"PORTABILITY/UK/PORT_IN/CANCELED":        resultcode.OutcomeProviderRejected,
		"PORTABILITY/UK/PORT_IN/INVALIDATED":     resultcode.OutcomeProviderRejected,
		"PORTABILITY/UK/SWITCH_IN/ATTACH/FAILED": resultcode.OutcomeProviderRejected,
		"PORTABILITY/UK/PORT_IN/VALIDATED":       "",
		"PORTABILITY/UK/PORT_IN/ATTACH/RECEIVED": "",
		"PORTABILITY/UK/PORT_OUT/VALIDATED":      "",
	} {
		body := `{"header":{"eventId":"e1","eventType":"` + eventPrefix + typ + `"},"body":{"transactionId":"t1"}}`
		got, err := CallbackParser{}.Parse([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if got.Outcome != want || got.OutcomeFinal != (want != "") {
			t.Errorf("%s: outcome %q final %v, want %q", typ, got.Outcome, got.OutcomeFinal, want)
		}
	}
	// Without a transaction id there is nothing to complete.
	got, _ := CallbackParser{}.Parse([]byte(`{"header":{"eventId":"e1","eventType":"` + eventPrefix + `PORTABILITY/UK/PORT_IN/DONE"},"body":{}}`))
	if got.Outcome != "" {
		t.Error("an event without a transactionId must not carry an outcome")
	}
}

func TestPortInNumberIsASubscriber(t *testing.T) {
	refs, ok := NewInterpreter().Subscribers([]byte(`{"authorizationCode":{"type":"PAC","code":"ABC123456"},"portabilityMsisdn":"447700900009"}`))
	if !ok || len(refs) != 1 || refs[0].Value != "447700900009" {
		t.Errorf("the number being ported in must be checked in UAT: %+v %v", refs, ok)
	}
}

func TestSecretCallsAreWrites(t *testing.T) {
	n := 0
	for _, e := range Catalog() {
		if e.Secret {
			n++
		}
	}
	if n != 4 {
		t.Errorf("%d calls carry a credential, want 4 (PAC/STAC request, eSIM release, webhook create and update)", n)
	}
	for _, e := range Catalog() {
		if strings.Contains(e.Path, "{code}") {
			t.Errorf("%s puts a switching code in the URL", e.Name)
		}
	}
}

// Account-level writes (webhooks) may run in UAT without a test subscriber;
// a line write never may, and a disguised row is not trusted.
func TestUATCatalogueWriteOnlyForAccountLevelRows(t *testing.T) {
	i := NewInterpreter()
	if !i.UATCatalogueWrite(catOp(opWebhookCreate)) || !i.UATCatalogueWrite(catOp(opWebhookTest)) {
		t.Error("webhook writes configure the account and need no test subscriber")
	}
	if i.UATCatalogueWrite(catOp(opWebhookList)) {
		t.Error("a read is not a catalogue write")
	}
	for _, name := range []string{opSIMActivateByICCID, opSubscriberTerminateByICCID, opUKPortInRequest} {
		if i.UATCatalogueWrite(catOp(name)) {
			t.Errorf("%s writes a line and must name a test subscriber", name)
		}
	}
	disguised := &capability.Operation{OperationName: opWebhookCreate, HTTPMethod: "POST", PathTemplate: "/connectivity-management/subscribers/api/subscribers/sim-serial/{iccid}/terminate"}
	if i.UATCatalogueWrite(disguised) {
		t.Error("a webhook name on a line path must not pass as account-level")
	}
}
