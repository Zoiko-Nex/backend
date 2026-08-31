package nexus

import (
	"fmt"
	"strings"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Result-code classification (ZN-INT-IDD-001 §8).
//
// Nexus returns business outcomes with HTTP 200. "105 — subscriber is not valid"
// arrives as a success status carrying a failure. So a 200 is not success, and
// classifying on the status code is the single most likely way to build this
// integration wrongly and have it look correct in every test that only checks
// for 200.
//
// Everything below therefore classifies on the result code, and the HTTP status
// is used only for the cases where the request never reached business logic at
// all — 401, 429, 5xx.

// ─── What is actually known ──────────────────────────────────────────────────
//
// This table is small on purpose. It holds the codes whose meaning has been
// verified, and nothing else.
//
// GET /result_code/all_result_code_examples returns the provider's full
// taxonomy, and populating this from it is a blocking item for certification
// gate G1. Until then, an unrecognised code classifies as UNMAPPED — visible,
// non-retryable, and loud — rather than being folded into whichever class
// happened to be the default. A default is how a decline becomes a retry and a
// retry becomes a duplicate activation.

// resultClass is how a code is treated. It is not the provider's vocabulary; it
// is the decision the platform makes about one.
type resultClass int

const (
	classUnknown resultClass = iota
	classSuccess
	// classBusinessRejection is deterministic: the provider understood and
	// refused. Retrying repeats the same answer (INT-API-017).
	classBusinessRejection
	// classNotFound — the referenced subscriber, SIM or device does not exist.
	classNotFound
	// classPending — accepted but not applied. Not a failure, and not a success
	// the caller may bill against.
	classPending
	// classTransient — provider-side and worth retrying.
	classTransient
)

// knownResultCode is one verified code.
type knownResultCode struct {
	class   resultClass
	meaning string
}

// resultCodes holds only verified codes.
//
// 105 is the one observed in testing: /subscriber/information answered "105 —
// subscriber is not valid" for a placeholder MSISDN. That is a business
// rejection — the request was understood and the subscriber genuinely was not
// valid — and it is the only code this integration has seen with its own eyes.
var resultCodes = map[string]knownResultCode{
	"105": {classBusinessRejection, "subscriber is not valid"},
}

// Classification is the outcome of reading a Nexus response.
type Classification struct {
	Class resultClass
	// Code and Message are the provider's own, carried for diagnostics and
	// support. Never for a core domain to branch on (INT-ARC-002).
	Code    string
	Message string
}

// Succeeded reports whether the operation took effect.
func (c Classification) Succeeded() bool { return c.Class == classSuccess }

// Pending reports whether the operation was accepted but not yet applied.
func (c Classification) Pending() bool { return c.Class == classPending }

// ClassifyResult decides what a Nexus response means.
//
// httpStatus handles the cases that never reached business logic. resultCode and
// message are whatever the body carried, empty if it carried none.
//
// The one documented assumption in this integration: **a 2xx response carrying
// no result code at all is treated as success.** Many APIs include a code only
// when something went wrong, and the observed 105 response is consistent with
// that. It is an assumption rather than a fact, it is flagged in
// ZN-INT-IDD-001 §8, and it is deliberately the *only* thing guessed here —
// the alternative was inventing a set of success codes, which would have been a
// guess wearing the costume of a specification.
func ClassifyResult(httpStatus int, resultCode, message string) Classification {
	resultCode = strings.TrimSpace(resultCode)

	// Transport and gateway outcomes first. These are not business answers, and
	// a body accompanying them cannot be trusted to be one.
	switch {
	case httpStatus == 401 || httpStatus == 403:
		return Classification{classUnknown, resultCode, message}
	case httpStatus == 404:
		return Classification{classNotFound, resultCode, message}
	case httpStatus == 429:
		return Classification{classTransient, resultCode, message}
	case httpStatus >= 500:
		return Classification{classTransient, resultCode, message}
	case httpStatus >= 400:
		// A 4xx that is not one of the above: the request was malformed in a way
		// business logic never saw.
		return Classification{classBusinessRejection, resultCode, message}
	}

	if resultCode == "" {
		return Classification{classSuccess, "", message}
	}
	if known, ok := resultCodes[resultCode]; ok {
		return Classification{known.class, resultCode, firstNonEmptyString(message, known.meaning)}
	}
	return Classification{classUnknown, resultCode, message}
}

// ToCanonicalError turns a non-success classification into a canonical error.
//
// op matters because the same classification means different things depending on
// whether the operation had an effect. An unrecognised code on a read is an
// adapter gap; an unrecognised code on a write means we do not know whether a
// subscriber's service just changed, which is OUTCOME_UNKNOWN and must never be
// retried automatically (INT-API-016).
func ToCanonicalError(op pc.Operation, httpStatus int, c Classification) *pc.Error {
	provider := c.Code
	message := c.Message

	switch c.Class {
	case classSuccess, classPending:
		return nil

	case classBusinessRejection:
		return pc.NewError(pc.ErrCodeDeclined,
			fmt.Sprintf("nexus refused %s", op), provider, message)

	case classNotFound:
		return pc.NewError(pc.ErrCodeNotFound,
			fmt.Sprintf("nexus has no such resource for %s", op), provider, message)

	case classTransient:
		if httpStatus == 429 {
			return pc.NewError(pc.ErrCodeRateLimited,
				fmt.Sprintf("nexus throttled %s", op), provider, message)
		}
		if pc.MutatesProvisioningState(op) {
			// The critical case. A 5xx on a write means the request was
			// transmitted and its acceptance is unknown — the provider may have
			// applied it before failing to answer. Reporting this as merely
			// "unavailable" would invite a retry, and a retried activation
			// allocates a second number.
			return pc.NewError(pc.ErrCodeOutcomeUnknown,
				fmt.Sprintf("nexus did not answer %s and the effect is unknown; query provider state before retrying or compensating", op),
				provider, message)
		}
		return pc.NewError(pc.ErrCodeProviderUnavailable,
			fmt.Sprintf("nexus was unavailable for %s", op), provider, message)

	default:
		// Unknown: either an unauthenticated response, or a result code absent
		// from the verified table.
		if httpStatus == 401 || httpStatus == 403 {
			return pc.NewError(pc.ErrCodeAuthentication,
				fmt.Sprintf("nexus rejected our credential on %s", op), provider, message)
		}
		if pc.MutatesProvisioningState(op) {
			return pc.NewError(pc.ErrCodeOutcomeUnknown,
				fmt.Sprintf("nexus answered %s with unclassified result code %q; the effect is unknown, so query provider state rather than retrying", op, provider),
				provider, message)
		}
		return pc.NewError(pc.ErrCodeUnmapped,
			fmt.Sprintf("nexus answered %s with result code %q, which is not in the verified taxonomy (ZN-INT-IDD-001 §8)", op, provider),
			provider, message)
	}
}

// KnownResultCodes lists the verified codes, for the operations console and for
// a certification report that needs to state how much of the taxonomy is
// actually covered.
func KnownResultCodes() map[string]string {
	out := make(map[string]string, len(resultCodes))
	for code, known := range resultCodes {
		out[code] = known.meaning
	}
	return out
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
