package nexus

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

func TestExtractResults(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		want    []resultcode.Result
		decodes bool
	}{
		{"swagger resultCode object", `{"resultCode":{"code":"105","message":"subscriber is not valid","description":"x","partnerTransactionId":"ZN1"},"result":null}`,
			[]resultcode.Result{{Code: "105", Message: "subscriber is not valid"}}, true},
		{"swagger success with a data result", `{"resultCode":{"code":"100","message":"Success"},"result":{"msisdn":"1234567890","iccid":"89"}}`,
			[]resultcode.Result{{Code: "100", Message: "Success"}}, true},
		{"swagger resultCode with only a description", `{"resultCode":{"code":"GENS-0013","description":"Invalid MSISDN"}}`,
			[]resultcode.Result{{Code: "GENS-0013", Message: "Invalid MSISDN"}}, true},
		{"swagger resultCode with no code is kept, so it cannot read as success", `{"resultCode":{"message":"?"},"result":{"msisdn":"1"}}`,
			[]resultcode.Result{{Code: "", Message: "?"}}, true},
		{"swagger refusal with a list result", `{"resultCode":{"code":"105","message":"subscriber is not valid"},"result":[]}`,
			[]resultcode.Result{{Code: "105", Message: "subscriber is not valid"}}, true},
		{"swagger refusal with a string result", `{"resultCode":{"code":"105"},"result":"x"}`,
			[]resultcode.Result{{Code: "105"}, {Code: "x"}}, true},
		{"observed flat 105", `{"resultCode":"105","message":"subscriber is not valid"}`,
			[]resultcode.Result{{Code: "105", Message: "subscriber is not valid"}}, true},
		{"numeric code stays exact", `{"code":105}`,
			[]resultcode.Result{{Code: "105"}}, true},
		{"async activation success", `{"subscriber":{"msisdn":"1234567890","result":[{"result":"100","status":"SUCCESS"}]},"requestType":"ActivateSubscriber"}`,
			[]resultcode.Result{{Code: "100"}}, true},
		{"port in progress is pending", `{"subscriber":{"result":[{"result":"100","resultMsg":"CONCURRENCE","status":"INPROGRESS"}]}}`,
			[]resultcode.Result{{Code: "100", Message: "CONCURRENCE", Pending: true}}, true},
		{"port resolution required", `{"subscriber":{"result":[{"result":"GENS-0047","resultMsg":"8A-ACCOUNT_NUM_REQ_OR_INCORRECT","status":"ResolutionRequired"}]}}`,
			[]resultcode.Result{{Code: "GENS-0047", Message: "8A-ACCOUNT_NUM_REQ_OR_INCORRECT", AwaitingResolution: true}}, true},
		{"top-level result array with a warning", `{"result":[{"result":"100"},{"result":"GENS-0268","resultMsg":"Default brand set"}]}`,
			[]resultcode.Result{{Code: "100"}, {Code: "GENS-0268", Message: "Default brand set"}}, true},
		{"stray spaces in keys, as in the spec's own samples", `{" result ":[{" result":"100"," status ":"in progress"}]}`,
			[]resultcode.Result{{Code: "100", Pending: true}}, true},
		{"string result at top level", `{"result":"GENS-0013","resultMsg":"Invalid MSISDN"}`,
			[]resultcode.Result{{Code: "GENS-0013", Message: "Invalid MSISDN"}}, true},
		{"no result at all", `{"msisdn":"1234567890"}`, nil, true},
		{"empty body", ``, nil, true},
		{"not JSON", `<html>gateway error</html>`, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, decodes := ExtractResults([]byte(tc.body))
			if decodes != tc.decodes {
				t.Fatalf("decodes = %v, want %v", decodes, tc.decodes)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("result %d = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

var txnIDPattern = regexp.MustCompile(`^ZN[A-Z2-7]{20}$`)

func TestPrepareBodyStampsUniqueTransactionIDs(t *testing.T) {
	in := NewInterpreter(nil, nil)

	seen := map[string]bool{}
	for range 1000 {
		out, id, err := in.PrepareBody("PUT", []byte(`{"msisdn":"1234567890"}`))
		if err != nil {
			t.Fatal(err)
		}
		if !txnIDPattern.MatchString(id) {
			t.Fatalf("id %q is not plain alphanumeric (T-Mobile GENS-0426 rejects other characters)", id)
		}
		if seen[id] {
			t.Fatalf("duplicate partnerTransactionId %q", id)
		}
		seen[id] = true

		var sent map[string]string
		if err := json.Unmarshal(out, &sent); err != nil {
			t.Fatal(err)
		}
		if sent["partnerTransactionId"] != id || sent["msisdn"] != "1234567890" {
			t.Fatalf("body not stamped correctly: %s", out)
		}
	}
}

// A transaction id already in the body is replaced. Keeping it would let an
// idempotency key (repeated by every replay) or another call's id stand for
// this request, and a callback is matched on the id.
func TestPrepareBodyReplacesASuppliedTransactionID(t *testing.T) {
	in := NewInterpreter(nil, nil)
	for _, supplied := range []string{"TICKET4471", "order-1-activate", ""} {
		body := []byte(`{"msisdn":"1","partnerTransactionId":"` + supplied + `"}`)
		out, id, err := in.PrepareBody("PUT", body)
		if err != nil {
			t.Fatal(err)
		}
		if id == supplied || !txnIDPattern.MatchString(id) {
			t.Fatalf("supplied id %q was not replaced by a fresh one: %q", supplied, id)
		}
		var sent map[string]string
		if err := json.Unmarshal(out, &sent); err != nil {
			t.Fatal(err)
		}
		if sent["partnerTransactionId"] != id || sent["msisdn"] != "1" {
			t.Fatalf("body does not carry the fresh id: %s", out)
		}
	}
}

// The same body prepared twice (a 401 re-send, or an operator re-invoking it)
// is two requests, each with its own id.
func TestPrepareBodyNeverRepeatsAnIDForTheSameBody(t *testing.T) {
	in := NewInterpreter(nil, nil)
	body := []byte(`{"msisdn":"1","partnerTransactionId":"SAME"}`)
	_, first, err := in.PrepareBody("PUT", body)
	if err != nil {
		t.Fatal(err)
	}
	_, second, err := in.PrepareBody("PUT", body)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("one id stamped on two requests: %q", first)
	}
}

func TestPrepareBodyLeavesNonObjectsAndRefusesMalformed(t *testing.T) {
	in := NewInterpreter(nil, nil)
	if out, id, err := in.PrepareBody("POST", []byte(`[1,2]`)); err != nil || id != "" || string(out) != `[1,2]` {
		t.Fatalf("a non-object body must pass through untouched: %s %q %v", out, id, err)
	}
	if _, _, err := in.PrepareBody("POST", []byte(`{"msisdn":`)); err == nil {
		t.Fatal("a malformed JSON object must be refused before it reaches the carrier")
	}
}

// fakeCodes is an in-memory registry.
type fakeCodes struct{ rows map[string][]resultcode.Entry }

func (f fakeCodes) List(context.Context, string) ([]resultcode.Entry, error) { return nil, nil }
func (f fakeCodes) ForCode(_ context.Context, _ string, code string) ([]resultcode.Entry, error) {
	return f.rows[code], nil
}
func (f fakeCodes) Import(context.Context, string, string, []resultcode.Entry) (resultcode.ImportResult, error) {
	return resultcode.ImportResult{}, nil
}

func TestInterpretUsesTheConnectorRegistry(t *testing.T) {
	codes := fakeCodes{rows: map[string][]resultcode.Entry{
		"100":       {{Code: "100", Class: resultcode.ClassSuccess, Severity: resultcode.SeverityInfo, IsActive: true}},
		"GENS-0013": {{Code: "GENS-0013", Class: resultcode.ClassBusinessRejection, Severity: resultcode.SeverityError, IsActive: true, Message: "Invalid MSISDN"}},
	}}
	in := NewInterpreter(codes, nil)
	conn := &connector.Connector{ConnectorID: "c1"}
	op := &capability.Operation{}

	got := in.Interpret(context.Background(), conn, op, 200, []byte(`{"result":[{"result":"GENS-0013"}]}`), true)
	if got.Outcome != resultcode.OutcomeProviderRejected || got.Message != "Invalid MSISDN" {
		t.Fatalf("HTTP 200 carrying GENS-0013 must be a rejection, got %+v", got)
	}

	got = in.Interpret(context.Background(), conn, op, 200, []byte(`{"result":[{"result":"100","status":"INPROGRESS"}]}`), true)
	if got.Outcome != resultcode.OutcomePending {
		t.Fatalf("100 INPROGRESS must be pending, got %+v", got)
	}

	got = in.Interpret(context.Background(), conn, op, 200, []byte(`not json`), true)
	if got.Outcome != resultcode.OutcomeOutcomeUnknown {
		t.Fatalf("an unreadable 200 on a write must be OUTCOME_UNKNOWN, got %+v", got)
	}
}

// Q7: which operations UAT refuses. Device- and IMEI-keyed operations and
// batch-status reads (fetched by batch id, naming no subscriber) — by catalogue
// name, by path under any name, and behind a doubled path prefix. Subscriber reads and
// other reads are not refused here; the allowlist confines them.
func TestUATUnverifiableIsDeviceLookupsOnly(t *testing.T) {
	i := NewInterpreter(nil, nil)
	cases := []struct {
		op   capability.Operation
		want bool
	}{
		{capability.Operation{OperationName: "nexus_device_info"}, true},
		{capability.Operation{OperationName: "custom", PathTemplate: "/device/device_info/"}, true},
		{capability.Operation{OperationName: "custom", PathTemplate: "/nexus/v1/device/device_info"}, true},
		{capability.Operation{OperationName: "nexus_subscriber_information", PathTemplate: "/subscriber/information"}, false},
		{capability.Operation{OperationName: "nexus_device_sim", PathTemplate: "/device/sim"}, false},
		{capability.Operation{OperationName: "nexus_device_query_imei"}, true},
		{capability.Operation{OperationName: "nexus_device_imei_blacklist"}, true},
		{capability.Operation{OperationName: "custom", PathTemplate: "/device/imei_blacklist"}, true},
		{capability.Operation{OperationName: "nexus_subscriber_deactivate_batch"}, false},
		{capability.Operation{OperationName: "nexus_subscriber_deactivate_batch_status"}, true},
		{capability.Operation{OperationName: "nexus_subscriber_suspend_batch_status"}, true},
		{capability.Operation{OperationName: "nexus_subscriber_sim_batch_status"}, true},
		{capability.Operation{OperationName: "custom", HTTPMethod: "GET", PathTemplate: "/subscriber/plan_change/batch/id/{batch}"}, true},
		{capability.Operation{OperationName: "custom", HTTPMethod: "POST", PathTemplate: "/subscriber/suspend/batch"}, false},
		{capability.Operation{OperationName: "custom", PathTemplate: ""}, false},
	}
	for _, tc := range cases {
		if got := i.UATUnverifiable(&tc.op); got != tc.want {
			t.Errorf("%s %q: got %v, want %v", tc.op.OperationName, tc.op.PathTemplate, got, tc.want)
		}
	}
}

// POST /esim/qr answers with the image as text/plain base64 and no resultCode.
// Seen on the live API on 2026-12-15, where it was reported as an error.
func TestInterpretESIMQRImage(t *testing.T) {
	in := referenceInterpreter(t)
	conn := &connector.Connector{ConnectorID: "c", TenantID: "t"}
	qr := &capability.Operation{OperationName: "nexus_esim_qr"}
	png := []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("\x00", 32))
	encoded := []byte(base64.StdEncoding.EncodeToString(png))

	for name, tc := range map[string]struct {
		op     *capability.Operation
		status int
		body   []byte
		want   resultcode.Class
	}{
		"base64 image":           {qr, 200, encoded, resultcode.ClassSuccess},
		"image file":             {qr, 200, png, resultcode.ClassSuccess},
		"error page":             {qr, 200, []byte("<html>error</html>"), resultcode.ClassUnmapped},
		"image on a refusal":     {qr, 403, encoded, resultcode.ClassAuthFailure},
		"image for another call": {&capability.Operation{OperationName: "nexus_device_sim"}, 200, encoded, resultcode.ClassUnmapped},
	} {
		t.Run(name, func(t *testing.T) {
			if got := in.Interpret(context.Background(), conn, tc.op, tc.status, tc.body, false); got.Class != tc.want {
				t.Fatalf("class = %s, want %s", got.Class, tc.want)
			}
		})
	}
}

func TestChangesSIMByNameAndByPath(t *testing.T) {
	i := &Interpreter{}
	cases := []struct {
		name string
		op   *capability.Operation
		want bool
	}{
		{"catalogue name", &capability.Operation{OperationName: "nexus_subscriber_sim_change", PathTemplate: "/subscriber/sim_change"}, true},
		{"renamed operation, same path", &capability.Operation{OperationName: "swap", PathTemplate: "/v1/subscriber/sim_change/"}, true},
		{"first activation is not a change", &capability.Operation{OperationName: "nexus_subscriber_sim", PathTemplate: "/subscriber/sim"}, false},
		{"plan change", &capability.Operation{OperationName: "nexus_subscriber_plan_change", PathTemplate: "/subscriber/plan_change"}, false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		if got := i.ChangesSIM(c.op); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

func TestUnitSIMChangeLineIsTheCurrentSIM(t *testing.T) {
	i := &Interpreter{}
	m, c, ok := i.SIMChangeLine([]byte(`{"msisdn":"6465550100","iccid":"8901240187144820000","newIccid":"8901240187144829999"}`))
	if !ok || m != "6465550100" || c != "8901240187144820000" {
		t.Fatalf("%q %q %v", m, c, ok)
	}
	for _, body := range []string{`{"msisdn":"6465550100"}`, `{`, `{"msisdn":"1","msisdn":"2","iccid":"3"}`} {
		if _, _, ok := i.SIMChangeLine([]byte(body)); ok {
			t.Fatalf("read %s", body)
		}
	}
}

func TestUnitCancelsLineByNameAndByPath(t *testing.T) {
	i := &Interpreter{}
	for _, c := range []struct {
		name, path string
		want       bool
	}{
		{"nexus_subscriber_deactivate", "/subscriber/deactivate", true},
		{"nexus_subscriber_deactivate_batch", "/subscriber/deactivate/batch", true},
		{"renamed", "/v1/subscriber/deactivate/", true},
		{"renamed_batch", "/subscriber/deactivate/batch", true},
		{"nexus_subscriber_deactivate_batch_status", "/subscriber/deactivate/batch/id/{id}", false},
		{"nexus_subscriber_reactivate", "/subscriber/reactivate", false},
		{"nexus_subscriber_suspend", "/subscriber/suspend", false},
	} {
		if got := i.CancelsLine(&capability.Operation{OperationName: c.name, PathTemplate: c.path}); got != c.want {
			t.Errorf("%s %s: got %v", c.name, c.path, got)
		}
	}
	if i.CancelsLine(nil) {
		t.Error("nil operation")
	}
}

func TestUnitCancelledLinesNamesEveryLineOrNone(t *testing.T) {
	i := &Interpreter{}
	for body, want := range map[string]string{
		`{"msisdn":"6465550100","iccid":"8901"}`: "6465550100",
		`{"requestModel":[{"msisdn":"6465550100","iccid":"8901"},{"msisdn":" 6465550101 ","iccid":"8902"}]}`: "6465550100,6465550101",
		`{"requestModel":[{"msisdn":"6465550100"}],"msisdn":"6465550101"}`:                                   "6465550100,6465550101",
		`{"requestModel":[{"msisdn":"6465550100","iccid":"8901"},{"iccid":"8902"}]}`:                         "",
		`{"requestModel":[{"msisdn":"6465550100"}],"iccid":"8902"}`:                                          "",
		`{"iccid":"8901"}`:                              "",
		`{"requestModel":[]}`:                           "",
		`{"msisdn":"6465550100","MSISDN":"6465550101"}`: "",
		`{`: "",
		``:  "",
	} {
		got, ok := i.CancelledLines([]byte(body))
		if ok != (want != "") || (ok && strings.Join(got, ",") != want) {
			t.Errorf("%s: %v %v", body, got, ok)
		}
	}
}
