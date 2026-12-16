package transatel

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

// Interpreter reads Transatel answers for the invocation gateway (direct
// invoke and the canonical gateway alike). Without it a 201 on a write would
// be recorded as SUCCESS, though Transatel has only accepted it.
type Interpreter struct{}

// NewInterpreter builds the interpreter.
func NewInterpreter() *Interpreter { return &Interpreter{} }

// PrepareBody sends the body unchanged: Transatel's transaction id comes back
// in the answer (ResponseTransactionID), not from our request.
func (*Interpreter) PrepareBody(_ string, body []byte) ([]byte, string, error) {
	return body, "", nil
}

// Mutates reports whether a registered operation writes. Anything not exactly
// in the catalogue is a write: never retried.
func (*Interpreter) Mutates(op *capability.Operation) bool {
	if e, ok := lookup(op.OperationName, op.HTTPMethod, op.PathTemplate); ok {
		return e.Mutates
	}
	return true
}

// UATCatalogueWrite reports whether a write configures the account rather
// than a line (its webhooks), so UAT may make it without naming a test
// subscriber. Only an exact catalogue row qualifies.
func (*Interpreter) UATCatalogueWrite(op *capability.Operation) bool {
	e, ok := lookup(op.OperationName, op.HTTPMethod, op.PathTemplate)
	return ok && e.AccountLevel && e.Mutates
}

// Effect is the catalogue effect class, "" for an unknown operation.
func (*Interpreter) Effect(op *capability.Operation) string {
	if e, ok := lookup(op.OperationName, op.HTTPMethod, op.PathTemplate); ok {
		return e.Effect()
	}
	return ""
}

// errorClasses classifies the RFC 7807 titles of the errors page and the
// subscribers spec.
var errorClasses = map[string]resultcode.Entry{
	"SUBSCRIBER_NOT_FOUND":     {Class: resultcode.ClassNotFound, ActionToFix: "Check the SIM serial or number: it is not on this Transatel account."},
	"TRANSACTION_ID_NOT_FOUND": {Class: resultcode.ClassNotFound, ActionToFix: "Check the transaction id: Transatel does not know it."},
	"NOT_FOUND":                {Class: resultcode.ClassNotFound, ActionToFix: "The URL maps to no Transatel operation: check the registered path."},
	"METHOD_NOT_ALLOWED":       {Class: resultcode.ClassNotFound, ActionToFix: "Wrong HTTP method for this Transatel path: check the registered operation."},
	"NOT_ACCEPTABLE":           {Class: resultcode.ClassBusinessRejection, ActionToFix: "Transatel does not accept the requested content type."},
	"UNSUPPORTED_MEDIA_TYPE":   {Class: resultcode.ClassBusinessRejection, ActionToFix: "Send a valid JSON body."},
	"CONFLICT":                 {Class: resultcode.ClassInProgressConflict, ActionToFix: "Another request is still pending on this SIM. Wait for it before sending another."},
	"NOT_IMPLEMENTED":          {Class: resultcode.ClassBusinessRejection, ActionToFix: "This service is not enabled on the Transatel account. Ask the account manager."},
}

// Interpret classifies a Transatel answer.
func (*Interpreter) Interpret(_ context.Context, _ *connector.Connector, _ *capability.Operation,
	status int, body []byte, mutates bool) resultcode.Interpretation {

	title, detail := problemOf(body)
	switch {
	case status >= 200 && status < 300:
		if !mutates {
			return resultcode.Interpret(status, nil, false, nil)
		}
		// Accepted, not applied: the transaction or its event says when it is.
		// The placeholder code only carries Pending through; Transatel sent no
		// code, so none is recorded.
		in := resultcode.Interpret(status, []resultcode.Result{{Code: "ACCEPTED", Pending: true}}, true,
			func(string) ([]resultcode.Entry, error) {
				return []resultcode.Entry{{Class: resultcode.ClassSuccess, IsActive: true}}, nil
			})
		in.Code = ""
		return in
	case status == http.StatusNotImplemented:
		// 501 is "not permitted for this account", decided before anything ran,
		// so it is a refusal and not the 5xx it looks like. Read as a 4xx.
		status = http.StatusBadRequest
		if title == "" {
			title = "NOT_IMPLEMENTED"
		}
	case status < 400 || status >= 500 || status == http.StatusUnauthorized ||
		status == http.StatusForbidden || status == http.StatusTooManyRequests:
		in := resultcode.Interpret(status, nil, mutates, nil)
		in.Code, in.Message = title, detail
		return in
	}
	if title == "" {
		in := resultcode.Interpret(status, nil, mutates, nil)
		in.Message = detail
		return in
	}
	// Any other 4xx is a refusal before effect: Transatel's errors are RFC 7807
	// and a 4xx is "an error in the provided information".
	return resultcode.Interpret(status, []resultcode.Result{{Code: title, Message: detail}}, mutates,
		func(code string) ([]resultcode.Entry, error) {
			e, ok := errorClasses[code]
			if !ok {
				e = resultcode.Entry{Class: resultcode.ClassBusinessRejection}
			}
			// Entries made here, not read from a registry, so they are active by
			// construction (Select skips inactive rows).
			e.IsActive = true
			return []resultcode.Entry{e}, nil
		})
}

// ResponseTransactionID reads the transactionId a write answers with, so the
// ledger can match the event that later confirms it.
func (*Interpreter) ResponseTransactionID(status int, body []byte) string {
	if status < 200 || status >= 300 {
		return ""
	}
	var v struct {
		TransactionID string `json:"transactionId"`
	}
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	id := strings.TrimSpace(v.TransactionID)
	if len(id) > 64 {
		return ""
	}
	return id
}

// Subscribers lists the subscribers a request body names: the new SIM of a SIM
// swap, the new number of a number swap, and the number a port-in moves. They
// must be test subscribers in UAT too, or a swap or port could reach a real
// customer's SIM or number.
func (*Interpreter) Subscribers(body []byte) ([]guardrail.SubscriberRef, bool) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil, true
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil {
		return nil, false
	}
	var refs []guardrail.SubscriberRef
	for field, t := range map[string]guardrail.IdentifierType{
		"newSimSerial":      guardrail.IdentifierICCID,
		"msisdn":            guardrail.IdentifierMSISDN,
		"portabilityMsisdn": guardrail.IdentifierMSISDN,
	} {
		raw, ok := obj[field]
		if !ok {
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) != nil || strings.TrimSpace(s) == "" {
			return nil, false
		}
		refs = append(refs, guardrail.SubscriberRef{Type: t, Value: s})
	}
	return refs, true
}

// PathSubscribers lists the subscribers the path names. Every Transatel line
// call is addressed by SIM serial or number in the path, so without this UAT
// could not confine a call to test SIMs. Only the two parameter names the
// catalogue uses are recognised, and only with a value.
func (*Interpreter) PathSubscribers(params map[string]string) ([]guardrail.SubscriberRef, map[string]bool) {
	var refs []guardrail.SubscriberRef
	recognised := map[string]bool{}
	for name, t := range map[string]guardrail.IdentifierType{"iccid": guardrail.IdentifierICCID, "msisdn": guardrail.IdentifierMSISDN} {
		v, ok := params[name]
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		refs = append(refs, guardrail.SubscriberRef{Type: t, Value: v})
		recognised[name] = true
	}
	return refs, recognised
}

// problemOf reads an RFC 7807 body.
func problemOf(body []byte) (title, detail string) {
	f := flatten(body)
	return f["title"], f["detail"]
}
