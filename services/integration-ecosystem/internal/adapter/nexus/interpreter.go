package nexus

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

// Interpreter reads Nexus answers for the outbound gateway.
//
// It is the one place that knows where Nexus puts its result codes. What a code
// means is not here: that is the connector's result-code registry, imported from
// MVNOC's and T-Mobile's own documents (ZN-INT-IDD-001 §8).
type Interpreter struct {
	codes    resultcode.Repository
	logger   *slog.Logger
	newTxnID func() string
}

// NewInterpreter builds the interpreter over a connector's result-code registry.
func NewInterpreter(codes resultcode.Repository, logger *slog.Logger) *Interpreter {
	return &Interpreter{codes: codes, logger: logger, newTxnID: NewPartnerTransactionID}
}

// transactionIDField is Nexus's request field for the partner transaction id.
// Callbacks echo it back as "partner-transaction-id".
const transactionIDField = "partnerTransactionId"

// PrepareBody stamps a fresh partnerTransactionId on a JSON object body.
//
// MVNOC confirmed (2026-10-21) the id is not deduplicated and recommended one
// per request. It is how an asynchronous callback is matched to the call that
// caused it, so a request without one would produce callbacks nothing can
// claim. An id the caller already supplied is kept: an operator correlating
// with a ticket may have a reason to set it.
func (i *Interpreter) PrepareBody(_ string, body []byte) ([]byte, string, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return body, "", nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		// Refused here rather than sent: a malformed body earns an answer we could
		// not classify, and on a write that is an OUTCOME_UNKNOWN created for no
		// reason.
		return nil, "", fmt.Errorf("request body is not a valid JSON object: %w", err)
	}
	if raw, ok := fields[transactionIDField]; ok {
		var existing string
		if json.Unmarshal(raw, &existing) == nil && strings.TrimSpace(existing) != "" {
			return body, strings.TrimSpace(existing), nil
		}
	}
	id := i.newTxnID()
	encoded, err := json.Marshal(id)
	if err != nil {
		return nil, "", err
	}
	fields[transactionIDField] = encoded
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, "", err
	}
	return out, id, nil
}

// Mutates reports whether a Nexus operation changes provider state, from the
// catalogue's effect class. An operation name the catalogue does not hold is
// treated as a write: the safe error is reporting a read's uncertain answer as
// OUTCOME_UNKNOWN, never retrying a write.
func (i *Interpreter) Mutates(op *capability.Operation) bool {
	entry, ok := Lookup(op.OperationName)
	if !ok {
		return true
	}
	return entry.Mutates()
}

// Interpret classifies a Nexus response against the connector's registry.
func (i *Interpreter) Interpret(ctx context.Context, conn *connector.Connector, _ *capability.Operation,
	status int, body []byte, mutates bool) resultcode.Interpretation {

	results, decodable := ExtractResults(body)
	if !decodable && status >= 200 && status < 300 {
		// A 2xx we cannot read is not a success we can assert. Reported as an
		// unmapped result so a write becomes OUTCOME_UNKNOWN.
		results = []resultcode.Result{{Code: "", Message: "response was not decodable JSON"}}
	}
	lookup := func(code string) ([]resultcode.Entry, error) {
		rows, err := i.codes.ForCode(ctx, conn.ConnectorID, code)
		if err != nil && i.logger != nil {
			// Classified as UNMAPPED, which is safe; logged so a registry outage is
			// not mistaken for the carrier sending an unknown code.
			i.logger.ErrorContext(ctx, "result-code registry lookup failed",
				slog.String("connector_id", conn.ConnectorID), slog.String("tenant_id", conn.TenantID),
				slog.String("code", code), slog.String("error", err.Error()))
		}
		return rows, err
	}
	return resultcode.Interpret(status, results, mutates, lookup)
}

// ExtractResults pulls every result Nexus reported out of a response body.
//
// Seen so far (MVNOC async spec v1.6 and the observed 105):
//
//	{"resultCode":"105","message":"subscriber is not valid"}
//	{"result":[{"result":"100","status":"SUCCESS"}], ...}
//	{"subscriber":{"result":[{"result":"GENS-0047","resultMsg":"8A-…","status":"ResolutionRequired"}]}}
//
// Keys are compared after trimming, because the spec's own samples carry stray
// spaces (" batchId", " batchResults"). The bool is false when the body is not
// JSON at all.
func ExtractResults(body []byte) ([]resultcode.Result, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, true
	}
	// UseNumber keeps a numeric code such as 105 exactly as sent.
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var root any
	if dec.Decode(&root) != nil {
		return nil, false
	}
	obj, ok := normalize(root).(map[string]any)
	if !ok {
		return nil, true
	}

	var out []resultcode.Result
	collect(obj, &out)
	if sub, ok := obj["subscriber"].(map[string]any); ok {
		collect(sub, &out)
	}
	if data, ok := obj["data"].(map[string]any); ok {
		collect(data, &out)
	}
	return out, true
}

// collect reads the result shapes from one object level.
func collect(obj map[string]any, out *[]resultcode.Result) {
	switch r := obj["result"].(type) {
	case []any:
		for _, el := range r {
			if m, ok := el.(map[string]any); ok {
				if res, ok := resultFrom(m, "result"); ok {
					*out = append(*out, res)
				}
			}
		}
		return
	case map[string]any:
		if res, ok := resultFrom(r, "result"); ok {
			*out = append(*out, res)
		}
		return
	case string:
		if strings.TrimSpace(r) != "" {
			*out = append(*out, resultcode.Result{
				Code:    strings.TrimSpace(r),
				Message: firstString(obj, "resultMsg", "message", "resultMessage"),
				Pending: isPending(firstString(obj, "status")),
			})
			return
		}
	}
	if res, ok := resultFrom(obj, "resultCode", "result_code", "code"); ok {
		*out = append(*out, res)
	}
}

func resultFrom(m map[string]any, codeKeys ...string) (resultcode.Result, bool) {
	code := firstString(m, codeKeys...)
	if code == "" {
		return resultcode.Result{}, false
	}
	return resultcode.Result{
		Code:    code,
		Message: firstString(m, "resultMsg", "message", "resultMessage"),
		Pending: isPending(firstString(m, "status")),
	}, true
}

// isPending reads Nexus's status field. "INPROGRESS" with a success code means
// accepted, not applied.
func isPending(status string) bool {
	s := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(status), "_", ""), " ", ""))
	return s == "INPROGRESS" || s == "PENDING"
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		case json.Number:
			return v.String()
		}
	}
	return ""
}

// normalize trims every object key, recursively.
func normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[strings.TrimSpace(k)] = normalize(val)
		}
		return out
	case []any:
		for i := range t {
			t[i] = normalize(t[i])
		}
		return t
	default:
		return v
	}
}

// NewPartnerTransactionID returns a fresh id: "ZN" and 20 random base32
// characters, 22 in all.
//
// Alphanumeric only, because T-Mobile answers GENS-0426 "Invalid pattern for
// partner-transaction-id" for characters it does not accept and every sample in
// MVNOC's documents is plain alphanumeric. The maximum length is not documented;
// 22 is recorded as an assumption in ZN-INT-IDD-001 §6.
func NewPartnerTransactionID() string {
	var b [13]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail on supported platforms; if it ever does, an
		// id we cannot make unique is worse than no call at all.
		panic("nexus: crypto/rand unavailable: " + err.Error())
	}
	return "ZN" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:])[:20]
}
