package nexus

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/guardrail"
)

// Samples verbatim from MVNOC Nexus Async Document v1.6 (ZN-INT-IDD-001
// Appendix A), stray spaces included.
const (
	asyncActivation = `{
   "subscriber": {
       "msisdn": "1234567890",
       "iccid": "8901240180144139000",
       "imsi": "310240184413000",
       "accountId": "10546019000",
       "isMultiline": false,
       "result": [ { "result": "100", "status": "SUCCESS" } ]
   },
   "requestType": "ActivateSubscriber",
   "partner-transaction-id": "Test1234"
}`
	asyncPortInProgress = `{
   "subscriber": {
      "msisdn": "9296787000",
       "iccid": "8901240180143580000",
       "imsi": "310240184358000",
       "result": [ { "result": "100", "resultMsg": "CONCURRENCE", "status": "INPROGRESS" } ]
   },
   "partner-transaction-id": " Partner0002",
   "requestType": "PortinMsisdn"
}`
	asyncPortResolution = `{
 "subscriber": {
   "msisdn": "3466289060",
   "iccid": "8901240387195097391",
   "imsi": "310240389509739",
   "accountId": "10557482542",
   "isMultiline": false,
   "result": [ { "result": "GENS-0047", "resultMsg": "8A-ACCOUNT_NUM_REQ_OR_INCORRECT", "status": "ResolutionRequired" } ]
 },
 "partner-transaction-id": "Partner0001",
 "requestType": "PortinMsisdn"
}`
	asyncBatch = `{
   " batchId": 928,
   "completionDateTime": "2026-01-30T02:25:20",
   " batchResults": { " totalSuccess": 5, " totalFailure": 0 },
   "requestType": " BatchCompleteNotification"
}`
	asyncPortOutValidation = `{
   "subscriber": { "msisdn": "9098964000", "iccid": "8901240187144820000" },
   "port": {
       "name": "FRANK NAPI",
       "ospAccountNumber": "1067387",
       "ospAccountPassword": "9710",
       "ospSubscriberAddress": { "street1": "BANDERA ST", "city": "MONTCLAIR", "state": "CA", "zip": "91763" }
   },
   "requestType": "PortoutValidation"
}`
	asyncSMSReply = `{ "msisdn": "4158089000", "serviceGrade": "SG11191", "shortCode": "1119", "messageType": "REST", "smsText": "EasyTouch U-100 Insulin Syringe", "requestType": "SMSReplyNotification" }`
)

func TestParseActivationNotification(t *testing.T) {
	n, err := ParseNotification([]byte(asyncActivation))
	if err != nil {
		t.Fatal(err)
	}
	if n.RequestType != "ActivateSubscriber" || n.ProviderTransactionID != "Test1234" || !n.Known() {
		t.Fatalf("got %+v", n)
	}
	if len(n.Results) != 1 || n.Results[0].Code != "100" || n.Results[0].Pending {
		t.Fatalf("results %+v", n.Results)
	}
	if n.EventName() != "integration.nexus.activate_subscriber.received.v1" {
		t.Fatalf("event %q", n.EventName())
	}
}

func TestParsePortNotificationsTrimAndClassify(t *testing.T) {
	n, err := ParseNotification([]byte(asyncPortInProgress))
	if err != nil {
		t.Fatal(err)
	}
	if n.ProviderTransactionID != "Partner0002" {
		t.Fatalf("the spec's leading space was not trimmed: %q", n.ProviderTransactionID)
	}
	if len(n.Results) != 1 || !n.Results[0].Pending {
		t.Fatalf("INPROGRESS port should be pending: %+v", n.Results)
	}

	n, _ = ParseNotification([]byte(asyncPortResolution))
	if n.Results[0].Code != "GENS-0047" || !strings.HasPrefix(n.Results[0].Message, "8A-") {
		t.Fatalf("resolution required: %+v", n.Results)
	}
}

func TestParseBatchNotificationWithSpacedKeys(t *testing.T) {
	n, err := ParseNotification([]byte(asyncBatch))
	if err != nil {
		t.Fatal(err)
	}
	if n.RequestType != "BatchCompleteNotification" || n.BatchID != "928" || !n.Known() {
		t.Fatalf("the spec's spaced keys and values were not handled: %+v", n)
	}
	results, _ := n.Normalised["batchResults"].(map[string]any)
	if results["totalSuccess"] == nil {
		t.Fatalf("nested spaced keys not trimmed: %v", n.Normalised)
	}
}

func TestPortOutValidationNeverPersistsThePassword(t *testing.T) {
	n, err := ParseNotification([]byte(asyncPortOutValidation))
	if err != nil {
		t.Fatal(err)
	}
	if n.PortOut == nil || n.PortOut.AccountNumber != "1067387" || n.PortOut.AccountPassword != "9710" || n.PortOut.ZIP != "91763" {
		t.Fatalf("port-out fields: %+v", n.PortOut)
	}
	if strings.Contains(string(n.Stored(testHasher)), "9710") {
		t.Fatalf("the account password would be stored: %s", n.Stored(testHasher))
	}
	event, _ := json.Marshal(n.EventPayload(testHasher))
	if strings.Contains(string(event), "9710") || strings.Contains(string(event), "1067387") {
		t.Fatalf("port-out account details would be evented: %s", event)
	}
	// The original notification is not mutated by redaction.
	if n.PortOut.AccountPassword != "9710" {
		t.Fatal("redaction changed the parsed request")
	}
}

func TestSMSReplyContentIsNotEvented(t *testing.T) {
	n, _ := ParseNotification([]byte(asyncSMSReply))
	event, _ := json.Marshal(n.EventPayload(testHasher))
	if strings.Contains(string(event), "Insulin") {
		t.Fatalf("a subscriber's SMS content would be evented: %s", event)
	}
}

func TestRepliesMatchTheSpec(t *testing.T) {
	ack := Ack(time.Date(2024, 8, 9, 8, 40, 59, 0, time.UTC))
	if string(ack) != `{"Timestamp":"202408090840Z","message":"success"}` {
		t.Fatalf("ack %s", ack)
	}
	if got := string(PortOutAnswer("7A")); got != `{"Result":{"result":"7A","resultMsg":"MDN_OK","status":"SUCCESS"}}` {
		t.Fatalf("approval %s", got)
	}
	if !strings.Contains(string(PortOutAnswer("8C")), "PASS_PIN_REQ_OR_INCORRECT") {
		t.Fatal("8C description missing")
	}
}

func TestUnknownAndMalformedNotifications(t *testing.T) {
	n, err := ParseNotification([]byte(`{"requestType":"SomethingNew"}`))
	if err != nil || n.Known() || n.EventName() != "integration.nexus.unknown_notification.received.v1" {
		t.Fatalf("unknown type: %+v %v", n, err)
	}
	if _, err := ParseNotification([]byte(`not json`)); err == nil {
		t.Fatal("non-JSON accepted")
	}
}

// Storage keeps what each type is known to carry and nothing else: the
// port-out account details and an SMS reply's text never reach the database,
// whatever their spelling, and anything new is recorded by path only.
func TestStoredNotificationIsAnAllowlist(t *testing.T) {
	cases := []struct {
		name, body string
		absent     []string
		present    []string
	}{
		{"port-out validation", asyncPortOutValidation,
			[]string{"9710", "1067387", "FRANK", "BANDERA", "MONTCLAIR", "91763"},
			[]string{`"msisdnLast4":"4000"`, `"port"`}},
		{"port-out password spelt differently", `{"requestType":"PortoutValidation","subscriber":{"msisdn":"9098964000"},
			"OspAccountPassword":"9710","port":{"OSPACCOUNTPASSWORD":"9710"}}`,
			[]string{"9710"}, []string{"OspAccountPassword"}},
		{"SMS reply", asyncSMSReply,
			[]string{"Insulin", "Syringe"},
			[]string{`"smsTextSha256"`, `"smsTextLength":31`, `"shortCode":"1119"`, `"smsText"`}},
		{"unknown type", `{"requestType":"SomethingNew","partner-transaction-id":"T1","secret":"s3cr3t","nested":{"pin":"1234"}}`,
			[]string{"s3cr3t", "1234"},
			[]string{`"partner-transaction-id":"T1"`, `"nested"`, `"secret"`}},
		{"activation", asyncActivation, nil,
			[]string{`"result":"100"`, `"accountId":"10546019000"`, `"partner-transaction-id":"Test1234"`}},
		{"batch", asyncBatch, nil, []string{`"batchId":928`, `"totalSuccess":5`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n, err := ParseNotification([]byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			stored := string(n.Stored(testHasher))
			event, _ := json.Marshal(n.EventPayload(testHasher))
			for _, s := range tc.absent {
				if strings.Contains(stored, s) || strings.Contains(string(event), s) {
					t.Errorf("%q kept: stored %s event %s", s, stored, event)
				}
			}
			for _, s := range tc.present {
				if !strings.Contains(stored, s) {
					t.Errorf("%q missing from %s", s, stored)
				}
			}
			if strings.Contains(string(event), "_omitted") {
				t.Errorf("bookkeeping published: %s", event)
			}
		})
	}
}

var testHasher = func() *guardrail.Hasher {
	h, err := guardrail.NewHasher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		panic(err)
	}
	return h
}()

// Subscriber identifiers are kept the way the rest of the platform keeps them
// (test subscribers, the invocation ledger): a keyed HMAC to match on and the
// last four digits to show. A plain value — or a plain hash of a ten-digit
// number — would be reversible.
func TestSubscriberIdentifiersAreNeverStoredInClear(t *testing.T) {
	msisdn, _ := testHasher.Key(guardrail.SubscriberRef{Type: guardrail.IdentifierMSISDN, Value: "1234567890"})
	iccid, _ := testHasher.Key(guardrail.SubscriberRef{Type: guardrail.IdentifierICCID, Value: "8901240180144139000"})
	n, err := ParseNotification([]byte(asyncActivation))
	if err != nil {
		t.Fatal(err)
	}
	stored := string(n.Stored(testHasher))
	event, _ := json.Marshal(n.EventPayload(testHasher))
	for _, out := range []string{stored, string(event)} {
		for _, clear := range []string{"1234567890", "8901240180144139000", "310240184413000"} {
			if strings.Contains(out, clear) {
				t.Errorf("%s kept in clear: %s", clear, out)
			}
		}
		for _, want := range []string{`"msisdnHmac":"` + msisdn.HMAC + `"`, `"msisdnLast4":"7890"`,
			`"iccidHmac":"` + iccid.HMAC + `"`, `"iccidLast4":"9000"`} {
			if !strings.Contains(out, want) {
				t.Errorf("%s missing from %s", want, out)
			}
		}
	}

	// Without a hashing key only the last four digits survive: nothing to
	// match on is better than something reversible.
	unkeyed := string(n.Stored(nil))
	if strings.Contains(unkeyed, "1234567890") || strings.Contains(unkeyed, "Hmac") || !strings.Contains(unkeyed, `"msisdnLast4":"7890"`) {
		t.Errorf("unkeyed storage: %s", unkeyed)
	}

	// Every request type that names a subscriber, at any depth.
	for _, body := range []string{asyncPortInProgress, asyncPortOutValidation, asyncSMSReply,
		`{"requestType":"UsageNotification","subscriberInfo":{"msisdn":"2065550100","iccid":"8901240180000000001"}}`,
		`{"requestType":"DeviceSwapNotification","msisdn":"2065550100","iccid":"8901240180000000001","imei":"490154203237518"}`} {
		n, err := ParseNotification([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		out := string(n.Stored(testHasher))
		for _, clear := range []string{"9296787000", "9098964000", "4158089000", "2065550100", "8901240180143580000", "8901240187144820000", "8901240180000000001"} {
			if strings.Contains(out, clear) {
				t.Errorf("%s: %s kept in clear: %s", n.RequestType, clear, out)
			}
		}
	}
}
