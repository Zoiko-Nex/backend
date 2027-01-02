package monthlymail_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zoiko/zoikonex/packages/platform/mailer"
	dom "zoikonex/reporting-regulatory/internal/domain/monthlymail"
	pg "zoikonex/reporting-regulatory/internal/repository/postgres"
	uc "zoikonex/reporting-regulatory/internal/usecase/monthlymail"
)

type figures struct {
	asked int
	err   error
}

func (f *figures) Money(_ context.Context, _, _, month string) ([]dom.Money, error) {
	f.asked++
	return []dom.Money{{Month: month, Currency: "USD", Bills: 2, Billed: 123405, Paid: 5, PaidBack: -250}, {Month: month, Currency: "JPY", Billed: 700}}, f.err
}
func (f *figures) Orders(_ context.Context, _, _, month string) ([]dom.Orders, error) {
	return []dom.Orders{{Month: month, Orders: 4, NewLines: 3}}, nil
}

type post struct {
	sent   []mailer.Message
	refuse map[string]error
}

func (p *post) SendMessage(_ context.Context, m mailer.Message) error {
	if err := p.refuse[m.To]; err != nil {
		return err
	}
	p.sent = append(p.sent, m)
	return nil
}

func TestDBMonthlyMail(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	now := time.Date(2027, 2, 1, 23, 0, 0, 0, time.UTC)
	f, p := &figures{}, &post{refuse: map[string]error{"down@example.test": errors.New("no answer"), "gone@example.test": mailer.ErrRefused, "maybe@example.test": mailer.ErrOutcomeUnknown}}
	u := &uc.Usecase{Repo: pg.NewMonthlyMailRepository(pool), Outbox: pg.NewOutboxRepository(pool), Tx: pg.NewTxManager(pool), Figures: f, Mail: p,
		Now: func() time.Time { return now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s := &dom.Settings{TenantID: uuid.NewString(), BrandID: uuid.NewString(), BrandName: "Brand", Enabled: true, UpdatedBy: "admin",
		Recipients: []string{" Pat@example.test", "pat@example.test", "down@example.test", "gone@example.test", "maybe@example.test"}}
	if err := u.Save(ctx, s); err != nil {
		t.Fatal(err)
	}

	u.SendDue(ctx)
	if f.asked != 0 || len(p.sent) != 0 {
		t.Fatal("sent on the 1st")
	}
	now = now.Add(2 * time.Hour)
	f.err = errors.New("billing is down")
	u.SendDue(ctx)
	if len(p.sent) != 0 {
		t.Fatal("sent without figures")
	}
	f.err = nil
	u.SendDue(ctx)
	if len(p.sent) != 1 || p.sent[0].To != "pat@example.test" || p.sent[0].Subject != "Brand: figures for January 2027" {
		t.Fatalf("sent %d", len(p.sent))
	}
	z, err := zip.NewReader(bytes.NewReader(p.sent[0].Attachment.Body), int64(len(p.sent[0].Attachment.Body)))
	if err != nil || len(z.File) != 2 {
		t.Fatal("the file cannot be opened", err)
	}
	r, _ := z.File[0].Open()
	body, _ := io.ReadAll(r)
	if z.File[0].Name != "money-2027-01.csv" || !strings.Contains(string(body), "2027-01,USD,2,1234.05,0.00,0.00,0.00,0.05,-2.50,0.00") || !strings.Contains(string(body), "JPY,0,700,0,") {
		t.Errorf("money file:\n%s", body)
	}

	// Within the hour nothing; then only the address that failed.
	asked := f.asked
	u.SendDue(ctx)
	if f.asked != asked {
		t.Error("figures read with nothing due")
	}
	for range 10 {
		now = now.Add(time.Hour)
		u.SendDue(ctx)
	}
	v, err := u.View(ctx, s.TenantID, s.BrandID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range v.Mails {
		got[m.Recipient] = m.Status
		if want := map[bool]int{true: dom.MaxAttempts, false: 1}[m.Recipient == "down@example.test"]; m.Attempts != want {
			t.Errorf("%s: %d attempts", m.Recipient, m.Attempts)
		}
	}
	if len(got) != 4 || got["pat@example.test"] != dom.Sent || got["down@example.test"] != dom.Failed || got["gone@example.test"] != dom.Refused || got["maybe@example.test"] != dom.Unknown || len(p.sent) != 1 {
		t.Errorf("mails %v, %d sent", got, len(p.sent))
	}

	var events, named int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE payload_json::text LIKE '%example.test%') FROM reporting.outbox WHERE aggregate_id::text = $1 AND payload_json::text LIKE '%' || $2 || '%'`,
		s.BrandID, s.TenantID).Scan(&events, &named); err != nil || events != 9 || named != 0 {
		t.Errorf("%d events, %d with an address, %v", events, named, err)
	}

	// Another tenant sees nothing, and a brand turned off gets nothing.
	if v, err := u.View(ctx, uuid.NewString(), s.BrandID); err != nil || v.Settings != nil || len(v.Mails) != 0 {
		t.Errorf("another tenant: %+v %v", v, err)
	}
	s.Enabled = false
	if err := u.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	now = now.AddDate(0, 1, 0)
	u.SendDue(ctx)
	if len(p.sent) != 1 {
		t.Error("sent while off")
	}
}

func TestSettingsAreChecked(t *testing.T) {
	for name, s := range map[string]dom.Settings{
		"on without an address": {BrandName: "B", Enabled: true},
		"no name":               {Recipients: []string{"a@example.test"}},
		"a named address":       {BrandName: "B", Recipients: []string{"Pat <a@example.test>"}},
		"two in one":            {BrandName: "B", Recipients: []string{"a@example.test, b@example.test"}},
		"a second header":       {BrandName: "B", Recipients: []string{"a@example.test\r\nBcc: b@example.test"}},
	} {
		if err := s.Check(); !errors.Is(err, dom.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if m := dom.DueMonth(time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)); m != "2026-12" {
		t.Error(m)
	}
}
