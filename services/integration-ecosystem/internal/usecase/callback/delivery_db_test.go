package callback_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	callbackUC "zoikonex/integration-ecosystem/internal/usecase/callback"
)

func (h *harness) completion(t *testing.T, invID string) (outcome string, final bool) {
	t.Helper()
	if err := h.pool.QueryRow(h.ctx, `SELECT COALESCE(completed_outcome,''), completion_final
	    FROM integration.connector_invocations WHERE invocation_id = $1`, invID).Scan(&outcome, &final); err != nil {
		t.Fatal(err)
	}
	return outcome, final
}

func (h *harness) statuses(t *testing.T) []string {
	t.Helper()
	var out []string
	rows, err := h.pool.Query(h.ctx, `SELECT status FROM integration.provider_callbacks
	    WHERE connector_id = $1 ORDER BY received_at, callback_id`, h.connector)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

func (h *harness) count(t *testing.T, query string) int {
	t.Helper()
	var n int
	if err := h.pool.QueryRow(h.ctx, query, h.connector).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

const activationDone = `{"subscriber":{"msisdn":"2065550100","result":[{"result":"100","status":"SUCCESS"}]},
  "requestType":"ActivateSubscriber","partner-transaction-id":"ZNTESTTXNEARLY"}`

// A fast provider can call back before our ledger row exists. The notification
// waits, and the ledger write picks it up.
func TestCallbackBeforeItsInvocationIsAppliedWhenTheInvocationIsWritten(t *testing.T) {
	h := newHarness(t, nil)
	if r := h.send(activationDone, mvnoc, h.token); r.Status != http.StatusOK {
		t.Fatalf("early callback: %d", r.Status)
	}
	if got := h.statuses(t); len(got) != 1 || got[0] != domcb.StatusUnmatched {
		t.Fatalf("early callback stored as %v", got)
	}
	invID := h.pendingInvocation(t, "ZNTESTTXNEARLY")
	if err := h.uc.MatchPending(context.Background(), h.tenant, h.connector, "ZNTESTTXNEARLY"); err != nil {
		t.Fatal(err)
	}
	if outcome, final := h.completion(t, invID); outcome != invocation.OutcomeSuccess || !final {
		t.Fatalf("the waiting callback was not applied: %q final=%v", outcome, final)
	}
	if got := h.statuses(t); got[0] != domcb.StatusApplied {
		t.Fatalf("callback left %v", got)
	}
	if n := h.count(t, `SELECT COUNT(*) FROM integration.outbox WHERE aggregate_id = $1
	    AND event_type = 'integration.provider_callback.matched.v1'`); n != 1 {
		t.Fatalf("late match published %d events, want 1", n)
	}
}

// If the late match did not happen (the ledger write's match failed), the
// provider's redelivery applies the stored notification instead of being
// discarded as a duplicate.
func TestRedeliveryAppliesAStillUnmatchedCallback(t *testing.T) {
	h := newHarness(t, nil)
	h.send(activationDone, mvnoc, h.token)
	invID := h.pendingInvocation(t, "ZNTESTTXNEARLY")
	if r := h.send(activationDone, mvnoc, h.token); r.Status != http.StatusOK {
		t.Fatalf("redelivery: %d", r.Status)
	}
	if outcome, _ := h.completion(t, invID); outcome != invocation.OutcomeSuccess {
		t.Fatalf("redelivery did not apply the waiting callback: %q", outcome)
	}
	if n := h.count(t, `SELECT COUNT(*) FROM integration.provider_callbacks WHERE connector_id = $1`); n != 1 {
		t.Fatalf("redelivery stored %d rows, want 1", n)
	}
	if n := h.count(t, `SELECT delivery_count FROM integration.provider_callbacks WHERE connector_id = $1`); n != 2 {
		t.Fatalf("delivery count %d, want 2", n)
	}
}

const (
	portHeld = `{"subscriber":{"msisdn":"3466289060","result":[{"result":"GENS-0047",
	   "resultMsg":"1B-WORK_LOAD","status":"ResolutionRequired"}]},
	   "partner-transaction-id":"ZNTESTTXNHOLD","requestType":"PortinMsisdn"}`
	portDone = `{"subscriber":{"msisdn":"3466289060","result":[{"result":"100","status":"SUCCESS"}]},
	   "partner-transaction-id":"ZNTESTTXNHOLD","requestType":"PortinMsisdn"}`
)

// A port held for resolution is not finished: the success that follows under
// the same transaction id is the outcome. After a final word, a late hold
// changes nothing and says so.
func TestAHeldPortCanStillComplete(t *testing.T) {
	h := newHarness(t, nil)
	invID := h.pendingInvocation(t, "ZNTESTTXNHOLD")

	h.send(portHeld, mvnoc, h.token)
	if outcome, final := h.completion(t, invID); outcome != invocation.OutcomeProviderRejected || final {
		t.Fatalf("hold recorded as %q final=%v, want a non-final refusal", outcome, final)
	}
	h.send(portDone, mvnoc, h.token)
	if outcome, final := h.completion(t, invID); outcome != invocation.OutcomeSuccess || !final {
		t.Fatalf("the port's success did not replace the hold: %q final=%v", outcome, final)
	}

	stale := strings.Replace(portHeld, "1B-WORK_LOAD", "1C-NETWRK_SP_NOT_READY", 1)
	h.send(stale, mvnoc, h.token)
	if outcome, _ := h.completion(t, invID); outcome != invocation.OutcomeSuccess {
		t.Fatalf("a late hold overwrote the final outcome: %q", outcome)
	}
	want := []string{domcb.StatusApplied, domcb.StatusApplied, domcb.StatusSuperseded}
	if got := h.statuses(t); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("statuses %v, want %v", got, want)
	}
}

const swapToA = `{"msisdn":"9163066000","iccid":"8901240007138419284","imei":"868950000329739","requestType":"DeviceSwapNotification"}`

// A notification without a transaction or batch id can repeat byte for byte
// for real (a device swapped back). Only within the redelivery window is it a
// redelivery.
func TestIdenticalNotificationsAreRedeliveriesOnlyWithinTheWindow(t *testing.T) {
	h := newHarness(t, nil)
	h.send(swapToA, mvnoc, h.token)
	h.send(swapToA, mvnoc, h.token) // MVNOC retrying: same notification
	if n := h.count(t, `SELECT COUNT(*) FROM integration.provider_callbacks WHERE connector_id = $1`); n != 1 {
		t.Fatalf("redelivery within the window stored %d rows", n)
	}

	// Later, the subscriber swaps back to the same device.
	if _, err := h.pool.Exec(h.ctx, `UPDATE integration.provider_callbacks
	    SET received_at = received_at - interval '1 hour' WHERE connector_id = $1`, h.connector); err != nil {
		t.Fatal(err)
	}
	h.send(swapToA, mvnoc, h.token)
	if n := h.count(t, `SELECT COUNT(*) FROM integration.provider_callbacks WHERE connector_id = $1`); n != 2 {
		t.Fatalf("a genuine repeat outside the window was dropped: %d rows", n)
	}
	if n := h.count(t, `SELECT COUNT(*) FROM integration.outbox WHERE aggregate_id = $1
	    AND event_type = 'integration.nexus.device_swap.received.v1'`); n != 2 {
		t.Fatalf("published %d device-swap events, want 2", n)
	}

	// The window is the endpoint's, not the code's.
	window := 7200
	if _, err := h.uc.UpdateEndpoint(h.ctx, h.connector, h.endpoint, "ops", domcb.SettingsPatch{
		RedeliveryWindow: durationPtr(window)}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.pool.Exec(h.ctx, `UPDATE integration.provider_callbacks
	    SET received_at = received_at - interval '1 hour' WHERE connector_id = $1`, h.connector); err != nil {
		t.Fatal(err)
	}
	h.send(swapToA, mvnoc, h.token)
	if n := h.count(t, `SELECT COUNT(*) FROM integration.provider_callbacks WHERE connector_id = $1`); n != 2 {
		t.Fatalf("with a two-hour window an hour-old delivery should be a redelivery: %d rows", n)
	}
}

// A carrier asking again after a delay is asked and answered again; each
// answer is on the record.
func TestEveryPortOutValidationIsRecorded(t *testing.T) {
	h := newHarness(t, nil)
	for range 2 {
		if code := portOutCode(t, h.send(portOut, mvnoc, h.token)); code != "6H" {
			t.Fatalf("answered %q", code)
		}
	}
	if n := h.count(t, `SELECT COUNT(*) FROM integration.provider_callbacks WHERE connector_id = $1 AND status = 'ANSWERED'`); n != 2 {
		t.Fatalf("%d answers recorded, want 2", n)
	}
	if n := h.count(t, `SELECT COUNT(*) FROM integration.outbox WHERE aggregate_id = $1
	    AND event_type = 'integration.nexus.port_out_validation.received.v1'`); n != 2 {
		t.Fatalf("%d answers published, want 2", n)
	}
}

type failingRecord struct{ domcb.Repository }

func (failingRecord) Record(context.Context, *domcb.Received, domcb.Dedup) (*domcb.Received, error) {
	return nil, errors.New("database unavailable")
}

// Releasing a number leaves a record or does not happen.
func TestPortOutApprovalThatCannotBeRecordedIsNotGiven(t *testing.T) {
	h := newHarness(t, nil)
	uc := h.usecase(failingRecord{h.repo}, &fixedValidator{code: "7A"})
	r := uc.Receive(context.Background(), callbackInbound(h, portOut))
	if code := portOutCode(t, r); code != "6H" {
		t.Fatalf("approval given without a record: %q", code)
	}
}

// What is stored of a port-out validation and an SMS reply.
func TestStoredNotificationsKeepOnlyWhatIsNeeded(t *testing.T) {
	h := newHarness(t, nil)
	h.send(portOut, mvnoc, h.token)
	h.send(`{"msisdn":"4158089000","shortCode":"1119","smsText":"YES","requestType":"SMSReplyNotification"}`, mvnoc, h.token)
	var stored, events string
	_ = h.pool.QueryRow(h.ctx, `SELECT string_agg(payload_json::text, ' ') FROM integration.provider_callbacks WHERE connector_id = $1`, h.connector).Scan(&stored)
	_ = h.pool.QueryRow(h.ctx, `SELECT string_agg(payload_json, ' ') FROM integration.outbox WHERE aggregate_id = $1`, h.connector).Scan(&events)
	for _, secret := range []string{"9710", "1067387", "FRANK", "BANDERA", "91763", `"YES"`} {
		if strings.Contains(stored, secret) {
			t.Errorf("%s stored", secret)
		}
		if strings.Contains(events, secret) {
			t.Errorf("%s published", secret)
		}
	}
	if !strings.Contains(stored, "smsTextSha256") {
		t.Errorf("the SMS reply kept no digest of its text: %s", stored)
	}
}

func TestMalformedEndpointIDIsNotFound(t *testing.T) {
	h := newHarness(t, nil)
	in := callbackInbound(h, swapToA)
	in.EndpointID = "not-a-uuid"
	if r := h.uc.Receive(context.Background(), in); r.Status != http.StatusNotFound {
		t.Fatalf("malformed endpoint id: %d", r.Status)
	}
}

// A retried create must not retire the URL MVNOC holds; a rotation keeps the
// settings it does not change.
func TestEndpointRotationIsExplicitAndKeepsSettings(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.uc.CreateEndpoint(h.ctx, h.connector, "ops", domcb.SettingsPatch{}, false); !errors.Is(err, domcb.ErrEndpointExists) {
		t.Fatalf("second create without rotate: %v", err)
	}
	if r := h.send(swapToA, mvnoc, h.token); r.Status != http.StatusOK {
		t.Fatalf("the original URL stopped working: %d", r.Status)
	}
	rotated, err := h.uc.CreateEndpoint(h.ctx, h.connector, "ops", domcb.SettingsPatch{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := rotated.Endpoint.AllowedSourceCIDRs; len(got) != 1 || got[0] != "203.0.113.0/24" {
		t.Fatalf("rotation dropped the allowlist: %v", got)
	}
	if r := h.send(swapToA, mvnoc, h.token); r.Status != http.StatusNotFound {
		t.Fatalf("the retired URL still works: %d", r.Status)
	}
}

func durationPtr(seconds int) *time.Duration {
	d := time.Duration(seconds) * time.Second
	return &d
}

func callbackInbound(h *harness, body string) callbackUC.Inbound {
	return callbackUC.Inbound{EndpointID: h.endpoint, Token: h.token, Source: mvnoc, Body: []byte(body)}
}
