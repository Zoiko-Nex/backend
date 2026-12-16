package callback_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"testing"

	"zoikonex/integration-ecosystem/internal/adapter/transatel"
	callbackUC "zoikonex/integration-ecosystem/internal/usecase/callback"
)

// Transatel events (#178) through the shared receiver: same endpoints, storage
// and publication as Nexus, with Transatel's signature and acknowledgement.

const transatelActivated = `{"header":{"eventId":"627e77fc-7694-4188-8f19-13ca3dbf8f51","eventType":"CONNECTIVITY-MANAGEMENT/SUBSCRIBER/ACTIVATED","eventDate":"2026-12-16T13:30:00Z"},
 "body":{"transactionId":"139311f7-63c0-4f51-adeb-3c5e36a5e746","msisdn":"447700900001","simSerial":"8944000000000000001","status":"Active","externalReference":"prov-1"}}`

func sign(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func newTransatelUnit(t *testing.T) *unitHarness {
	h := newUnit(t, nil)
	h.uc.WithProvider(transatel.ProviderName, transatel.CallbackParser{})
	return h
}

func (h *unitHarness) sendTransatel(e endpoint, signature, body string) callbackUC.Reply {
	return h.uc.Receive(context.Background(), callbackUC.Inbound{Provider: "transatel", EndpointID: e.id,
		Token: unitToken, Signature: signature, Source: mvnoc, Body: []byte(body)})
}

func TestUnitTransatelEventIsStoredPublishedAndAcknowledgedWith204(t *testing.T) {
	h := newTransatelUnit(t)
	e := h.addEndpoint(unitToken)

	for i := 0; i < 2; i++ {
		r := h.sendTransatel(e, sign(unitToken, transatelActivated), transatelActivated)
		if r.Status != http.StatusNoContent || len(r.Body) != 0 {
			t.Fatalf("delivery %d: %d %s, want an empty 204", i+1, r.Status, r.Body)
		}
	}
	if n := len(h.store.state.received); n != 1 {
		t.Fatalf("a redelivered event was stored again: %d rows", n)
	}
	if n := len(h.store.state.events); n != 1 || h.store.state.events[0].EventType != "integration.transatel.subscriber_activated.received.v1" {
		t.Fatalf("events = %+v", h.store.state.events)
	}
	rec := h.store.state.received[0]
	if rec.RequestType != "CONNECTIVITY-MANAGEMENT/SUBSCRIBER/ACTIVATED" || rec.ProviderTransactionID != "139311f7-63c0-4f51-adeb-3c5e36a5e746" {
		t.Errorf("stored %+v", rec)
	}
}

func TestUnitTransatelSignatureIsRequired(t *testing.T) {
	h := newTransatelUnit(t)
	e := h.addEndpoint(unitToken)
	for name, sig := range map[string]string{
		"missing":      "",
		"wrong secret": sign("another-secret", transatelActivated),
		"no prefix":    sign(unitToken, transatelActivated)[len("sha256="):],
		"other body":   sign(unitToken, transatelActivated+" "),
	} {
		t.Run(name, func(t *testing.T) {
			if r := h.sendTransatel(e, sig, transatelActivated); r.Status != http.StatusUnauthorized {
				t.Fatalf("status %d, want 401", r.Status)
			}
		})
	}
	if n := len(h.store.state.received); n != 0 {
		t.Fatalf("an unsigned event was stored: %d rows", n)
	}
}

// A wrong URL secret is refused before the signature is even read.
func TestUnitTransatelWrongTokenIsRefused(t *testing.T) {
	h := newTransatelUnit(t)
	e := h.addEndpoint(unitToken)
	r := h.uc.Receive(context.Background(), callbackUC.Inbound{Provider: "transatel", EndpointID: e.id,
		Token: "not-the-token", Signature: sign("not-the-token", transatelActivated), Source: mvnoc, Body: []byte(transatelActivated)})
	if r.Status != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", r.Status)
	}
}

func TestUnitUnknownProviderIsNotFound(t *testing.T) {
	h := newUnit(t, nil)
	e := h.addEndpoint(unitToken)
	r := h.uc.Receive(context.Background(), callbackUC.Inbound{Provider: "transatel", EndpointID: e.id,
		Token: unitToken, Source: mvnoc, Body: []byte(transatelActivated)})
	if r.Status != http.StatusNotFound {
		t.Fatalf("status %d, want 404 for a provider with no receiver", r.Status)
	}
}

// An ACTIVATED event completes the activation it answers, matched on
// Transatel's transactionId, and only within the endpoint's tenant.
func TestUnitTransatelEventCompletesItsInvocation(t *testing.T) {
	h := newTransatelUnit(t)
	e := h.addEndpoint(unitToken)
	other := h.addEndpoint("other-tenant-token")
	const txn = "139311f7-63c0-4f51-adeb-3c5e36a5e746"
	h.pending(e, txn)
	h.pending(other, txn)

	if r := h.sendTransatel(e, sign(unitToken, transatelActivated), transatelActivated); r.Status != http.StatusNoContent {
		t.Fatalf("status %d", r.Status)
	}
	if inv := h.invocation(e, txn); inv.outcome != "SUCCESS" || !inv.final {
		t.Fatalf("activation not completed: %+v", inv)
	}
	if inv := h.invocation(other, txn); inv.outcome != "" {
		t.Fatalf("another tenant's invocation was completed: %+v", inv)
	}
}
