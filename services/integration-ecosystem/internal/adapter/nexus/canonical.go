package nexus

import (
	"fmt"
	"strings"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

// Canonical errors from a registry classification (ZN-INT-IDD-001 §8).
//
// What a Nexus result code MEANS is not decided here. It is decided once, by the
// invocation gateway, against the connector's own result-code registry
// (integration.provider_result_codes) — data imported from MVNOC's and T-Mobile's
// documents and correctable without a deploy. This file only translates that
// classification into the canonical error taxonomy.
//
// It replaces the hard-coded one-code table this adapter used to carry. Two
// classifiers for the same answer is how a ledger row comes to say "rejected"
// while the canonical response says "success", so the old one is gone rather
// than kept as a fallback.

// canonicalError turns a non-success classification into a canonical error, or
// returns nil when the answer is one the operation may be read from.
//
// op matters because the same class means different things depending on whether
// the operation can have an effect. An unclassifiable answer on a read is an
// adapter gap; on a write it means we do not know whether a subscriber's service
// just changed — OUTCOME_UNKNOWN, never retried automatically (INT-API-016).
func canonicalError(op pc.Operation, in resultcode.Interpretation) *pc.Error {
	write := pc.MutatesProvisioningState(op)
	code, msg := in.Code, in.Message

	switch in.Class {
	case resultcode.ClassSuccess:
		return nil

	case resultcode.ClassPending:
		if write {
			// Accepted, not applied: a result, reported unconfirmed.
			return nil
		}
		// A read has nothing to be pending about. Until MVNOC says what INPROGRESS
		// means on a lookup, the answer is not one we can read a state from.
		return pc.NewError(pc.ErrCodeUnmapped,
			fmt.Sprintf("nexus answered %s as pending, which has no defined meaning for a read", op), code, msg)

	case resultcode.ClassBusinessRejection:
		if code == "" && !write {
			// A bare HTTP 4xx (404, 400, …) with no result code. resultcode.Interpret
			// files it as BUSINESS_REJECTION — "refused before business logic saw
			// it" — because a registry row always carries a code and nothing else
			// applies. That is not evidence the provider refused on the merits:
			// Nexus has never been observed answering a read this way, and a bare
			// 404 is as likely a wrong path_template (cf. the doubled-path issue) as
			// a missing subscriber. Neither DECLINED nor RESOURCE_NOT_FOUND is
			// supported by the provider contract, so a read reports it as unmapped:
			// loud, not retryable, and visible as an adapter gap. Unresolved
			// provider-contract dependency: ZN-INT-IDD-001 §8 / §13.
			return pc.NewError(pc.ErrCodeUnmapped,
				fmt.Sprintf("nexus answered %s with an HTTP-level refusal carrying no result code; its meaning is not defined by the provider contract", op),
				code, msg)
		}
		return pc.NewError(pc.ErrCodeDeclined, fmt.Sprintf("nexus refused %s", op), code, msg)

	case resultcode.ClassNotFound:
		return pc.NewError(pc.ErrCodeNotFound, fmt.Sprintf("nexus has no such resource for %s", op), code, msg)

	case resultcode.ClassRateLimited:
		return pc.NewError(pc.ErrCodeRateLimited, fmt.Sprintf("nexus throttled %s", op), code, msg)

	case resultcode.ClassAuthFailure:
		return pc.NewError(pc.ErrCodeAuthentication,
			fmt.Sprintf("nexus rejected our credential on %s", op), code, msg)

	case resultcode.ClassTransient, resultcode.ClassProviderFault, resultcode.ClassInProgressConflict:
		if write {
			return pc.NewError(pc.ErrCodeOutcomeUnknown,
				fmt.Sprintf("nexus did not complete %s and the effect is unknown; query provider state before retrying or compensating", op),
				code, msg)
		}
		return pc.NewError(pc.ErrCodeProviderUnavailable, fmt.Sprintf("nexus was unavailable for %s", op), code, msg)

	default:
		// UNMAPPED, or a class added to the registry after this was written.
		if write {
			return pc.NewError(pc.ErrCodeOutcomeUnknown,
				fmt.Sprintf("nexus answered %s with an unclassified result %q; the effect is unknown, so query provider state rather than retrying", op, code),
				code, msg)
		}
		return pc.NewError(pc.ErrCodeUnmapped,
			fmt.Sprintf("nexus answered %s with result %q, which the connector's result-code registry does not classify; add it to the registry", op, code), // ZN-INT-IDD-001 §8
			code, msg)
	}
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
