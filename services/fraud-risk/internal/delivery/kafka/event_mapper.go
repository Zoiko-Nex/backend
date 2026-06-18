package kafka

import (
	"zoikonex/fraud-risk/internal/domain/fraudcase"
)

// ─── Event Mapping ────────────────────────────────────────────────────────
// Maps cross-domain event names to internal fraud case types.

// eventToCaseType defines which FraudCase category to use when a signal
// comes in from a specific cross-domain event.
var eventToCaseType = map[string]string{
	"usage.record.normalised.v1":    "USAGE_ABUSE",
	"provisioning.sim.activated.v1": "SIM_SWAP_FRAUD",
	"payment.capture.succeeded.v1":  "PAYMENT_FRAUD",
	"customer.account.suspended.v1": "ACCOUNT_TAKEOVER",
	"kyc.case.rejected.v1":          "IDENTITY_FRAUD",
}

// GetCaseTypeForEvent returns the appropriate FraudCase type for a given Kafka event.
// Returns "INTERNAL" if no mapping is found.
func GetCaseTypeForEvent(eventName string) string {
	if ct, ok := eventToCaseType[eventName]; ok {
		return ct
	}
	return "INTERNAL"
}

// GetDefaultPriority returns the initial priority for a case type.
func GetDefaultPriority(caseType string) string {
	switch caseType {
	case "SIM_SWAP_FRAUD", "ACCOUNT_TAKEOVER":
		return fraudcase.PriorityP1
	case "PAYMENT_FRAUD", "IDENTITY_FRAUD":
		return fraudcase.PriorityP2
	default:
		return fraudcase.PriorityP3
	}
}
