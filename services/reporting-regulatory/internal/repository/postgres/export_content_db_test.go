package postgres

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/reporting-regulatory/internal/domain/export"
)

// Export content round trip (backend #196, migration 000005). Needs
// INTEGRATION_TEST_DSN pointing at a migrated database; skips without it.
func TestExportContentIsKeptByteForByte(t *testing.T) {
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
	exports, contents := NewExportRepository(pool), NewExportContentRepository(pool)
	const tenant, other = "aaaaaaaa-0000-0000-0000-000000000001", "aaaaaaaa-0000-0000-0000-000000000002"
	const id = "bbbbbbbb-0000-0000-0000-000000000001"
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM reporting.export_contents WHERE export_id = $1`, id)
		_, _ = pool.Exec(context.Background(), `DELETE FROM reporting.regulatory_exports WHERE export_id = $1`, id)
	})
	e := &export.RegulatoryExport{}
	if _, err := e.Create(id, tenant, "", "us-east-1", "US", export.ExportTypeFCCSIMChangeMetrics, "p", "", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := exports.Create(ctx, e); err != nil {
		t.Fatal(err)
	}
	// Key order and spacing that JSONB would rewrite.
	body := []byte(`{"z":1,  "a":{"b":2}}`)
	if err := contents.SaveContent(ctx, &export.Content{ExportID: id, TenantID: tenant, ContentType: "application/json",
		Content: body, ContentSHA256: "0000000000000000000000000000000000000000000000000000000000000000"}); err != nil {
		t.Fatal(err)
	}
	got, err := contents.GetContent(ctx, tenant, id)
	if err != nil || got == nil || string(got.Content) != string(body) {
		t.Fatalf("got %q, %v", got.Content, err)
	}
	if c, _ := contents.GetContent(ctx, other, id); c != nil {
		t.Fatal("another tenant reads the content")
	}
	if err := contents.SaveContent(ctx, &export.Content{ExportID: id, TenantID: tenant, ContentType: "application/json",
		Content: []byte(`{}`), ContentSHA256: "1111111111111111111111111111111111111111111111111111111111111111"}); err == nil {
		t.Fatal("content must be written once")
	}
}
