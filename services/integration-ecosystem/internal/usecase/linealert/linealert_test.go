package linealert

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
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
	email    *dom.EmailSettings
	fallback map[string]string // alert id -> fallback status
	fbDetail map[string]string // alert id -> fallback detail
}

func (m *memRepo) ClaimFallback(_ context.Context, id string, _ time.Time) (bool, error) {
	if m.fallback == nil {
		m.fallback, m.fbDetail = map[string]string{}, map[string]string{}
	}
	if _, ok := m.fallback[id]; ok {
		return false, nil
	}
	m.fallback[id] = dom.FallbackSending
	return true, nil
}
func (m *memRepo) FinishFallback(_ context.Context, id, status, detail string, _ time.Time) error {
	if m.fallback == nil {
		m.fallback, m.fbDetail = map[string]string{}, map[string]string{}
	}
	m.fallback[id], m.fbDetail[id] = status, detail
	return nil
}
func (m *memRepo) GetEmailSettings(context.Context, string) (*dom.EmailSettings, error) {
	if m.email == nil {
		return nil, dom.ErrNoEmailSettings
	}
	return m.email, nil
}
func (m *memRepo) PutEmailSettings(_ context.Context, s *dom.EmailSettings) error { m.email = s; return nil }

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

type fakeContacts struct {
	email string
	err   error
	asked []string
}

func (f *fakeContacts) AlertEmail(_ context.Context, _, msisdn string) (string, error) {
	f.asked = append(f.asked, msisdn)
	return f.email, f.err
}

type fakeMailer struct {
	err  error
	sent []string // to|subject|text
}

func (f *fakeMailer) Send(_ context.Context, to, subject, _, text string) error {
	f.sent = append(f.sent, to+"|"+subject+"|"+text)
	return f.err
}

func emailSettings() *dom.EmailSettings {
	return &dom.EmailSettings{PortOutSubject: "Port-out request on your line", PortOutBody: "Someone asked to port out your number ending {last4}.",
		SIMChangeSubject: "SIM change request on your line", SIMChangeBody: "Someone asked for a SIM change on your number ending {last4}."}
}

// D08 A3.3: an SMS alert that was not delivered is followed by one email to
// the customer's verified address; the incident says what happened.
func TestUnitUndeliveredAlertIsFollowedByOneEmail(t *testing.T) {
	cases := []struct {
		name      string
		email     *dom.EmailSettings
		contacts  *fakeContacts
		mailErr   error
		res       *invocationUC.Result
		want      string // fallback status
		wantMails int
	}{
		{"carrier refused, email sent", emailSettings(), &fakeContacts{email: "owner@example.com"}, nil,
			&invocationUC.Result{Outcome: invocation.OutcomeProviderError, InvocationID: "inv-1"}, dom.FallbackSent, 1},
		{"outcome unknown, email sent", emailSettings(), &fakeContacts{email: "owner@example.com"}, nil,
			&invocationUC.Result{Outcome: invocation.OutcomeTimeout, InvocationID: "inv-1"}, dom.FallbackSent, 1},
		{"mail server refused", emailSettings(), &fakeContacts{email: "owner@example.com"}, errors.New("550"),
			&invocationUC.Result{Outcome: invocation.OutcomeProviderError, InvocationID: "inv-1"}, dom.FallbackFailed, 1},
		{"no verified email", emailSettings(), &fakeContacts{err: ErrNoContact}, nil,
			&invocationUC.Result{Outcome: invocation.OutcomeProviderError, InvocationID: "inv-1"}, dom.FallbackNotAvailable, 0},
		{"no email text", nil, &fakeContacts{email: "owner@example.com"}, nil,
			&invocationUC.Result{Outcome: invocation.OutcomeProviderError, InvocationID: "inv-1"}, dom.FallbackNotAvailable, 0},
		{"SMS delivered: no email", emailSettings(), &fakeContacts{email: "owner@example.com"}, nil,
			&invocationUC.Result{Outcome: invocation.OutcomeSuccess, InvocationID: "inv-1"}, "", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := &memRepo{finished: map[string]string{}, settings: settings(), email: c.email}
			queued(t, repo)
			mail := &fakeMailer{err: c.mailErr}
			inc := &fakeIncidents{}
			s := NewSender(repo, &fakeGateway{res: c.res}, inc, slog.New(slog.NewTextHandler(io.Discard, nil))).
				WithEmailFallback(c.contacts, mail)
			s.RunOnce(context.Background())
			s.RunOnce(context.Background()) // never a second email

			if got := repo.fallback["alert-key-1"]; got != c.want {
				t.Fatalf("fallback %q, want %q", got, c.want)
			}
			if len(mail.sent) != c.wantMails {
				t.Fatalf("emails %d, want %d", len(mail.sent), c.wantMails)
			}
			if c.wantMails == 1 {
				if mail.sent[0] != "owner@example.com|Port-out request on your line|Someone asked to port out your number ending 0100." &&
					mail.sent[0] != "owner@example.com|SIM change request on your line|Someone asked for a SIM change on your number ending 0100." {
					t.Fatalf("email %q", mail.sent[0])
				}
				if c.contacts.asked[0] != "6465550100" {
					t.Fatalf("looked up %v", c.contacts.asked)
				}
				if d := repo.fbDetail["alert-key-1"]; strings.Contains(d, "owner@") {
					t.Fatalf("detail must mask the address: %q", d)
				}
			}
			if c.want != "" && (len(inc.titles) != 1) {
				t.Fatalf("incidents %v, want one", inc.titles)
			}
		})
	}
}

func TestUnitNoFallbackWiredIsRecordedNotAvailable(t *testing.T) {
	repo := &memRepo{finished: map[string]string{}, settings: settings(), email: emailSettings()}
	queued(t, repo)
	run(repo, &fakeGateway{res: &invocationUC.Result{Outcome: invocation.OutcomeProviderError, InvocationID: "inv-1"}}, &fakeIncidents{})
	if repo.fallback["alert-key-1"] != dom.FallbackNotAvailable {
		t.Fatalf("fallback %q", repo.fallback["alert-key-1"])
	}
}

type fakeHolds struct {
	held  bool
	err   error
	asked []string
}

func (f *fakeHolds) AlertWithheld(_ context.Context, _, msisdn string) (bool, error) {
	f.asked = append(f.asked, msisdn)
	return f.held, f.err
}

// Safe Connections: a held line gets no SMS, no email and no incident; a
// failed check sends nothing and hands the alert to a person.
func TestUnitHeldLineIsNeverAlerted(t *testing.T) {
	cases := []struct {
		name      string
		holds     *fakeHolds
		want      string
		incidents int
		sms       int
	}{
		{"held", &fakeHolds{held: true}, dom.StatusWithheld, 0, 0},
		{"check failed", &fakeHolds{err: errors.New("customer-account down")}, dom.StatusFailed, 1, 0},
		{"not held", &fakeHolds{}, dom.StatusSent, 0, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := &memRepo{settings: settings(), finished: map[string]string{}, email: emailSettings()}
			queued(t, repo)
			gw := &fakeGateway{res: &invocationUC.Result{InvocationID: "inv-1", Outcome: invocation.OutcomeSuccess}}
			inc, mail := &fakeIncidents{}, &fakeMailer{}
			NewSender(repo, gw, inc, slog.New(slog.NewTextHandler(io.Discard, nil))).
				WithEmailFallback(&fakeContacts{email: "owner@example.com"}, mail).
				WithHoldCheck(c.holds).RunOnce(context.Background())
			if got := repo.finished["alert-key-1"]; got != c.want {
				t.Fatalf("status %q, want %q", got, c.want)
			}
			if len(gw.calls) != c.sms || len(inc.titles) != c.incidents || len(mail.sent) != 0 {
				t.Fatalf("sms %d incidents %d mails %d", len(gw.calls), len(inc.titles), len(mail.sent))
			}
			if len(c.holds.asked) != 1 || c.holds.asked[0] != "6465550100" {
				t.Fatalf("asked %v", c.holds.asked)
			}
			if _, tried := repo.fallback["alert-key-1"]; tried {
				t.Fatal("the email fallback ran for an alert that must stay silent or was sent")
			}
		})
	}
}
