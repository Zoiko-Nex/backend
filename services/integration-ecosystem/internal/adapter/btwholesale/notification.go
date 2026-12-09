package btwholesale

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"time"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// BT order notifications (handover document, API 8).
//
// BT calls the subscriber's webhook with order state changes. This file only
// reads the payload. It is not wired to any inbound route: BT's webhook
// registration, the authentication it applies to calls it makes to us, and
// its source addresses are not confirmed, and an unauthenticated route that
// moves order state is worse than no route. The existing Nexus callback
// endpoint is a different receiver and is unaffected.
//
// The document's API 8 entry shows the request BT sends, with the headers
// Authorization (Bearer), APIGW-Tracking-Header and apigw-client-id. It does
// not say what those are checked against on our side, so no verification is
// implemented or implied here.
//
// What is kept: identifiers, the event type and time, the order state where
// it is one the document shows, and error subCodes. BT's error message and
// reason text are dropped: they are prose about an end-customer account, and
// nothing here is designed to store prose safely.

// Event types the document names.
const (
	EventOrderStateChange = "ProductOrderStateChangeEvent"
	EventOrderCreation    = "ProductOrderCreationNotification"
)

// Notification is a parsed BT order notification.
type Notification struct {
	EventID   string    `json:"event_id"`
	EventType string    `json:"event_type"`
	EventTime time.Time `json:"event_time"`
	// OrderReference is productOrder.externalId: the order_reference ZoikoNex
	// sent on submission, which is how a notification is matched to an order.
	OrderReference string `json:"order_reference,omitempty"`
	// ProviderOrderReference is productOrder.id, BT's order id.
	ProviderOrderReference string `json:"provider_order_reference,omitempty"`
	// State is the canonical order state. ACKNOWLEDGED only when BT says
	// "acknowledged"; any other value, or none, is UNKNOWN. The document's
	// state-change sample carries no state at all, so a change is not
	// interpreted from the event type.
	State pc.OrderState `json:"state"`
	// ErrorSubCodes are errorMessage[].subCode values, e.g. "400-02".
	ErrorSubCodes []string `json:"error_sub_codes,omitempty"`
	// Known is false for an event type the document does not name. It is
	// still parsed; what to do with it is the receiver's decision.
	Known bool `json:"known"`
}

var (
	ErrNotificationMalformed  = errors.New("bt notification is not a JSON object")
	ErrNotificationIncomplete = errors.New("bt notification lacks eventId, eventType or an order identifier")
)

type btNotification struct {
	EventID   string `json:"eventId"`
	EventType string `json:"eventType"`
	EventTime string `json:"eventTime"`
	Event     *struct {
		ProductOrder *struct {
			ID           string `json:"id"`
			ExternalID   string `json:"externalId"`
			State        string `json:"state"`
			ErrorMessage []struct {
				SubCode json.RawMessage `json:"subCode"`
			} `json:"errorMessage"`
		} `json:"productOrder"`
	} `json:"event"`
}

// ParseNotification reads one BT order notification.
func ParseNotification(body []byte) (*Notification, error) {
	trimmed := bytes.TrimSpace(body)
	var raw btNotification
	if len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(trimmed, &raw) != nil {
		return nil, ErrNotificationMalformed
	}
	n := &Notification{
		EventID:   strings.TrimSpace(raw.EventID),
		EventType: strings.TrimSpace(raw.EventType),
		State:     pc.OrderUnknown,
	}
	if raw.Event != nil && raw.Event.ProductOrder != nil {
		po := raw.Event.ProductOrder
		n.OrderReference = strings.TrimSpace(po.ExternalID)
		n.ProviderOrderReference = strings.TrimSpace(po.ID)
		if strings.EqualFold(strings.TrimSpace(po.State), "acknowledged") {
			n.State = pc.OrderAcknowledged
		}
		for _, e := range po.ErrorMessage {
			if code := tokenAt(map[string]json.RawMessage{"subCode": e.SubCode}, "subCode"); code != "" {
				n.ErrorSubCodes = append(n.ErrorSubCodes, code)
			}
		}
	}
	if n.EventID == "" || n.EventType == "" || (n.OrderReference == "" && n.ProviderOrderReference == "") {
		return nil, ErrNotificationIncomplete
	}
	if t, ok := parseTime(raw.EventTime); ok {
		n.EventTime = t
	}
	n.Known = n.EventType == EventOrderStateChange || n.EventType == EventOrderCreation
	return n, nil
}
