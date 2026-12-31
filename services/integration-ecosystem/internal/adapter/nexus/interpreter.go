package nexus

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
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
// claim.
//
// An id already in the body is replaced, never kept. A kept id could be the
// caller's idempotency key, which every replay of the request repeats, or the
// id of another call, and a callback is matched on (connector, id): two calls
// sharing one would let one activation's result complete the other. Only an id
// minted here, for this one request, identifies it.
func (i *Interpreter) PrepareBody(_ string, body []byte) ([]byte, string, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return body, "", nil
	}
	// Duplicate keys are refused: which one a parser keeps is implementation
	// defined, so a body with two "msisdn" keys could be checked against one
	// subscriber and applied to the other.
	if err := rejectDuplicateKeys(trimmed); err != nil {
		return nil, "", err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		// Refused here rather than sent: a malformed body earns an answer we could
		// not classify, and on a write that is an OUTCOME_UNKNOWN created for no
		// reason.
		return nil, "", fmt.Errorf("request body is not a valid JSON object: %w", err)
	}
	id := i.newTxnID()
	encoded, err := json.Marshal(id)
	if err != nil {
		return nil, "", err
	}
	fields[transactionIDField] = encoded
	// Always re-encoded, never forwarded as received, so what is sent is exactly
	// what the guardrails inspected.
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, "", err
	}
	return out, id, nil
}

// errDuplicateKey is a JSON object naming the same key twice.
var errDuplicateKey = errors.New("request body repeats a key, so which value applies is ambiguous")

// rejectDuplicateKeys walks the JSON token stream and refuses any object, at
// any depth, that repeats a key.
func rejectDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	var walk func() error
	walk = func() error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		delim, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return err
				}
				key, _ := keyTok.(string)
				norm := strings.ToLower(strings.TrimSpace(key))
				if seen[norm] {
					return fmt.Errorf("%w: %q", errDuplicateKey, key)
				}
				seen[norm] = true
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token() // closing brace
			return err
		case '[':
			for dec.More() {
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		}
		return nil
	}
	return walk()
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
func (i *Interpreter) Interpret(ctx context.Context, conn *connector.Connector, op *capability.Operation,
	status int, body []byte, mutates bool) resultcode.Interpretation {

	results, decodable := ExtractResults(body)
	if !decodable && status >= 200 && status < 300 && op != nil && op.OperationName == opESIMQR && isImage(body) {
		// POST /esim/qr answers with the image itself (text/plain base64, or the
		// file), never a resultCode. Only a real image counts: an error page in
		// its place stays unmapped.
		results = nil
	} else if !decodable && status >= 200 && status < 300 {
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

// opESIMQR is the one operation that does not answer in JSON.
const opESIMQR = "nexus_esim_qr"

// isImage reports whether body is a PNG or JPEG, raw or base64-encoded.
func isImage(body []byte) bool {
	_, mediaType := readImage(body)
	return mediaType != ""
}

// readImage reads such a picture; mediaType is "" when body is not one.
func readImage(body []byte) (image []byte, mediaType string) {
	if decoded, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(body))); err == nil {
		body = decoded
	}
	switch t := http.DetectContentType(body); t {
	case "image/png", "image/jpeg":
		return body, t
	}
	return nil, ""
}

// ExtractResults pulls every result Nexus reported out of a response body.
//
// Synchronous answers (Nexus API v1 swagger, 2026-12-12) carry the code in a
// resultCode object and the data in result:
//
//	{"resultCode":{"code":"…","message":"…","description":"…","partnerTransactionId":"…"},"result":{…}}
//
// Callbacks (MVNOC async spec v1.6) and earlier notes use these shapes:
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

// Code 100 has two meanings. In a callback's result list it is success; in a
// direct answer's resultCode object MVNOC's own list says "Change MSISDN
// Failed". The registry tells them apart by message, so the direct one always
// carries that text, even when Nexus sends only the number.
const (
	syncChangeNumberFailed = "100"
	changeNumberFailedText = "Change MSISDN Failed"
)

// collect reads the result shapes from one object level.
func collect(obj map[string]any, out *[]resultcode.Result) {
	// The swagger's resultCode object is read first and always: whatever shape
	// result has (data object, list, null), the answer's own code is here, and
	// missing it would read a refusal as success.
	rc, hasObjectCode := obj["resultCode"].(map[string]any)
	if hasObjectCode {
		res, ok := resultFrom(rc, "code")
		if !ok {
			// The answer says it carries a result but not which one. An empty code
			// classifies as unmapped, never as success.
			res = resultcode.Result{Message: firstString(rc, "message", "description")}
		}
		if res.Code == syncChangeNumberFailed && !strings.EqualFold(res.Message, "Success") && !strings.Contains(strings.ToLower(res.Message), strings.ToLower(changeNumberFailedText)) {
			res.Message = strings.TrimSpace(changeNumberFailedText + ". " + res.Message)
		}
		*out = append(*out, res)
	}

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
		// In a synchronous answer result is the data (a subscriber, a device);
		// its code is in resultCode, read above.
		if res, ok := resultFrom(r, "result"); ok {
			*out = append(*out, res)
			return
		}
	case string:
		if strings.TrimSpace(r) != "" {
			*out = append(*out, resultcode.Result{
				Code:               strings.TrimSpace(r),
				Message:            firstString(obj, "resultMsg", "message", "resultMessage"),
				Pending:            isPending(firstString(obj, "status")),
				AwaitingResolution: isAwaitingResolution(firstString(obj, "status")),
			})
			return
		}
	}
	if hasObjectCode {
		return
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
		Code:               code,
		Message:            firstString(m, "resultMsg", "message", "resultMessage", "description"),
		Pending:            isPending(firstString(m, "status")),
		AwaitingResolution: isAwaitingResolution(firstString(m, "status")),
	}, true
}

// isPending reads Nexus's status field. "INPROGRESS" with a success code means
// accepted, not applied.
func isPending(status string) bool {
	s := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(status), "_", ""), " ", ""))
	return s == "INPROGRESS" || s == "PENDING"
}

// isAwaitingResolution reads Nexus's status field. "ResolutionRequired" on a
// port is a hold: the port stays open and can still complete.
func isAwaitingResolution(status string) bool {
	return strings.EqualFold(strings.ReplaceAll(strings.TrimSpace(status), " ", ""), "ResolutionRequired")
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

// Effect is the operation's effect class from the catalogue, the vocabulary
// rate policies are written in (BATCH_SUBMIT, MUTATE_IRREVERSIBLE, …). Empty for
// an operation the catalogue does not hold; Mutates already treats that as a
// write, so ANY_WRITE policies still apply.
func (i *Interpreter) Effect(op *capability.Operation) string {
	if entry, ok := Lookup(op.OperationName); ok {
		return string(entry.Effect)
	}
	return ""
}

// UATUnverifiable reports whether an operation is keyed by a device (a device
// lookup, an IMEI query, the IMEI blacklist) or by a batch id (a batch-status
// read), which UAT on production refuses
// (approved decision Q7): an IMEI or TAC is not something the test-subscriber
// allowlist (MSISDN/ICCID) can validate.
//
// Matched by catalogue name and by path, so an operator who registered the same
// endpoint under another operation name — or behind the doubled path prefix —
// is refused too. Subscriber reads are untouched; they stay confined by the
// allowlist itself.
func (i *Interpreter) UATUnverifiable(op *capability.Operation) bool {
	if op == nil {
		return true
	}
	if entry, ok := Lookup(op.OperationName); ok && deviceKeyed(entry) {
		return true
	}
	path := strings.ToLower(strings.TrimRight(strings.TrimSpace(op.PathTemplate), "/"))
	if path == "" {
		return false
	}
	if isBatchStatusPath(path) && !strings.EqualFold(op.HTTPMethod, "POST") {
		return true
	}
	for _, entry := range catalog {
		if !deviceKeyed(entry) {
			continue
		}
		if device := strings.ToLower(entry.Path); path == device || strings.HasSuffix(path, device) {
			return true
		}
	}
	return false
}

// ChangesSIM reports whether an operation changes an existing line's SIM, by
// catalogue name or, under any operation name, by path: renaming a registered
// operation must not skip the SIM-change lock.
func (i *Interpreter) ChangesSIM(op *capability.Operation) bool {
	return matchesCatalog(op, func(e *CatalogEntry) bool { return e.ChangesSIM })
}

// CancelsLine reports, the same way, whether an operation cancels lines.
func (i *Interpreter) CancelsLine(op *capability.Operation) bool {
	return matchesCatalog(op, func(e *CatalogEntry) bool { return e.CancelsLine })
}

// matchesCatalog reports whether op is, by name or by path, a catalogue entry
// that is marked.
func matchesCatalog(op *capability.Operation, marked func(*CatalogEntry) bool) bool {
	if op == nil {
		return false
	}
	if entry, ok := Lookup(op.OperationName); ok && marked(&entry) {
		return true
	}
	path := strings.ToLower(strings.TrimRight(strings.TrimSpace(op.PathTemplate), "/"))
	if path == "" {
		return false
	}
	for i := range catalog {
		if marked(&catalog[i]) && strings.HasSuffix(path, strings.ToLower(catalog[i].Path)) {
			return true
		}
	}
	return false
}

// UATCatalogueWrite reports whether an operation is a catalogue-level write
// that may run in UAT without naming a test subscriber. Both the catalogue
// name and the registered method and path must match, so another endpoint
// registered under that name is not let through.
func (i *Interpreter) UATCatalogueWrite(op *capability.Operation) bool {
	if op == nil {
		return false
	}
	entry, ok := Lookup(op.OperationName)
	if !ok || !entry.CatalogueLevel || !strings.EqualFold(op.HTTPMethod, entry.Method) {
		return false
	}
	path := strings.TrimRight(strings.TrimSpace(op.PathTemplate), "/")
	return strings.EqualFold(path, entry.Path) || strings.HasSuffix(strings.ToLower(path), strings.ToLower(entry.Path))
}

// deviceKeyed: a device lookup, any operation whose subject is an IMEI, or a
// batch-status read. A batch status is fetched by batch id alone, names no
// subscriber, and answers per line for whoever was in the batch, so the
// allowlist cannot confine it either. A UAT batch's results still arrive by
// its BatchCompleteNotification callback.
func deviceKeyed(entry CatalogEntry) bool {
	return entry.CanonicalOp == pc.OpDeviceGet || entry.IMEIKeyed ||
		(entry.Effect == EffectRead && isBatchStatusPath(entry.Path))
}

// isBatchStatusPath: …/batch/id/{id}, whatever the parameter is called.
func isBatchStatusPath(path string) bool {
	return strings.Contains(strings.ToLower(path), "/batch/id/")
}

// Subscribers lists every subscriber identifier a request names, anywhere in
// the body: msisdn and iccid, their variants such as newIccid on a SIM change,
// and every value under such a key — a string, a number, or each element of a
// list or nested object (a batch's "msisdns": [...]). The UAT guardrail checks
// all of them: a batch that includes one real customer must not pass because
// one test SIM is also named.
//
// complete is false when the body could not be read in full — not JSON, or a
// repeated key — in which case nothing can be concluded about whom it targets.
func (i *Interpreter) Subscribers(body []byte) (refs []guardrail.SubscriberRef, complete bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, true
	}
	if rejectDuplicateKeys(trimmed) != nil {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var root any
	if dec.Decode(&root) != nil {
		return nil, false
	}
	seen := map[guardrail.SubscriberRef]bool{}
	add := func(t guardrail.IdentifierType, v string) {
		ref := guardrail.SubscriberRef{Type: t, Value: v}
		if v != "" && !seen[ref] {
			seen[ref] = true
			refs = append(refs, ref)
		}
	}
	// collectAll takes every scalar beneath an identifier key.
	var collectAll func(t guardrail.IdentifierType, v any)
	collectAll = func(t guardrail.IdentifierType, v any) {
		switch x := v.(type) {
		case map[string]any:
			for _, el := range x {
				collectAll(t, el)
			}
		case []any:
			for _, el := range x {
				collectAll(t, el)
			}
		default:
			add(t, scalarString(x))
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, val := range t {
				if idType := identifierKey(k); idType != "" {
					collectAll(idType, val)
					continue
				}
				walk(val)
			}
		case []any:
			for _, el := range t {
				walk(el)
			}
		}
	}
	walk(root)
	return refs, true
}

// identifierKey reports which identifier a JSON key names, if any.
func identifierKey(key string) guardrail.IdentifierType {
	k := strings.ToLower(strings.TrimSpace(key))
	switch {
	case strings.Contains(k, "msisdn"):
		return guardrail.IdentifierMSISDN
	case strings.Contains(k, "iccid"):
		return guardrail.IdentifierICCID
	}
	return ""
}

// IsIdentifierName reports whether a parameter name names a subscriber
// identifier.
func IsIdentifierName(name string) bool { return identifierKey(name) != "" }

func scalarString(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return t.String()
	}
	return ""
}

// SIMChangeLine reads the line a SIM change is for: its number and its current
// ICCID (not newIccid), which the customer alert is sent to before the SIM is
// replaced. ok is false when either is missing or the body cannot be read.
func (i *Interpreter) SIMChangeLine(body []byte) (msisdn, iccid string, ok bool) {
	var req struct {
		MSISDN string `json:"msisdn"`
		ICCID  string `json:"iccid"`
	}
	if rejectDuplicateKeys(bytes.TrimSpace(body)) != nil || json.Unmarshal(body, &req) != nil {
		return "", "", false
	}
	msisdn, iccid = strings.TrimSpace(req.MSISDN), strings.TrimSpace(req.ICCID)
	return msisdn, iccid, msisdn != "" && iccid != ""
}

// CancelledLines reads the number of every line a deactivation names: the one
// line of a single request, and every requestModel item of a batch. Nexus
// requires the msisdn of each, so ok is false when one is missing, as it is when
// the body cannot be read or names no line.
func (i *Interpreter) CancelledLines(body []byte) (msisdns []string, ok bool) {
	type line struct {
		MSISDN string `json:"msisdn"`
		ICCID  string `json:"iccid"`
	}
	var req struct {
		line
		RequestModel []line `json:"requestModel"`
	}
	if rejectDuplicateKeys(bytes.TrimSpace(body)) != nil || json.Unmarshal(body, &req) != nil {
		return nil, false
	}
	lines := req.RequestModel
	if req.line != (line{}) || len(lines) == 0 {
		lines = append(lines, req.line)
	}
	for _, l := range lines {
		msisdn := strings.TrimSpace(l.MSISDN)
		if msisdn == "" {
			return nil, false
		}
		msisdns = append(msisdns, msisdn)
	}
	return msisdns, true
}
