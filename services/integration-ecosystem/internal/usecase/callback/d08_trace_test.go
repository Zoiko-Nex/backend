package callback_test

// D08 event traces for port-out requests (Closure 04 C04-01). A port-out
// validation is always carrier-originated: MVNO-C asks, ZoikoNex answers, and
// only then can the carrier act. Each trace shows that the customer alert is
// queued before the answer leaves, for every outcome, and that a number is
// never released without its alert. Write the traces with D08_TRACE_DIR set.

import (
	"context"
	"errors"
	"strings"
	"testing"

	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
	"zoikonex/integration-ecosystem/internal/domain/linealert"
	"zoikonex/integration-ecosystem/internal/testsupport/d08trace"
)

// traceValidator stands in for customer-account's answer.
type traceValidator struct {
	code string
	err  error
	tr   *d08trace.Trace
}

func (v *traceValidator) ValidatePortOut(_ context.Context, req domcb.PortOutRequest) (string, error) {
	v.tr.Add("line protection asked", "customer-account checks lock, account number, PIN and ZIP for the line ending "+last4(req.MSISDN))
	if v.err != nil {
		v.tr.Add("line protection unavailable", v.err.Error())
		return "", v.err
	}
	v.tr.Add("line protection answered", v.code)
	return v.code, nil
}

// traceAlerts stands in for the alert queue.
type traceAlerts struct {
	err error
	tr  *d08trace.Trace
}

func (a *traceAlerts) AlertPortOut(_ context.Context, _, _, _, decision, msisdn, _ string) error {
	if a.err != nil {
		a.tr.Add("customer alert not queued", a.err.Error())
		return a.err
	}
	a.tr.Add("customer alert queued", "SMS to the line ending "+last4(msisdn)+", request answered "+decision)
	return nil
}

func last4(s string) string {
	if len(s) < 4 {
		return s
	}
	return s[len(s)-4:]
}

func answerCode(body []byte) string {
	for _, c := range []string{"7A", "6H", "6P", "6D", "8A", "8C", "8D"} {
		if strings.Contains(string(body), `"`+c+`"`) {
			return c
		}
	}
	return "?"
}

func TestD08TracePortOut(t *testing.T) {
	cases := []struct {
		name     string
		code     string
		valErr   error
		alertErr error
		want     string
		alerted  bool
	}{
		{"lawful port, details match", domcb.PortOutApproved, nil, nil, "7A", true},
		{"port-out lock on", "6P", nil, nil, "6P", true},
		{"wrong PIN (failed authentication)", "8C", nil, nil, "8C", true},
		{"wrong account number (unauthorised request)", "8A", nil, nil, "8A", true},
		{"number not held by ZoikoNex", "6H", nil, nil, "6H", true},
		{"line protection unavailable", "", errors.New("customer-account did not answer"), nil, "6H", true},
		{"alert cannot be queued for a lawful port", domcb.PortOutApproved, nil, errors.New("database down"), "6H", false},
		{"request does not name the line", domcb.PortOutApproved, nil, linealert.ErrNoLine, "7A", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := d08trace.Start("PORT_OUT", c.name)
			h := newUnit(t, &traceValidator{code: c.code, err: c.valErr, tr: tr})
			h.uc.WithPortOutAlerts(&traceAlerts{err: c.alertErr, tr: tr})
			e := h.addEndpoint(unitToken)

			tr.Add("request received", "MVNO-C PortoutValidation for the line ending 4000 (carrier-originated)")
			r := h.send(e, unitPortOut)
			got := answerCode(r.Body)
			tr.Add("answer returned to the carrier", got)
			if got == domcb.PortOutApproved {
				tr.Add("carrier may complete the port", "only after the 7A answer")
			} else {
				tr.Add("carrier holds or refuses the port", got)
			}

			if got != c.want {
				t.Fatalf("answered %s, want %s", got, c.want)
			}
			if c.alerted {
				tr.RequireOrder(t, "request received", "customer alert queued", "answer returned to the carrier")
			} else {
				tr.RequireAbsent(t, "customer alert queued")
			}
			if got == domcb.PortOutApproved && !c.alerted && !errors.Is(c.alertErr, linealert.ErrNoLine) {
				t.Fatal("a number was released without its customer alert")
			}
			if strings.Contains(string(r.Body), "9710") {
				t.Fatal("the port-out password was echoed")
			}
			tr.Write(t, "answered "+got)
		})
	}
}

// The carrier asks again after a hold: that is a new request and is alerted
// again; a redelivery of the same request is not.
func TestD08TracePortOutAskedAgain(t *testing.T) {
	tr := d08trace.Start("PORT_OUT", "carrier asks again after a hold")
	h := newUnit(t, &traceValidator{code: "6H", tr: tr})
	alerts := &traceAlerts{tr: tr}
	h.uc.WithPortOutAlerts(alerts)
	e := h.addEndpoint(unitToken)
	for i := 0; i < 2; i++ {
		tr.Add("request received", "MVNO-C PortoutValidation, attempt "+string(rune('1'+i)))
		tr.Add("answer returned to the carrier", answerCode(h.send(e, unitPortOut).Body))
	}
	n := 0
	for _, s := range tr.Steps() {
		if s.Name == "customer alert queued" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("alerts queued %d, want one per request", n)
	}
	tr.Write(t, "each request alerted once")
}
