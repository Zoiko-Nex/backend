package kafka

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	dom "zoikonex/usage-ingestion-mediation/internal/domain/lineusage"
	"zoikonex/usage-ingestion-mediation/internal/repository/postgres"
	uc "zoikonex/usage-ingestion-mediation/internal/usecase/lineusage"
)

func TestDBLineUsageFromTheEventToTheMonths(t *testing.T) {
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
	u := &uc.Usecase{Repo: postgres.NewLineUsageRepository(pool), Tx: postgres.NewTxManager(pool), Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	feed := LineUsage(u)
	tenant, brand, a, b := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	bucket := func(category, ref, amount, unit string) string {
		return fmt.Sprintf(`{"category":%q,"scope":"HOME","provider_reference":%q,"used":{"amount":%q,"unit":%q}}`, category, ref, amount, unit)
	}
	read := func(line, at string, internal bool, buckets string) {
		t.Helper()
		if err := feed.Handle(ctx, fmt.Appendf(nil, `{"event_type":"ordering.line.usage_read.v1","payload":{"tenant_id":%q,"brand_id":%q,"sim_id":%q,"internal":%t,"read_at":%q,"buckets":[%s]}}`,
			tenant, brand, line, internal, at, buckets)); err != nil {
			t.Fatal(err)
		}
	}
	read(a, "2027-01-30T00:10:00Z", false, bucket("DATA", "P1", "900", "MB")+","+bucket("VOICE", "V", "10", "MINUTE")) // where counting starts
	read(a, "2027-01-31T00:10:00Z", false, bucket("DATA", "P1", "1.5", "GB")+","+bucket("VOICE", "V", "12.5", "MINUTE"))
	read(a, "2027-01-31T00:10:00Z", false, bucket("DATA", "P1", "1.5", "GB"))                                         // the same again
	read(a, "2027-01-30T12:00:00Z", false, bucket("DATA", "P1", "5", "GB"))                                           // late
	read(a, "2027-02-01T00:10:00Z", false, bucket("DATA", "P1", "100", "MB")+","+bucket("DATA", "P2", "524288", "B")) // renewed, and a new allowance
	read(a, "2027-02-02T00:10:00Z", false, bucket("DATA", "P1", "100", "MB")+","+bucket("DATA", "P2", "1", "PARSEC")) // a unit nobody knows
	read(b, "2027-01-30T00:10:00Z", true, bucket("SMS", "S", "3", "MESSAGE"))
	read(b, "2027-01-31T00:10:00Z", true, bucket("SMS", "S", "7", "MESSAGE"))

	got, err := u.Months(ctx, tenant, brand, "2027-01", "2027-02")
	if err != nil {
		t.Fatal(err)
	}
	// 1536-900, then 100 after the renewal, and 0.5 of the new allowance.
	want := []dom.Month{{Month: "2027-02", Category: "DATA", Unit: "MB", Lines: 1, Amount: "0"},
		{Month: "2027-01", Category: "DATA", Unit: "MB", Lines: 1, Amount: "736.5"}, {Month: "2027-01", Category: "VOICE", Unit: "MINUTE", Lines: 1, Amount: "2.5"},
		{Month: "2027-01", Category: "SMS", Unit: "MESSAGE", Internal: true, Lines: 1, Amount: "4"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if other, err := u.Months(ctx, uuid.NewString(), brand, "2027-01", "2027-02"); err != nil || len(other) != 0 {
		t.Errorf("another tenant sees %+v %v", other, err)
	}
	if _, err := u.Months(ctx, tenant, brand, "2027-02", "2027-01"); !errors.Is(err, dom.ErrInvalid) {
		t.Error(err)
	}
	if err := feed.Handle(ctx, []byte(`{"event_type":"ordering.line.usage_read.v1","payload":{"sim_id":"x"}}`)); !feed.Final(err) {
		t.Errorf("an incomplete reading: %v", err)
	}
	if err := feed.Handle(ctx, []byte(`{"event_type":"ordering.line.adopted.v1","payload":{}}`)); err != nil {
		t.Errorf("another event: %v", err)
	}
}
