package transatel

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Transatel events, run against the examples in the public events spec
// (testdata/spec/event_*.json).

func signed(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestVerify(t *testing.T) {
	body := specBody(t, "event_subscriber_activated.json")
	p := CallbackParser{}
	if err := p.Verify("s3cret", signed("s3cret", body), body); err != nil {
		t.Fatalf("a correct signature was refused: %v", err)
	}
	if err := p.Verify("s3cret", strings.ToUpper(signed("s3cret", body)[7:]), body); err == nil {
		t.Error("a signature without the sha256= prefix must be refused")
	}
	if err := p.Verify("s3cret", "sha256="+strings.ToUpper(signed("s3cret", body)[7:]), body); err != nil {
		t.Errorf("upper-case hex is the same signature: %v", err)
	}
	for name, sig := range map[string]string{"empty": "", "wrong key": signed("other", body), "garbage": "sha256=zz"} {
		if err := p.Verify("s3cret", sig, body); err == nil {
			t.Errorf("%s signature accepted", name)
		}
	}
}

func TestParseActivatedEvent(t *testing.T) {
	got, err := CallbackParser{}.Parse(specBody(t, "event_subscriber_activated.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !got.Known || got.EventName != "integration.transatel.subscriber_activated.received.v1" {
		t.Errorf("known=%v name=%s", got.Known, got.EventName)
	}
	if got.RequestType != "CONNECTIVITY-MANAGEMENT/SUBSCRIBER/ACTIVATED" ||
		got.ProviderTransactionID != "139311f7-63c0-4f51-adeb-3c5e36a5e746" ||
		got.BatchID != "627e77fc-7694-4188-8f19-13ca3dbf8f51" {
		t.Errorf("got %+v", got)
	}
	stored := string(got.Stored)
	for _, leaked := range []string{"33601234567", "8933220000123456789", "208220123456789", "device_001"} {
		if strings.Contains(stored, leaked) {
			t.Errorf("stored body carries %q: %s", leaked, stored)
		}
	}
	var m map[string]any
	_ = json.Unmarshal(got.Stored, &m)
	if m["msisdnLast4"] != "4567" || m["simSerialLast4"] != "6789" || m["status"] != "Active" {
		t.Errorf("stored %s", stored)
	}
	if _, ok := got.EventPayload["_omitted"]; ok {
		t.Error("the event payload must not carry the omitted-field bookkeeping")
	}
}

// A PAC or STAC moves a number; it is never kept.
func TestParsePortInDoesNotKeepTheAuthorisationCode(t *testing.T) {
	got, err := CallbackParser{}.Parse(specBody(t, "event_uk_port_in_done.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !got.Known || got.EventName != "integration.transatel.portability_uk_port_in_done.received.v1" {
		t.Errorf("known=%v name=%s", got.Known, got.EventName)
	}
	if strings.Contains(string(got.Stored), "ONE007628") {
		t.Fatalf("PAC stored: %s", got.Stored)
	}
	if !strings.Contains(string(got.Stored), "body.authorizationCode") {
		t.Errorf("the dropped field should be named in _omitted: %s", got.Stored)
	}
}

func TestParseUnknownAndInvalidEvents(t *testing.T) {
	got, err := CallbackParser{}.Parse([]byte(`{"header":{"eventId":"e1","eventType":"CONNECTIVITY-MANAGEMENT/PORTABILITY/FR/PORT_IN/DONE"},"body":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got.Known || got.EventName != "integration.transatel.unknown_event.received.v1" {
		t.Errorf("a French portability event on a UK account must read as unknown: %+v", got)
	}
	for name, body := range map[string]string{
		"not json":    `nope`,
		"no header":   `{"body":{}}`,
		"no event id": `{"header":{"eventType":"CONNECTIVITY-MANAGEMENT/SUBSCRIBER/ACTIVATED"}}`,
		"no type":     `{"header":{"eventId":"e1"}}`,
	} {
		if _, err := (CallbackParser{}).Parse([]byte(body)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

func TestAckIsEmpty204(t *testing.T) {
	status, body := CallbackParser{}.Ack(time.Now())
	if status != http.StatusNoContent || body != nil {
		t.Errorf("ack = %d %q", status, body)
	}
}
