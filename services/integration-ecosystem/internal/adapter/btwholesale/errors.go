package btwholesale

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

// Error answers, safely.
//
// A BT error body may echo what it was sent, and an order carries the site
// contact's name and email address. So nothing BT writes in prose is kept:
// not in the canonical error, the invocation ledger's error_summary, a DLQ
// failure_reason, a log line or an event. What is kept is the HTTP status and,
// where the body carries one, a short code token.
//
// The handover document shows BT's error vocabulary only once, in the order
// notification (errorMessage[].subCode, e.g. "400-02"). The synchronous error
// body is not documented. So a code is read from the TMF-style "code" field or
// a BT "subCode", and only if it looks like a code: up to 32 characters of
// letters, digits and . _ : -. Anything else is dropped. No code is invented,
// and none is given a meaning here.

var codeToken = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\-]{0,31}$`)

// safeCode returns a code token from an error body, or "".
func safeCode(body []byte) string {
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil {
		return ""
	}
	for _, key := range []string{"subCode", "code"} {
		if c := tokenAt(obj, key); c != "" {
			return c
		}
	}
	// errorMessage: [{subCode, ...}] as in the notification.
	var list []map[string]json.RawMessage
	if raw, ok := obj["errorMessage"]; ok && json.Unmarshal(raw, &list) == nil {
		for _, item := range list {
			if c := tokenAt(item, "subCode"); c != "" {
				return c
			}
		}
	}
	return ""
}

func tokenAt(obj map[string]json.RawMessage, key string) string {
	raw, ok := obj[key]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		var n json.Number
		if json.Unmarshal(raw, &n) != nil {
			return ""
		}
		s = n.String()
	}
	s = strings.TrimSpace(s)
	if !codeToken.MatchString(s) {
		return ""
	}
	return s
}

// effectful reports whether an operation must be treated as possibly having
// changed something at BT: every operation that is not auto-retry-safe. An
// operation this adapter does not know is effectful.
func effectful(op pc.Operation) bool {
	spec, ok := pc.BroadbandSpec(op)
	return !ok || !spec.AutoRetrySafe
}

// classOf classifies an HTTP status. BT's documented answers are HTTP-status
// REST, so there is no registry to consult.
func classOf(status int) resultcode.Class {
	switch {
	case status >= 200 && status < 300:
		return resultcode.ClassSuccess
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return resultcode.ClassAuthFailure
	case status == http.StatusTooManyRequests:
		return resultcode.ClassRateLimited
	case status == http.StatusRequestTimeout || status >= 500:
		return resultcode.ClassTransient
	case status == http.StatusNotFound:
		return resultcode.ClassNotFound
	case status >= 400:
		return resultcode.ClassBusinessRejection
	default:
		// 1xx or 3xx: not an answer this integration can read.
		return resultcode.ClassUnmapped
	}
}

// interpret is the ledger's reading of a BT answer. The message is fixed text
// naming the status; only the code token comes from the body.
func interpret(status int, body []byte, mutates bool) resultcode.Interpretation {
	i := resultcode.Interpretation{Class: classOf(status)}
	if i.Class != resultcode.ClassSuccess {
		i.Code = safeCode(body)
		i.Message = fmt.Sprintf("BT Wholesale answered HTTP %d", status)
	}
	switch i.Class {
	case resultcode.ClassSuccess:
		i.Outcome = resultcode.OutcomeSuccess
	case resultcode.ClassBusinessRejection, resultcode.ClassNotFound, resultcode.ClassRateLimited, resultcode.ClassAuthFailure:
		// Refused before it took effect, whatever the call was.
		i.Outcome = resultcode.OutcomeProviderRejected
	default:
		// A timeout, a fault or an unreadable answer may sit on top of an
		// applied write (INT-API-016).
		if mutates {
			i.Outcome = resultcode.OutcomeOutcomeUnknown
		} else {
			i.Outcome = resultcode.OutcomeProviderError
		}
	}
	if !mutates && (i.Class == resultcode.ClassTransient || i.Class == resultcode.ClassRateLimited) {
		i.Retryable = true
	}
	return i
}

// errorFor is the canonical error for a non-2xx answer. providerMessage is
// always empty: see the comment at the top of this file.
func errorFor(op pc.Operation, status int, body []byte) *pc.Error {
	code := safeCode(body)
	mutates := effectful(op)
	switch classOf(status) {
	case resultcode.ClassAuthFailure:
		return pc.NewError(pc.ErrCodeAuthentication,
			fmt.Sprintf("BT Wholesale rejected our credential on %s (HTTP %d)", op, status), code, "")
	case resultcode.ClassRateLimited:
		return pc.NewError(pc.ErrCodeRateLimited,
			fmt.Sprintf("BT Wholesale throttled %s (HTTP %d)", op, status), code, "")
	case resultcode.ClassNotFound:
		if code == "" {
			// A bare 404 is as likely a wrong registered path as a missing
			// resource, so it is reported as a gap, not as "not found".
			return pc.NewError(pc.ErrCodeUnmapped,
				fmt.Sprintf("BT Wholesale answered %s with a bare HTTP 404; check the registered path", op), "", "")
		}
		return pc.NewError(pc.ErrCodeNotFound,
			fmt.Sprintf("BT Wholesale found no such resource for %s (HTTP 404)", op), code, "")
	case resultcode.ClassBusinessRejection:
		if mutates {
			return pc.NewError(pc.ErrCodeDeclined,
				fmt.Sprintf("BT Wholesale refused %s (HTTP %d); nothing was applied", op, status), code, "")
		}
		return pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("BT Wholesale refused %s as invalid (HTTP %d)", op, status), code, "")
	default:
		if mutates {
			return pc.NewError(pc.ErrCodeOutcomeUnknown,
				fmt.Sprintf("BT Wholesale answered %s with HTTP %d; whether it took effect is unknown, so reconcile with BT before repeating it", op, status), code, "")
		}
		return pc.NewError(pc.ErrCodeProviderUnavailable,
			fmt.Sprintf("BT Wholesale was unavailable for %s (HTTP %d)", op, status), code, "")
	}
}
