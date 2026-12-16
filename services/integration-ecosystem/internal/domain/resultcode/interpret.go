package resultcode

import (
	"strings"
)

// Invocation ledger outcomes this package can produce. They mirror the
// connector_invocations.outcome CHECK constraint (migration 000023).
const (
	OutcomeSuccess          = "SUCCESS"
	OutcomePending          = "PENDING"
	OutcomeProviderRejected = "PROVIDER_REJECTED"
	OutcomeProviderError    = "PROVIDER_ERROR"
	OutcomeOutcomeUnknown   = "OUTCOME_UNKNOWN"
)

// Result is one result the provider reported. A response may carry several:
// T-Mobile attaches warnings alongside the outcome of the request itself.
type Result struct {
	Code    string
	Message string
	// Pending is the adapter's reading of the provider's own status field — for
	// Nexus, "100" with status INPROGRESS. A success code that is still pending
	// has not taken effect, and billing must not act on it.
	Pending bool
	// AwaitingResolution is the provider saying the request is held, not
	// finished — for Nexus, status "ResolutionRequired" on a port. The refusal
	// it carries is not final: the same request can still complete.
	AwaitingResolution bool
}

// Lookup finds the registry rows for a code. Returning an error makes the
// answer unclassifiable, which is handled exactly like an unmapped code.
type Lookup func(code string) ([]Entry, error)

// Interpretation is what a provider answer means for the platform.
type Interpretation struct {
	// Outcome is the invocation ledger outcome.
	Outcome string `json:"outcome"`
	Class   Class  `json:"outcome_class"`
	// Code and Message are the provider's, for diagnostics and support. A core
	// domain must never branch on them (INT-ARC-002).
	Code               string   `json:"provider_code,omitempty"`
	Message            string   `json:"provider_message,omitempty"`
	ActionToFix        string   `json:"action_to_fix,omitempty"`
	RequiresEscalation bool     `json:"requires_escalation"`
	WarningCodes       []string `json:"warning_codes,omitempty"`
	// Retryable reports whether the platform may repeat the call automatically.
	// Only ever true for a read: Nexus confirmed (2026-10-21) that
	// partnerTransactionId is not deduplicated, so a repeated write is a second
	// write.
	Retryable bool `json:"retryable"`
}

// Succeeded reports whether the effect is known to have been applied.
func (i Interpretation) Succeeded() bool { return i.Outcome == OutcomeSuccess }

// precedence orders classes from least to most severe. When a response carries
// several results the most severe decides the outcome, so a warning can never
// mask a refusal.
var precedence = map[Class]int{
	ClassSuccess:            0,
	ClassPending:            1,
	ClassBusinessRejection:  2,
	ClassNotFound:           3,
	ClassInProgressConflict: 4,
	ClassRateLimited:        5,
	ClassTransient:          6,
	ClassProviderFault:      7,
	ClassAuthFailure:        8,
	ClassUnmapped:           9,
}

// Interpret decides what a provider answer means.
//
// httpStatus covers outcomes that never reached business logic. mutates says
// whether the operation changes provider state: the same uncertainty means
// "adapter gap" on a read and "we do not know whether a subscriber's service
// just changed" on a write.
//
// A 2xx carrying no result at all is treated as success. That is the one
// assumption here and it is recorded in ZN-INT-IDD-001 §8; every Nexus sample
// seen so far carries a result, so it should rarely apply.
func Interpret(httpStatus int, results []Result, mutates bool, lookup Lookup) Interpretation {
	switch {
	case httpStatus == 401 || httpStatus == 403:
		return finish(Interpretation{Class: ClassAuthFailure}, mutates)
	case httpStatus == 429:
		return finish(Interpretation{Class: ClassRateLimited}, mutates)
	case httpStatus >= 500:
		return finish(Interpretation{Class: ClassTransient}, mutates)
	}

	if len(results) == 0 {
		if httpStatus >= 400 {
			// A 4xx with nothing we can classify: the request was refused before
			// business logic saw it.
			return finish(Interpretation{Class: ClassBusinessRejection}, mutates)
		}
		return finish(Interpretation{Class: ClassSuccess}, mutates)
	}

	worst := Interpretation{Class: ClassSuccess}
	worstRank := -1
	var warnings []string

	for _, r := range results {
		code := strings.TrimSpace(r.Code)
		cls, entry := classifyOne(code, r, lookup)

		if entry != nil && entry.Severity == SeverityWarning {
			warnings = append(warnings, code)
		}

		rank := precedence[cls]
		if rank > worstRank {
			worstRank = rank
			worst = Interpretation{Class: cls, Code: code, Message: strings.TrimSpace(r.Message)}
			if entry != nil {
				if worst.Message == "" {
					worst.Message = entry.Message
				}
				worst.ActionToFix = entry.ActionToFix
				worst.RequiresEscalation = entry.RequiresEscalation
			}
		}
	}
	worst.WarningCodes = warnings
	if httpStatus >= 400 && (worst.Class == ClassSuccess || worst.Class == ClassPending) {
		// An error status with a success code contradicts itself. Never success.
		worst.Class = ClassUnmapped
	}
	return finish(worst, mutates)
}

func classifyOne(code string, r Result, lookup Lookup) (Class, *Entry) {
	if code == "" {
		// A result element without a code says nothing we can act on.
		return ClassUnmapped, nil
	}
	if lookup == nil {
		return ClassUnmapped, nil
	}
	rows, err := lookup(code)
	if err != nil {
		return ClassUnmapped, nil
	}
	entry := Select(rows, r.Message)
	if entry == nil {
		return ClassUnmapped, nil
	}
	cls := entry.Class
	if cls == ClassSuccess && r.Pending {
		cls = ClassPending
	}
	return cls, entry
}

// finish derives the ledger outcome and retryability from the class.
func finish(i Interpretation, mutates bool) Interpretation {
	switch i.Class {
	case ClassSuccess:
		i.Outcome = OutcomeSuccess
	case ClassPending:
		i.Outcome = OutcomePending
	case ClassBusinessRejection, ClassNotFound, ClassInProgressConflict, ClassRateLimited:
		// The provider refused: the effect was not applied, whatever the call was.
		i.Outcome = OutcomeProviderRejected
	case ClassAuthFailure:
		i.Outcome = OutcomeProviderRejected
	case ClassTransient, ClassProviderFault, ClassUnmapped:
		// On a write these are the dangerous ones. A timeout, an internal fault or
		// a code we cannot read may sit on top of an applied change; reporting it
		// as a plain error invites a retry, and a retried activation allocates a
		// second number (INT-API-016).
		if mutates {
			i.Outcome = OutcomeOutcomeUnknown
		} else {
			i.Outcome = OutcomeProviderError
		}
	default:
		i.Outcome = OutcomeProviderError
	}

	if !mutates {
		switch i.Class {
		case ClassTransient, ClassRateLimited, ClassInProgressConflict:
			i.Retryable = true
		}
	}
	return i
}
