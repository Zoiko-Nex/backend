package journal

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/finance-fabric-ledger/internal/domain/journal"
	pgstore "zoikonex/finance-fabric-ledger/internal/repository/postgres"
)

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func TestDBClosedPeriods(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set; skipping database test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	repo, tx := pgstore.NewJournalRepository(pool), pgstore.NewTxManager(pool)
	u := NewJournalUsecase(repo, pgstore.NewOutboxRepository(pool), tx)
	tenant := newID()
	const month = "2026-06"
	post := func(tenant, period string) (*journal.JournalEntry, error) {
		return u.PostJournalEntry(ctx, PostJournalCmd{TenantID: tenant, DataResidencyRegion: "us-east-1", EntryType: "WRITE_OFF",
			SourceAggregateType: "WriteOff", SourceAggregateID: newID(), CurrencyCode: "USD", LedgerPeriod: period, CreatedBy: "clerk",
			Lines: []PostLineCmd{{AccountCode: "A", AccountName: "a", DebitCredit: "D", AmountMinorUnits: 5}, {AccountCode: "B", AccountName: "b", DebitCredit: "C", AmountMinorUnits: 5}}})
	}
	change := func(closed bool) error {
		_, err := u.ChangePeriod(ctx, journal.PeriodChange{TenantID: tenant, Period: month, Closed: closed, Reason: "r", ChangedBy: "finance"})
		return err
	}
	want := func(what string, err, wanted error) {
		t.Helper()
		if !errors.Is(err, wanted) {
			t.Fatalf("%s: %v, want %v", what, err, wanted)
		}
	}
	first, err := post(tenant, month)
	want("posting to an open month", err, nil)
	want("reopening an open month", change(false), journal.ErrPeriodRequest)

	// Closing waits for a posting that is still being saved.
	saved, held, closing := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	posting := make(chan error, 1)
	go func() {
		posting <- tx.WithinTransaction(ctx, func(ctx context.Context) error {
			_, err := repo.PeriodClosed(ctx, tenant, month)
			close(held)
			<-saved
			return err
		})
	}()
	<-held
	go func() { closing <- change(true) }()
	select {
	case err := <-closing:
		t.Fatalf("closed while a posting was being saved: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	close(saved)
	want("the posting", <-posting, nil)
	want("closing", <-closing, nil)

	want("closing twice", change(true), journal.ErrPeriodRequest)
	_, err = post(tenant, month)
	want("posting to a closed month", err, journal.ErrPeriodClosed)
	_, err = post(tenant, "2026-6")
	want("a period that is not a month", err, journal.ErrPeriodInvalid)
	_, err = post(newID(), month)
	want("another tenant's month", err, nil)
	now, err := post(tenant, "")
	want("no period given", err, nil)
	if now.LedgerPeriod != journal.PeriodOf(now.PostedAt) {
		t.Fatalf("posted to %q", now.LedgerPeriod)
	}
	rev, err := u.PostReversal(ctx, tenant, first.JournalEntryID, "", "", "finance")
	want("correcting an entry of a closed month", err, nil)
	if rev.LedgerPeriod != journal.PeriodOf(rev.PostedAt) || rev.ReversalOfEntryID != first.JournalEntryID {
		t.Fatalf("the correction went to %q", rev.LedgerPeriod)
	}

	want("reopening", change(false), nil)
	_, err = post(tenant, month)
	want("posting to a reopened month", err, nil)
	list, err := u.PeriodChanges(ctx, tenant, "", 50, 0)
	if err != nil || len(list) != 2 || list[0].Closed || !list[1].Closed || list[1].ChangedBy != "finance" {
		t.Fatalf("history: %+v %v", list, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE finance.accounting_period_changes SET closed = FALSE WHERE tenant_id = $1::uuid`, tenant); err == nil {
		t.Fatal("the history could be changed")
	}
}
