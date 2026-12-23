package linealert

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	dom "zoikonex/integration-ecosystem/internal/domain/linealert"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

type memRepo struct {
	alerts   []dom.Alert
	settings *dom.Settings
	finished map[string]string
}

func (m *memRepo) Enqueue(_ context.Context, a *dom.Alert) (bool, error) {
	for _, x := range m.alerts {
		if x.ConnectorID == a.ConnectorID && x.RequestType == a.RequestType && x.SourceRef == a.SourceRef {
			return false, nil
		}
	}
	a.AlertID, a.Status = "alert-"+a.SourceRef, dom.StatusPending
	m.alerts = append(m.alerts, *a)
	return true, nil
}
func (m *memRepo) Claim(_ context.Context, limit int) ([]dom.Alert, error) {
	var out []dom.Alert
	for i := range m.alerts {
		if m.alerts[i].Status == dom.StatusPending && len(out) < limit {
			m.alerts[i].Status = dom.StatusSending
			out = append(out, m.alerts[i])
		}
	}
	return out, nil
}
func (m *memRepo) Finish(_ context.Context, id, status, _, _ string, _ time.Time) error {
	m.finished[id] = status
	for i := range m.alerts {
		if m.alerts[i].AlertID == id {
			m.alerts[i].Status, m.alerts[i].MSISDN, m.alerts[i].ICCID = status, "", ""
		}
	}
	return nil
}
func (m *memRepo) Abandoned(context.Context, time.Time) ([]dom.Alert, error) { return nil, nil }
func (m *memRepo) Overdue(context.Context, time.Time) ([]dom.Alert, error)   { return nil, nil }
func (m *memRepo) List(context.Context, string, string, int) ([]dom.Alert, error) {
	return m.alerts, nil
}
func (m *memRepo) GetSettings(context.Context, string) (*dom.Settings, error) {
	if m.settings == nil {
		return nil, dom.ErrNoSettings
	}
	return m.settings, nil
}
func (m *memRepo) PutSettings(_ context.Context, s *dom.Settings) error { m.settings = s; return nil }

type fakeGateway struct {
	res   *invocationUC.Result
	err   error
	calls []invocationUC.Request
	tenat []string
}

func (g *fakeGateway) Invoke(ctx context.Context, req invocationUC.Request) (*invocationUC.Result, error) {
	g.calls = append(g.calls, req)
	g.tenat = append(g.tenat, postgres.GetTenantID(ctx))
	return g.res, g.err
}

type fakeIncidents struct{ titles []string }

func (f *fakeIncidents) RaiseIncidentOnce(_ context.Context, _, _, _, title, _ string) (bool, error) {
	f.titles = append(f.titles, title)
	return true, nil
}

func settings() *dom.Settings {
	return &dom.Settings{ServiceGrade: "SG1", Language: "ENGL",
		PortOutMessage: "Port-out request for your number ending {last4}.", SIMChangeMessage: "SIM change request for {last4}."}
}

func queued(t *testing.T, repo *memRepo) {
	t.Helper()
	q := NewQueue(repo)
	if err := q.AlertSIMChange(context.Background(), "tenant-1", "", "conn-1", "key-1", "ALLOWED", "+1 646 555 0100", "8901240187144820000"); err != nil {
		t.Fatal(err)
	}
	// The same request again is the same alert.
	if err := q.AlertSIMChange(context.Background(), "tenant-1", "", "conn-1", "key-1", "ALLOWED", "6465550100", "8901240187144820000"); err != nil {
		t.Fatal(err)
	}
	if len(repo.alerts) != 1 || repo.alerts[0].MSISDN != "6465550100" || repo.alerts[0].MSISDNLast4 != "0100" {
		t.Fatalf("queued %+v", repo.alerts)
	}
}

func run(repo *memRepo, gw *fakeGateway, inc *fakeIncidents) {
	NewSender(repo, gw, inc, slog.New(slog.NewTextHandler(io.Discard, nil))).RunOnce(context.Background())
}

func TestUnitAlertIsSentOnceThroughTheCarrier(t *testing.T) {
	repo := &memRepo{settings: settings(), finished: map[string]string{}}
	queued(t, repo)
	gw := &fakeGateway{res: &invocationUC.Result{InvocationID: "inv-1", Outcome: invocation.OutcomeSuccess}}
	inc := &fakeIncidents{}
	run(repo, gw, inc)
	run(repo, gw, inc)
	if len(gw.calls) != 1 {
		t.Fatalf("carrier calls %d, want 1", len(gw.calls))
	}
	c := gw.calls[0]
	var body map[string]string
	_ = json.Unmarshal(c.Body, &body)
	if c.Operation != SMSOperation || c.ConnectorID != "conn-1" || c.IdempotencyKey != "" || gw.tenat[0] != "tenant-1" ||
		body["msisdn"] != "6465550100" || body["iccid"] != "8901240187144820000" || body["serviceGrade"] != "SG1" ||
		body["language"] != "ENGL" || body["message"] != "SIM change request for 0100." {
		t.Fatalf("call %+v body %v tenant %v", c, body, gw.tenat)
	}
	if repo.finished["alert-key-1"] != dom.StatusSent || repo.alerts[0].MSISDN != "" || len(inc.titles) != 0 {
		t.Fatalf("finished %v alert %+v incidents %v", repo.finished, repo.alerts[0], inc.titles)
	}
}

func TestUnitAlertThatIsNotSentOpensAnIncident(t *testing.T) {
	cases := []struct {
		name     string
		settings *dom.Settings
		res      *invocationUC.Result
		err      error
		want     string
	}{
		{"no settings", nil, nil, nil, dom.StatusFailed},
		{"carrier refused", settings(), &invocationUC.Result{Outcome: invocation.OutcomeProviderRejected, ProviderCode: "GENS-0013"}, nil, dom.StatusFailed},
		{"timeout is not resent", settings(), &invocationUC.Result{Outcome: invocation.OutcomeTimeout}, nil, dom.StatusUnknown},
		{"gateway refused", settings(), nil, errors.New("operation not registered"), dom.StatusFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := &memRepo{settings: c.settings, finished: map[string]string{}}
			queued(t, repo)
			gw := &fakeGateway{res: c.res, err: c.err}
			inc := &fakeIncidents{}
			run(repo, gw, inc)
			run(repo, gw, inc)
			if repo.finished["alert-key-1"] != c.want || len(inc.titles) != 1 {
				t.Fatalf("status %v incidents %v", repo.finished, inc.titles)
			}
			if len(gw.calls) > 1 {
				t.Fatalf("an alert was sent %d times", len(gw.calls))
			}
		})
	}
}

func TestUnitAnAlertNeedsTheLine(t *testing.T) {
	q := NewQueue(&memRepo{finished: map[string]string{}})
	if err := q.AlertPortOut(context.Background(), "t", "c", "cb", "7A", "6465550100", ""); !errors.Is(err, dom.ErrNoLine) {
		t.Fatalf("no ICCID: %v", err)
	}
	if err := q.Enqueue(context.Background(), QueueInput{RequestType: "OTHER"}); !errors.Is(err, dom.ErrInvalidType) {
		t.Fatalf("bad type: %v", err)
	}
}
