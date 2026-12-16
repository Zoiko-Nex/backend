package transatel

import (
	"context"
	"testing"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Suspend, reactivate and terminate, on bodies in the shape of the public spec
// (SuspendRequest, ReactivateRequest, TerminateRequest, ProvisioningResponse).

func changeReq() *pc.ServiceChangeRequest {
	return &pc.ServiceChangeRequest{
		Subscriber:     pc.SubscriberRef{ICCID: " 8944000000000000001 "},
		Reason:         "customer request",
		IdempotencyKey: "chg-1",
	}
}

func TestBuildLifecycle(t *testing.T) {
	for op, name := range map[pc.Operation]string{
		pc.OpSubscriberSuspend:   opSubscriberSuspendByICCID,
		pc.OpSubscriberRestore:   opSubscriberReactivateByICCID,
		pc.OpSubscriberTerminate: opSubscriberTerminateByICCID,
	} {
		t.Run(string(op), func(t *testing.T) {
			call, err := bound("conn-uk").Build(context.Background(), op, changeReq())
			if err != nil {
				t.Fatal(err)
			}
			if call.OperationName != name || call.PathParams["iccid"] != "8944000000000000001" {
				t.Errorf("got %s %v", call.OperationName, call.PathParams)
			}
			// No ratePlan (would change the plan) and no metadata (persists on
			// the subscriber).
			if string(call.Body) != `{}` || call.ContentType != "application/json" {
				t.Errorf("body/content-type = %s/%s", call.Body, call.ContentType)
			}
			if call.IdempotencyKey != "chg-1" {
				t.Errorf("idempotency key = %q", call.IdempotencyKey)
			}
		})
	}
}

func TestBuildLifecycleRefuses(t *testing.T) {
	cases := map[string]func(*pc.ServiceChangeRequest){
		"no ICCID":           func(r *pc.ServiceChangeRequest) { r.Subscriber = pc.SubscriberRef{MSISDN: "447700900001"} },
		"no reason":          func(r *pc.ServiceChangeRequest) { r.Reason = " " },
		"no idempotency key": func(r *pc.ServiceChangeRequest) { r.IdempotencyKey = "" },
		"no subscriber":      func(r *pc.ServiceChangeRequest) { r.Subscriber = pc.SubscriberRef{} },
	}
	for _, op := range []pc.Operation{pc.OpSubscriberSuspend, pc.OpSubscriberRestore, pc.OpSubscriberTerminate} {
		for name, mutate := range cases {
			t.Run(string(op)+"/"+name, func(t *testing.T) {
				req := changeReq()
				mutate(req)
				_, err := bound("conn-uk").Build(context.Background(), op, req)
				if e := pcErr(t, err); e.Code != pc.ErrCodeInvalidRequest {
					t.Errorf("code = %s, want INVALID_REQUEST", e.Code)
				}
			})
		}
		t.Run(string(op)+"/wrong type", func(t *testing.T) {
			_, err := bound("conn-uk").Build(context.Background(), op, activateReq())
			if e := pcErr(t, err); e.Code != pc.ErrCodeInvalidRequest {
				t.Errorf("code = %s", e.Code)
			}
		})
	}
}

func TestParseLifecycle(t *testing.T) {
	for _, op := range []pc.Operation{pc.OpSubscriberSuspend, pc.OpSubscriberRestore, pc.OpSubscriberTerminate} {
		t.Run(string(op), func(t *testing.T) {
			// Accepted is not done, whatever transactionStatus says.
			out, err := bound("conn-uk").Parse(context.Background(), op, 201, specBody(t, "activate_201.json"))
			if err != nil {
				t.Fatal(err)
			}
			r := out.(*pc.ProvisioningResult)
			if r.State != pc.ServicePending || r.Confirmed || r.ProviderReference == "" {
				t.Errorf("got %+v", r)
			}
			for _, c := range []struct {
				status int
				body   string
				want   pc.ErrorCode
			}{
				{409, `{"title":"CONFLICT","detail":"Another request is still pending on this SIM card"}`, pc.ErrCodeDeclined},
				{400, `{"title":"SUBSCRIBER_NOT_FOUND","detail":"Subscriber is unknown"}`, pc.ErrCodeNotFound},
				{403, `{"title":"INSUFFICIENT_PERMISSION"}`, pc.ErrCodeAuthentication},
				{500, ``, pc.ErrCodeOutcomeUnknown},
				{504, ``, pc.ErrCodeOutcomeUnknown},
			} {
				_, err := bound("conn-uk").Parse(context.Background(), op, c.status, []byte(c.body))
				if e := pcErr(t, err); e.Code != c.want {
					t.Errorf("HTTP %d: %s, want %s", c.status, e.Code, c.want)
				}
			}
		})
	}
}

// Terminate is a write that cannot be undone, so it must need an idempotency
// key like every other write.
func TestTerminateIsAWrite(t *testing.T) {
	if !pc.MutatesProvisioningState(pc.OpSubscriberTerminate) || !pc.IsProvisioning(pc.OpSubscriberTerminate) {
		t.Fatal("terminate must be a provisioning write")
	}
}
