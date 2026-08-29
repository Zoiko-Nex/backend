package postgres

import (
	"strings"
	"testing"
)

// TestEveryEmittedEventTypeHasACanonicalName is the regression test for the
// default branch.
//
// mapEventName was a switch whose default returned
// "integration.unknown.event.v1", so an unlisted event type was published under
// a name no consumer subscribes to and nothing anywhere said so. Fifteen types
// were reaching it: the entire onboarding and certification flow, the credential
// lifecycle, the capability matrix, webhook subscription management, and both
// failure events.
//
// The list below is every event type the service emits. Adding an emitter
// without adding its name here fails this test rather than shipping an
// unaddressable event.
func TestEveryEmittedEventTypeHasACanonicalName(t *testing.T) {
	emitted := []string{
		// Connector lifecycle (§11)
		"ConnectorRegistered",
		"ConnectorContracted",
		"ConnectorSandboxOpened",
		"ConnectorCertified",
		"ConnectorActivated",
		"ConnectorSuspended",
		"ConnectorDecommissioning",
		"ConnectorArchived",
		"ConnectorRetired",
		// Governed activation (§10)
		"ConnectorActivationRequested",
		"ConnectorQualificationRecorded",
		"ConnectorActivationApprovalRecorded",
		// Credentials
		"ConnectorCredentialSubmitted",
		"ConnectorCredentialRevoked",
		"ConnectorCredentialCompromised",
		// Capability matrix
		"ConnectorOperationRegistered",
		"ConnectorOperationCertified",
		"ConnectorOperationRevoked",
		// Invocation and delivery
		"ConnectorInvocationFailed",
		"WebhookDeliveryFailed",
		// Outbound webhook subscriptions
		"WebhookSubscriptionRegistered",
		"WebhookSubscriptionSecretRotated",
		"WebhookSubscriptionPaused",
		"WebhookSubscriptionResumed",
		// DLQ
		"DLQRecordEnqueued",
		"DLQRecordReprocessed",
		"DLQRecordWrittenOff",
	}

	for _, eventType := range emitted {
		name, known := mapEventName(eventType)
		if !known {
			t.Errorf("%s has no canonical event name, so it would have been published as integration.unknown.event.v1", eventType)
			continue
		}
		if !canonicalEventName.MatchString(name) {
			t.Errorf("%s maps to %q, which is not domain.entity.action.vN", eventType, name)
		}
		if !strings.HasPrefix(name, "integration.") {
			t.Errorf("%s maps to %q, which this domain does not own", eventType, name)
		}
	}
}

// TestUnmappedEventTypeIsReported: an event nobody can address must be a failure
// at write time, not a message published under a name no one reads. The outbox
// write shares a transaction with the state change, so this rolls that back too
// — which is right, per INT-EVT-004.
func TestUnmappedEventTypeIsReported(t *testing.T) {
	for _, eventType := range []string{"SomethingNobodyMapped", "", "Connector Activated", "ConnectorActivatedd"} {
		if _, known := mapEventName(eventType); known {
			t.Errorf("%q was accepted as a known event type", eventType)
		}
	}
}

// TestAlreadyCanonicalNamesPassThrough: newer call sites construct the name
// directly, and the DLQ carries failed events belonging to other domains, which
// this service has no business renaming.
func TestAlreadyCanonicalNamesPassThrough(t *testing.T) {
	for _, name := range []string{
		"integration.webhook.received.v1",
		"payment.capture.failed.v1",
		"billing.invoice.generated.v1",
		"integration.connector.operation_registered.v2",
	} {
		got, known := mapEventName(name)
		if !known {
			t.Errorf("%q was refused despite being a canonical name", name)
			continue
		}
		if got != name {
			t.Errorf("%q was rewritten to %q", name, got)
		}
	}
}

func TestNearlyCanonicalNamesAreNotPassedThrough(t *testing.T) {
	for _, name := range []string{
		"integration.webhook.received",    // no version
		"Integration.Webhook.Received.v1", // not lower case
		"integration.v1",                  // no action segment
		"integration.webhook.received.v",  // no version number
	} {
		if _, known := mapEventName(name); known {
			t.Errorf("%q passed through as canonical", name)
		}
	}
}

// TestEventVersionMatchesTheName keeps the envelope's event_version from
// disagreeing with the version encoded in its own event_name.
func TestEventVersionMatchesTheName(t *testing.T) {
	cases := map[string]string{
		"integration.connector.registered.v1": "v1",
		"integration.webhook.received.v2":     "v2",
		"integration.dlq.record.enqueued.v11": "v11",
		"no-version-here":                     "v1",
	}
	for name, want := range cases {
		if got := eventVersionFrom(name); got != want {
			t.Errorf("%s: want %s, got %s", name, want, got)
		}
	}
}
