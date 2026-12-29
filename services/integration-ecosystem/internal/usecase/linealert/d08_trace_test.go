package linealert

// D08 event traces for alert delivery (Closure 04 C04-01): from the queued
// alert to the SMS sent through the carrier, on a test clock. Covers the
// internal 60 second target, failed delivery, an unknown carrier answer, a
// missing alert setup and a stopped sender. A failed or unknown alert is never
// resent (a duplicate SMS is visible to the customer); it opens an incident
// so the customer is told another way. Write the traces with D08_TRACE_DIR set.

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/invocation"
	dom "zoikonex/integration-ecosystem/internal/domain/linealert"
	"zoikonex/integration-ecosystem/internal/testsupport/d08trace"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

// traceRepo is memRepo with queue times and the overdue rule.
type traceRepo struct {
	*memRepo
	clk *clock
	tr  *d08trace.Trace
}

func (r *traceRepo) Enqueue(ctx context.Context, a *dom.Alert) (bool, error) {
	a.CreatedAt = r.clk.now()
	ok, err := r.memRepo.Enqueue(ctx, a)
	if ok {
		r.tr.Add("customer alert queued", a.RequestType+" "+a.Decision+", line ending "+a.MSISDNLast4)
	}
	return ok, err
}

func (r *traceRepo) Finish(ctx context.Context, id, status, inv, detail string, at time.Time) error {
	r.tr.Add("alert finished", status+" "+detail)
	return r.memRepo.Finish(ctx, id, status, inv, detail, at)
}

func (r *traceRepo) Overdue(_ context.Context, before time.Time) ([]dom.Alert, error) {
	var out []dom.Alert
	for _, a := range r.alerts {
		if a.Status == dom.StatusPending && a.CreatedAt.Before(before) {
			out = append(out, a)
		}
	}
	return out, nil
}

type traceGateway struct {
	res *invocationUC.Result
	tr  *d08trace.Trace
}

func (g *traceGateway) Invoke(_ context.Context, req invocationUC.Request) (*invocationUC.Result, error) {
	g.tr.Add("SMS sent to the carrier", req.Operation)
	g.tr.Add("carrier answered", strings.TrimSpace(g.res.Outcome+" "+g.res.ProviderMessage))
	return g.res, nil
}

type traceIncidents struct{ tr *d08trace.Trace }

func (i *traceIncidents) RaiseIncidentOnce(_ context.Context, _, _, _, title, _ string) (bool, error) {
	i.tr.Add("incident opened", title)
	return true, nil
}

func TestD08TraceAlertDelivery(t *testing.T) {
	ok := &invocationUC.Result{Outcome: invocation.OutcomeSuccess, InvocationID: "inv-1"}
	cases := []struct {
		name     string
		flow     string
		res      *invocationUC.Result
		settings *dom.Settings
		wait     time.Duration // queued to the sender's run
		want     string
		incident bool
	}{
		{"port-out alert delivered", dom.TypePortOut, ok, settings(), 5 * time.Second, dom.StatusSent, false},
		{"SIM-change alert delivered", dom.TypeSIMChange, ok, settings(), 5 * time.Second, dom.StatusSent, false},
		{"carrier refuses the SMS", dom.TypeSIMChange, &invocationUC.Result{Outcome: invocation.OutcomeProviderError, ProviderMessage: "(simulated refusal)", InvocationID: "inv-2"}, settings(), 5 * time.Second, dom.StatusFailed, true},
		{"carrier answer unknown (timeout)", dom.TypePortOut, &invocationUC.Result{Outcome: invocation.OutcomeTimeout, InvocationID: "inv-3"}, settings(), 5 * time.Second, dom.StatusUnknown, true},
		{"alert setup missing (no service grade yet)", dom.TypePortOut, ok, nil, 5 * time.Second, dom.StatusFailed, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clk := &clock{t: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)}
			tr := d08trace.StartAt("ALERT_DELIVERY", c.name, clk.t, clk.now)
			repo := &traceRepo{memRepo: &memRepo{finished: map[string]string{}, settings: c.settings}, clk: clk, tr: tr}
			q := NewQueue(repo)
			tr.Add("request received", c.flow+" for the line ending 0100")
			if err := q.Enqueue(context.Background(), QueueInput{TenantID: "tenant-1", ConnectorID: "conn-1", RequestType: c.flow,
				SourceRef: "req-1", Decision: decisionFor(c.flow), MSISDN: "6465550100", ICCID: "8901240187144820000"}); err != nil {
				t.Fatal(err)
			}
			s := NewSender(repo, &traceGateway{res: c.res, tr: tr}, &traceIncidents{tr: tr}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			s.now = clk.now
			clk.advance(c.wait)
			s.RunOnce(context.Background())
			// The next run never resends a finished alert.
			clk.advance(5 * time.Second)
			s.RunOnce(context.Background())

			if repo.finished["alert-req-1"] != c.want {
				t.Fatalf("finished %v, want %s", repo.finished, c.want)
			}
			n := 0
			for _, st := range tr.Steps() {
				if st.Name == "SMS sent to the carrier" {
					n++
				}
			}
			if c.settings != nil && n != 1 {
				t.Fatalf("SMS sent %d times, want exactly once", n)
			}
			if c.settings == nil && n != 0 {
				t.Fatal("an SMS was sent without the alert setup")
			}
			if c.incident {
				tr.RequireOrder(t, "customer alert queued", "alert finished", "incident opened")
			} else {
				tr.RequireAbsent(t, "incident opened")
				if d := tr.Between("customer alert queued", "SMS sent to the carrier"); d < 0 || d > dom.DispatchTarget {
					t.Fatalf("dispatched after %s, target %s", d, dom.DispatchTarget)
				}
			}
			if a := repo.alerts[0]; a.MSISDN != "" || a.ICCID != "" {
				t.Fatal("the full number and ICCID must be cleared once the alert is finished")
			}
			tr.Write(t, c.want)
		})
	}
}

// The sender is stopped: the alert is still queued after 60 seconds, and an
// incident is opened so the customer can be told another way.
func TestD08TraceAlertOverdue(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)}
	tr := d08trace.StartAt("ALERT_DELIVERY", "SIM-change alert not sent within 60 seconds (sender stopped)", clk.t, clk.now)
	repo := &traceRepo{memRepo: &memRepo{finished: map[string]string{}, settings: settings()}, clk: clk, tr: tr}
	tr.Add("request received", "SIM change for the line ending 0100")
	if err := NewQueue(repo).AlertSIMChange(context.Background(), "tenant-1", "", "conn-1", "req-1", "ALLOWED", "6465550100", "8901240187144820000"); err != nil {
		t.Fatal(err)
	}
	clk.advance(61 * time.Second)
	tr.Add("sender resumes", "after 61 s")
	s := NewSender(repo, &traceGateway{res: &invocationUC.Result{Outcome: invocation.OutcomeSuccess}, tr: tr}, &traceIncidents{tr: tr},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.now = clk.now
	s.RunOnce(context.Background())
	tr.RequireOrder(t, "customer alert queued", "incident opened", "SMS sent to the carrier")
	tr.Write(t, "incident opened, then sent late")
}

// decisionFor is the answer an alert is queued with: a port-out code, or the
// SIM-change check result.
func decisionFor(flow string) string {
	if flow == dom.TypePortOut {
		return "7A"
	}
	return "ALLOWED"
}
