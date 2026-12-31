package providergateway

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

func change(c pc.LineChange) *pc.LineChangeRequest {
	r := &pc.LineChangeRequest{Change: c, Subscriber: pc.SubscriberRef{MSISDN: actMSISDN, ICCID: actICCID}, Reason: "asked by the customer", IdempotencyKey: actKey}
	switch c {
	case pc.LineChangeSIM:
		r.NewICCID = otherICCID
	case pc.LineChangePlan:
		r.PlanReference = "zm-unlimited"
	case pc.LineChangeNumber:
		r.PostalCode = "10001"
	}
	return r
}

func TestChangeLineSendsTheCarriersOwnRequestOnce(t *testing.T) {
	pair := `"iccid":"` + actICCID + `","msisdn":"` + actMSISDN + `"`
	for c, want := range map[pc.LineChange][2]string{
		pc.LineSuspend:    {"nexus_subscriber_suspend", "{" + pair + "}"},
		pc.LineRestore:    {"nexus_subscriber_restore", "{" + pair + "}"},
		pc.LineTerminate:  {"nexus_subscriber_deactivate", "{" + pair + "}"},
		pc.LineChangeSIM:  {"nexus_subscriber_sim_change", "{" + pair + `,"newIccid":"` + otherICCID + `"}`},
		pc.LineChangePlan: {"nexus_subscriber_plan_change", "{" + pair + `,"newPlanId":"ZM_PLAN_1"}`},

		pc.LineChangeNumber: {"nexus_subscriber_msisdn_change", "{" + pair + `,"newZip":"10001"}`},
	} {
		// Answered as done at once: still only accepted. UAT on production too.
		for _, rows := range [][]connector.Connector{brandConnectors(),
			{nexusConnector(connZM, tenantZM, connector.StatusSandbox, guardrail.UATProductionTestSubscribers)}} {
			h := newActivationHarness(t, rows, scripted{res: interpreted(`{"result":[{"result":"100"}],"status":"SUSPEND"}`, "SUCCESS", "100", "")})
			res, err := h.gw.ChangeLine(ctxFor(tenantZM), change(c))
			if err != nil {
				t.Fatalf("%s: %v", c, err)
			}
			if r := res.Response.(*pc.ProvisioningResult); r.Confirmed || r.State != pc.ServicePending {
				t.Errorf("%s: %+v", c, r)
			}
			if got := h.invoker.gotRequests; len(got) != 1 || got[0].Operation != want[0] || string(got[0].Body) != want[1] || got[0].IdempotencyKey != actKey {
				t.Errorf("%s: sent %+v", c, got)
			}
		}
	}
}

func TestChangeLineRefusesBeforeSending(t *testing.T) {
	h := newActivationHarness(t, brandConnectors())
	for name, edit := range map[string]func(*pc.LineChangeRequest){
		"no number":          func(r *pc.LineChangeRequest) { r.Subscriber.MSISDN = "" },
		"no SIM":             func(r *pc.LineChangeRequest) { r.Subscriber.ICCID = "" },
		"no reason":          func(r *pc.LineChangeRequest) { r.Reason = " " },
		"no key":             func(r *pc.LineChangeRequest) { r.IdempotencyKey = "" },
		"unknown change":     func(r *pc.LineChangeRequest) { r.Change = "PORT" },
		"no new SIM":         func(r *pc.LineChangeRequest) { r.Change = pc.LineChangeSIM },
		"the same SIM":       func(r *pc.LineChangeRequest) { r.Change, r.NewICCID = pc.LineChangeSIM, actICCID },
		"SIM on a suspend":   func(r *pc.LineChangeRequest) { r.NewICCID = otherICCID },
		"no area":            func(r *pc.LineChangeRequest) { r.Change = pc.LineChangeNumber },
		"not a US area":      func(r *pc.LineChangeRequest) { r.Change, r.PostalCode = pc.LineChangeNumber, "SW1A" },
		"area on a suspend":  func(r *pc.LineChangeRequest) { r.PostalCode = "10001" },
		"no plan":            func(r *pc.LineChangeRequest) { r.Change = pc.LineChangePlan },
		"internal SKU":       func(r *pc.LineChangeRequest) { r.Change, r.PlanReference = pc.LineChangePlan, "dxt0001" },
		"other brand's plan": func(r *pc.LineChangeRequest) { r.Change, r.PlanReference = pc.LineChangePlan, "dx-unlimited" },
	} {
		r := change(pc.LineSuspend)
		edit(r)
		_, err := h.gw.ChangeLine(ctxFor(tenantZM), r)
		var e *pc.Error
		if !errors.As(err, &e) || e.Code != pc.ErrCodeInvalidRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(h.invoker.gotRequests) != 0 {
		t.Error("a refused change was sent")
	}
}

func TestALockedLineIsADefiniteRefusal(t *testing.T) {
	for cause, want := range map[error]pc.ErrorCode{
		invocationUC.ErrSIMChangeDenied:              pc.ErrCodeDeclined,
		invocationUC.ErrCancellationDenied:           pc.ErrCodeDeclined,
		invocationUC.ErrManualChangeOpen:             pc.ErrCodeDeclined,
		invocationUC.ErrSIMChangeUnverifiable:        pc.ErrCodeInvalidRequest,
		invocationUC.ErrCancellationCheckUnavailable: pc.ErrCodeProviderUnavailable,
		invocationUC.ErrSIMChangeAlertUnavailable:    pc.ErrCodeProviderUnavailable,
	} {
		h := newActivationHarness(t, brandConnectors(), scripted{res: &invocationUC.Result{Outcome: invocation.OutcomeRejected}, err: fmt.Errorf("%w: x", cause)})
		_, err := h.gw.ChangeLine(ctxFor(tenantZM), change(pc.LineChangeSIM))
		assertCode(t, err, want)
		if !strings.Contains(err.Error(), "nothing was sent") {
			t.Errorf("%v: %v", cause, err)
		}
	}
}

func TestLineChangeStatusIsConfirmedOnlyByAReadThatShowsIt(t *testing.T) {
	line := func(iccid, msisdn, state, plan string) string {
		return `{"result":[{"result":"100"}],"msisdn":"` + msisdn + `","iccid":"` + iccid + `","nexusSubscriberStatus":"` + state + `","planId":"` + plan + `"}`
	}
	for name, c := range map[string]struct {
		change pc.LineChange
		read   string
		want   pc.ActivationStatusCode
	}{
		"suspended":              {pc.LineSuspend, line(actICCID, actMSISDN, "SUSPEND", ""), pc.ActivationConfirmed},
		"still active":           {pc.LineSuspend, line(actICCID, actMSISDN, "ACTIVE", ""), pc.ActivationPending},
		"restored":               {pc.LineRestore, line(actICCID, actMSISDN, "ACTIVE", ""), pc.ActivationConfirmed},
		"turned off":             {pc.LineTerminate, line(actICCID, actMSISDN, "DEACTIVATED", ""), pc.ActivationConfirmed},
		"only suspended":         {pc.LineTerminate, line(actICCID, actMSISDN, "SUSPEND", ""), pc.ActivationPending},
		"new SIM":                {pc.LineChangeSIM, line(otherICCID, "1"+actMSISDN, "ACTIVE", ""), pc.ActivationConfirmed},
		"new SIM, other number":  {pc.LineChangeSIM, line(otherICCID, "2065550999", "ACTIVE", ""), pc.ActivationPending},
		"the old SIM":            {pc.LineChangeSIM, line(actICCID, actMSISDN, "ACTIVE", ""), pc.ActivationPending},
		"new SIM not named":      {pc.LineChangeSIM, line("", actMSISDN, "ACTIVE", ""), pc.ActivationPending},
		"another line suspended": {pc.LineSuspend, line(otherICCID, actMSISDN, "SUSPEND", ""), pc.ActivationPending},
		"plan not mapped back":   {pc.LineChangePlan, line(actICCID, actMSISDN, "ACTIVE", "OTHER"), pc.ActivationPending},
		"new number":             {pc.LineChangeNumber, line(actICCID, "2065550999", "ACTIVE", ""), pc.ActivationConfirmed},
		"still the old number":   {pc.LineChangeNumber, line(actICCID, "1"+actMSISDN, "ACTIVE", ""), pc.ActivationPending},
		"a SIM not named":        {pc.LineChangeNumber, line("", "2065550999", "ACTIVE", ""), pc.ActivationPending},
		"new plan":               {pc.LineChangePlan, line(actICCID, actMSISDN, "ACTIVE", "ZM_PLAN_1"), pc.ActivationConfirmed},
	} {
		h := newActivationHarness(t, brandConnectors(), scripted{res: interpreted(c.read, "SUCCESS", "100", "")})
		h.record(tenantZM, connZM, &invocation.Operation{ConnectorID: connZM, ClaimState: invocation.KeyCompleted, Outcome: invocation.OutcomeSuccess, ClaimedAt: time.Now()})
		r := change(c.change)
		got, err := h.gw.LineChangeStatus(ctxFor(tenantZM), &pc.LineChangeStatusRequest{Change: r.Change, Subscriber: r.Subscriber,
			NewICCID: r.NewICCID, PlanReference: r.PlanReference, PostalCode: r.PostalCode, IdempotencyKey: actKey})
		number := ""
		if name == "new number" {
			number = "2065550999"
		}
		if err != nil || got.Status != c.want || got.MSISDN != number {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	// Never sent: a line that happens to be in that state proves nothing.
	h := newActivationHarness(t, brandConnectors())
	got, err := h.gw.LineChangeStatus(ctxFor(tenantZM), &pc.LineChangeStatusRequest{Change: pc.LineSuspend,
		Subscriber: change(pc.LineSuspend).Subscriber, IdempotencyKey: actKey})
	if err != nil || got.Status != pc.ActivationNotSent {
		t.Errorf("not sent: %+v, %v", got, err)
	}
}

func TestESIMCodeIsReadAsAPicture(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("\x00", 32))
	for body, ok := range map[string]bool{base64.StdEncoding.EncodeToString(png): true, `{"resultCode":{"code":"00"}}`: false} {
		h := newActivationHarness(t, brandConnectors(), scripted{res: interpreted(body, "SUCCESS", "", "")})
		res, err := h.gw.GetESIMCode(ctxFor(tenantZM), &pc.ESIMCodeRequest{ICCID: actICCID})
		if (err == nil) != ok {
			t.Fatalf("%s: %v", body, err)
		}
		if got := h.invoker.gotRequests[0]; got.Operation != "nexus_esim_qr" || string(got.Body) != `{"iccid":"`+actICCID+`","outputFileBase64Flag":"B"}` {
			t.Errorf("sent %+v", got)
		}
		if ok {
			if c := res.Response.(*pc.ESIMCode); c.MediaType != "image/png" || string(c.Image) != string(png) {
				t.Errorf("read %+v", c)
			}
		}
	}
}
