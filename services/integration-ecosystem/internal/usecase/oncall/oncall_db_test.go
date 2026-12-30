package oncall_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/domain/oncall"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	oncallUC "zoikonex/integration-ecosystem/internal/usecase/oncall"
)

// The whole of test T19 against the migrated schema: an incident tells the
// person on duty, then the next, and stops when somebody takes it.

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set; skipping database test")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

type fakeSender struct {
	mu    sync.Mutex
	texts []string // "to: body"
	mails []string // "to: subject"
	fail  map[string]error
}

func (f *fakeSender) Texts() []string { f.mu.Lock(); defer f.mu.Unlock(); return f.texts }

type fakeTexter struct{ *fakeSender }

func (f fakeTexter) Send(_ context.Context, _, to, body string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.texts = append(f.texts, to+": "+body)
	return to, f.fail[to]
}

func (fakeTexter) Ready(context.Context, string) (bool, error) { return true, nil }

type fakeMailer struct{ *fakeSender }

func (f fakeMailer) Send(_ context.Context, to, subject, _, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mails = append(f.mails, to+": "+subject+"\n"+text)
	return f.fail[to]
}

type rota struct {
	t      *testing.T
	pool   *pgxpool.Pool
	tenant string
	send   *fakeSender
	uc     *oncallUC.Service
	check  *oncallUC.Checker
	ext    *postgres.ExtRepository
}

func newRota(t *testing.T) *rota {
	pool := testPool(t)
	r := &rota{t: t, pool: pool, tenant: uuid.NewString(), ext: postgres.NewExtRepository(pool),
		send: &fakeSender{fail: map[string]error{}}}
	r.uc = oncallUC.New(postgres.NewOnCallRepository(pool), fakeTexter{r.send}, fakeMailer{r.send})
	r.check = oncallUC.NewChecker(r.uc, r.ext, "https://console.test/", nil, slog.New(slog.DiscardHandler))
	t.Cleanup(func() {
		for _, table := range []string{"oncall_messages", "oncall_pages", "oncall_shifts", "oncall_settings", "oncall_contacts", "incidents"} {
			if _, err := pool.Exec(context.Background(), `DELETE FROM integration.`+table+` WHERE tenant_id = $1::uuid`, r.tenant); err != nil {
				t.Errorf("clean %s: %v", table, err)
			}
		}
	})
	return r
}

func (r *rota) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

var sixDigits = regexp.MustCompile(`\b[0-9]{6}\b`)

// person adds somebody and confirms both channels with the codes sent.
func (r *rota) person(name, phone, email string) string {
	r.t.Helper()
	ctx := context.Background()
	id, err := r.uc.AddContact(ctx, r.tenant, oncall.Contact{Name: name, Phone: phone, Email: email}, "lead")
	r.must(err)
	for _, ch := range []string{oncall.SMS, oncall.Email} {
		r.must(r.uc.SendCode(ctx, r.tenant, id, ch))
		sent := append(append([]string{}, r.send.texts...), "")[max(len(r.send.texts)-1, 0)]
		if ch == oncall.Email {
			sent = r.send.mails[len(r.send.mails)-1]
		}
		r.must(r.uc.Confirm(ctx, r.tenant, id, ch, sixDigits.FindString(strings.SplitN(sent, "code is", 2)[1])))
		r.sql(`UPDATE integration.oncall_contacts SET code_sent_at = NULL WHERE tenant_id = $1::uuid`)
	}
	return id
}

func (r *rota) sql(q string) {
	r.t.Helper()
	_, err := r.pool.Exec(context.Background(), q, r.tenant)
	r.must(err)
}

func (r *rota) on(recovery string) {
	r.t.Helper()
	r.must(r.uc.PutSettings(context.Background(), r.tenant, oncall.Settings{Enabled: true, TeamName: "Test Brand",
		Severities: []string{"P1"}, AckMinutes: 5, RecoveryContactID: recovery, Reason: "start"}, "lead"))
	r.send.texts, r.send.mails = nil, nil
}

func (r *rota) incident(title string) string {
	r.t.Helper()
	ctx := context.Background()
	_, err := r.ext.RaiseIncidentOnce(ctx, r.tenant, "nexus", "P1", title, "Check the login.")
	r.must(err)
	list, err := r.ext.ListIncidents(ctx, r.tenant, "OPEN", 50)
	r.must(err)
	for _, i := range list {
		if i.Title == title {
			return i.IncidentID
		}
	}
	r.t.Fatal("incident not found")
	return ""
}

func (r *rota) due() {
	r.sql(`UPDATE integration.oncall_pages SET next_at = now() - interval '1 second' WHERE tenant_id = $1::uuid`)
}

func week(level int, who string) oncall.Shift {
	return oncall.Shift{Level: level, ContactID: who, StartsAt: time.Now().Add(-time.Hour), EndsAt: time.Now().Add(7 * 24 * time.Hour)}
}

func TestOnCallTellsTheNextPersonUntilSomebodyTakesIt(t *testing.T) {
	r := newRota(t)
	ctx := context.Background()
	ann, bob := r.person("Ann", "+15005550001", "ann@example.test"), r.person("Bob", "+15005550002", "bob@example.test")
	r.must(r.uc.AddShifts(ctx, r.tenant, []oncall.Shift{week(1, ann), week(2, bob)}, "lead"))
	r.incident("Opened before the switch")
	r.on(bob)

	id := r.incident("Provider refused credentials — Nexus (" + uuid.NewString() + ")")
	r.check.Tick(ctx)
	if len(r.send.texts) != 1 || !strings.HasPrefix(r.send.texts[0], "+15005550001: ZoikoNex P1, Test Brand: Provider refused credentials — Nexus. Take it") {
		t.Fatalf("texts = %q", r.send.texts)
	}
	if len(r.send.mails) != 1 || !strings.HasPrefix(r.send.mails[0], "ann@example.test: P1 incident") ||
		!strings.Contains(r.send.mails[0], "Check the login.") || !strings.Contains(r.send.mails[0], "Only Bob decides") {
		t.Fatalf("mails = %q", r.send.mails)
	}
	r.check.Tick(ctx)
	if len(r.send.texts) != 1 {
		t.Fatal("told twice before the time was up")
	}
	r.due()
	r.check.Tick(ctx)
	if len(r.send.texts) != 2 || !strings.HasPrefix(r.send.texts[1], "+15005550002") {
		t.Fatalf("level 2 not told: %q", r.send.texts)
	}
	r.due()
	r.check.Tick(ctx)
	if len(r.send.texts) != 4 {
		t.Fatalf("everybody should be told: %q", r.send.texts)
	}
	_, err := r.ext.TransitionIncident(ctx, r.tenant, id, "INVESTIGATING", "ann", "")
	r.must(err)
	r.due()
	r.check.Tick(ctx)
	p, err := r.uc.Page(ctx, r.tenant, id)
	r.must(err)
	if len(r.send.texts) != 4 || p.Status != "ACKNOWLEDGED" || p.AcknowledgedBy != "ann" || len(p.Messages) != 8 {
		t.Fatalf("after taking it: %d texts, %+v", len(r.send.texts), p)
	}
	if _, err := r.uc.Page(ctx, uuid.NewString(), id); !errors.Is(err, oncall.ErrNotFound) {
		t.Fatalf("another tenant read the page: %v", err)
	}
	v, err := r.uc.View(ctx, r.tenant)
	r.must(err)
	if !v.Running || len(v.Gaps) != 1 { // the last hour of the seven days
		t.Fatalf("running %v, gaps %v", v.Running, v.Gaps)
	}
}

func TestOnCallMovesOnAtOnceWhenNothingArrives(t *testing.T) {
	r := newRota(t)
	ctx := context.Background()
	ann, bob := r.person("Ann", "+15005550001", "ann@example.test"), r.person("Bob", "+15005550002", "bob@example.test")
	r.must(r.uc.AddShifts(ctx, r.tenant, []oncall.Shift{week(1, ann), week(2, bob)}, "lead"))
	r.on(bob)
	r.send.fail["ann@example.test"] = errors.New("refused ann@example.test")
	r.send.fail["+15005550001"] = fmt.Errorf("%w: no line", oncall.ErrRefused)
	id := r.incident("Down")
	r.check.Tick(ctx) // neither is taken
	r.check.Tick(ctx) // so the next person is told, long before the time is up
	if len(r.send.texts) != 2 || !strings.HasPrefix(r.send.texts[1], "+15005550002") {
		t.Fatalf("Bob was not told at once: %q", r.send.texts)
	}
	p, err := r.uc.Page(ctx, r.tenant, id)
	r.must(err)
	for _, m := range p.Messages {
		if m.Name == "Ann" && (m.Status != oncall.StatusFailed || strings.Contains(m.Detail, "@")) {
			t.Fatalf("Ann's message: %+v", m)
		}
	}
}

func TestOnCallTwoServersTellOnce(t *testing.T) {
	r := newRota(t)
	ctx := context.Background()
	ann := r.person("Ann", "+15005550001", "ann@example.test")
	r.must(r.uc.AddShifts(ctx, r.tenant, []oncall.Shift{week(1, ann)}, "lead"))
	r.on(ann)
	r.incident("Down")
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		other := oncallUC.NewChecker(r.uc, r.ext, "", nil, slog.New(slog.DiscardHandler))
		go func() { defer wg.Done(); other.Tick(ctx) }()
	}
	wg.Wait()
	r.check.Tick(ctx)
	if got := r.send.Texts(); len(got) != 1 {
		t.Fatalf("told %d times", len(got))
	}
}

func TestOnCallRotaRules(t *testing.T) {
	r := newRota(t)
	ctx := context.Background()
	set := oncall.Settings{Enabled: true, TeamName: "T", Severities: []string{"P1"}, AckMinutes: 5, Reason: "start"}
	if err := r.uc.PutSettings(ctx, r.tenant, set, "lead"); !errors.Is(err, oncall.ErrNotReady) {
		t.Fatalf("switched on with nobody: %v", err)
	}
	raw, err := r.uc.AddContact(ctx, r.tenant, oncall.Contact{Name: "New", Email: "new@example.test"}, "lead")
	r.must(err)
	if err := r.uc.AddShifts(ctx, r.tenant, []oncall.Shift{week(1, raw)}, "lead"); !errors.Is(err, oncall.ErrUnconfirmed) {
		t.Fatalf("unconfirmed person on duty: %v", err)
	}
	r.must(r.uc.SendCode(ctx, r.tenant, raw, oncall.Email))
	if err := r.uc.SendCode(ctx, r.tenant, raw, oncall.Email); !errors.Is(err, oncall.ErrTooSoon) {
		t.Fatalf("second code at once: %v", err)
	}
	code := sixDigits.FindString(r.send.mails[0])
	for range oncall.CodeAttempts {
		if err := r.uc.Confirm(ctx, r.tenant, raw, oncall.Email, "nope"); !errors.Is(err, oncall.ErrCode) {
			t.Fatal(err)
		}
	}
	if err := r.uc.Confirm(ctx, r.tenant, raw, oncall.Email, code); !errors.Is(err, oncall.ErrCode) {
		t.Fatalf("the right code after too many guesses: %v", err)
	}

	ann := r.person("Ann", "+15005550001", "ann@example.test")
	r.must(r.uc.AddShifts(ctx, r.tenant, []oncall.Shift{week(1, ann)}, "lead"))
	next := week(1, ann)
	next.StartsAt, next.EndsAt = next.EndsAt, next.EndsAt.Add(time.Hour)
	overlap := week(1, ann)
	if err := r.uc.AddShifts(ctx, r.tenant, []oncall.Shift{next, overlap}, "lead"); !errors.Is(err, oncall.ErrOverlap) {
		t.Fatalf("overlap: %v", err)
	}
	shifts, err := postgres.NewOnCallRepository(r.pool).Shifts(ctx, r.tenant, time.Now(), time.Now().Add(30*24*time.Hour))
	r.must(err)
	if len(shifts) != 1 {
		t.Fatalf("a refused list was half stored: %d", len(shifts))
	}
	if err := r.uc.RemoveContact(ctx, r.tenant, ann, "lead"); !errors.Is(err, oncall.ErrInUse) {
		t.Fatalf("removed while on duty: %v", err)
	}
	set.RecoveryContactID = ann
	r.must(r.uc.PutSettings(ctx, r.tenant, set, "lead"))
	if err := r.uc.PutSettings(ctx, r.tenant, set, "lead"); !errors.Is(err, oncall.ErrConflict) {
		t.Fatalf("old version stored: %v", err)
	}

	// A rota that ends within a day opens one incident.
	r.must(r.uc.EndShift(ctx, r.tenant, shifts[0].ShiftID, "lead"))
	r.check.Tick(ctx)
	list, err := r.ext.ListIncidents(ctx, r.tenant, "OPEN", 10)
	r.must(err)
	if len(list) != 1 || list[0].Title != "Nobody is on call" {
		t.Fatalf("incidents = %+v", list)
	}

	// A new phone needs a new confirmation; removing somebody clears their details.
	list2, err := postgres.NewOnCallRepository(r.pool).Contacts(ctx, r.tenant)
	r.must(err)
	for _, c := range list2 {
		if c.ContactID == ann {
			c.Phone = "+15005550009"
			r.must(r.uc.ChangeContact(ctx, r.tenant, c, "lead"))
		}
	}
	list2, err = postgres.NewOnCallRepository(r.pool).Contacts(ctx, r.tenant)
	r.must(err)
	if list2[0].PhoneConfirmedAt != nil || list2[0].EmailConfirmedAt == nil {
		t.Fatalf("after a new phone: %+v", list2[0])
	}
	r.must(r.uc.RemoveContact(ctx, r.tenant, raw, "lead"))
	var left string
	r.must(r.pool.QueryRow(ctx, `SELECT phone || email FROM integration.oncall_contacts WHERE contact_id = $1::uuid`, raw).Scan(&left))
	if left != "" {
		t.Fatalf("details kept: %q", left)
	}
}

func TestOnCallTextsNeedAWorkingConnectorWithItsSMSValues(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tenant, repo := uuid.NewString(), postgres.NewOnCallRepository(pool)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	id, brand := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO integration.connectors (connector_id, tenant_id, brand_id, connector_name, connector_type, provider_name, status, auth_type, vault_credential_path, scope_type)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'c', 'MVNE_PLATFORM', 'nexus', 'ACTIVE', 'JWT_PASSWORD_GRANT', 'test/path', 'PARTNER')`, id, tenant, brand)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM integration.line_alert_settings WHERE tenant_id = $1::uuid`, tenant)
		_, _ = pool.Exec(ctx, `DELETE FROM integration.connectors WHERE tenant_id = $1::uuid`, tenant)
	})
	count := func(want int) []oncall.TextSender {
		t.Helper()
		got, err := repo.TextSenders(ctx, tenant)
		if err != nil || len(got) != want {
			t.Fatalf("senders = %+v, %v; want %d", got, err, want)
		}
		return got
	}
	count(0)
	exec(`INSERT INTO integration.line_alert_settings (connector_id, tenant_id, service_grade, language, port_out_message, sim_change_message, created_by)
		VALUES ($1::uuid, $2::uuid, '1', 'ENGL', '{last4}', '{last4}', 'test')`, id, tenant)
	if got := count(1); got[0] != (oncall.TextSender{ConnectorID: id, BrandID: brand, ServiceGrade: "1", Language: "ENGL"}) {
		t.Fatalf("%+v", got)
	}
	exec(`UPDATE integration.connectors SET status = 'SUSPENDED' WHERE connector_id = $1::uuid`, id)
	count(0)
}
