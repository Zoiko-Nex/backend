package btwholesale

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// The API 8 sample shape, with placeholder identifiers.
const sampleNotification = `{
  "event": {
    "productOrder": {
      "externalId": "ZN-ORDER-1",
      "id": "BT-ORD-1",
      "errorMessage": [
        {"message": "Order has been refused for Zelda Quixote.", "reason": "Pending order for zelda.quixote@example.invalid", "subCode": "400-02"}
      ],
      "productOrderItem": [{"id": "100", "productOffering": {"id": "OFFER-MAIN"}, "@type": "BTProductOrderItem"}],
      "relatedParty": [{"id": "CUG-TEST", "role": "BtCug", "@type": "BTRelatedParty", "@referredType": "Customer"}],
      "@type": "BTProductOrder"
    }
  },
  "eventType": "ProductOrderStateChangeEvent",
  "eventTime": "2024-12-02T07:01:39.477Z",
  "eventId": "evt-0001"
}`

func TestParseNotificationReadsTheDocumentedShape(t *testing.T) {
	n, err := ParseNotification([]byte(sampleNotification))
	if err != nil {
		t.Fatal(err)
	}
	if n.EventID != "evt-0001" || n.EventType != EventOrderStateChange || !n.Known {
		t.Errorf("event = %+v", n)
	}
	if !n.EventTime.Equal(time.Date(2024, 12, 2, 7, 1, 39, 477e6, time.UTC)) {
		t.Errorf("event time = %v", n.EventTime)
	}
	if n.OrderReference != "ZN-ORDER-1" || n.ProviderOrderReference != "BT-ORD-1" {
		t.Errorf("order refs = %q %q", n.OrderReference, n.ProviderOrderReference)
	}
	if len(n.ErrorSubCodes) != 1 || n.ErrorSubCodes[0] != "400-02" {
		t.Errorf("subcodes = %v", n.ErrorSubCodes)
	}
	// The sample carries no state, so none is inferred from the event type or
	// from the error.
	if n.State != pc.OrderUnknown {
		t.Errorf("state = %s", n.State)
	}
}

func TestNotificationDropsBTProse(t *testing.T) {
	n, err := ParseNotification([]byte(sampleNotification))
	if err != nil {
		t.Fatal(err)
	}
	blob, _ := json.Marshal(n)
	if piiPattern.Match(blob) {
		t.Errorf("parsed notification kept prose: %s", blob)
	}
}

func TestNotificationStates(t *testing.T) {
	cases := map[string]pc.OrderState{"acknowledged": pc.OrderAcknowledged, "Acknowledged": pc.OrderAcknowledged,
		"completed": pc.OrderUnknown, "rejected": pc.OrderUnknown, "": pc.OrderUnknown}
	for state, want := range cases {
		body := `{"eventId":"e","eventType":"ProductOrderCreationNotification","event":{"productOrder":{"id":"BT-1","state":"` + state + `"}}}`
		n, err := ParseNotification([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if n.State != want || !n.Known {
			t.Errorf("state %q = %s known=%v", state, n.State, n.Known)
		}
	}
}

func TestUnknownEventTypesAreParsedButFlagged(t *testing.T) {
	n, err := ParseNotification([]byte(`{"eventId":"e","eventType":"SomethingNew","event":{"productOrder":{"externalId":"ZN-1"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if n.Known {
		t.Error("an event type the document does not name must not be Known")
	}
}

func TestMalformedNotificationsAreRefused(t *testing.T) {
	cases := map[string]error{
		``:            ErrNotificationMalformed,
		`[]`:          ErrNotificationMalformed,
		`{"eventId":`: ErrNotificationMalformed,
		`{"eventType":"ProductOrderStateChangeEvent","event":{"productOrder":{"id":"x"}}}`: ErrNotificationIncomplete,
		`{"eventId":"e","event":{"productOrder":{"id":"x"}}}`:                              ErrNotificationIncomplete,
		`{"eventId":"e","eventType":"ProductOrderStateChangeEvent","event":{}}`:            ErrNotificationIncomplete,
		`{"eventId":"e","eventType":"ProductOrderStateChangeEvent"}`:                       ErrNotificationIncomplete,
	}
	for body, want := range cases {
		if _, err := ParseNotification([]byte(body)); !errors.Is(err, want) {
			t.Errorf("%q: %v, want %v", body, err, want)
		}
	}
}
