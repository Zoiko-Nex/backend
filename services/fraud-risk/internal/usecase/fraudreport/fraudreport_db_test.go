package fraudreport_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	dom "zoikonex/fraud-risk/internal/domain/fraudreport"
	"zoikonex/fraud-risk/internal/repository/postgres"
	"zoikonex/fraud-risk/internal/usecase/fraudcase"
	"zoikonex/fraud-risk/internal/usecase/fraudreport"
)

type memoryVault map[string]map[string]string

func (v memoryVault) Store(_ context.Context, _, _, _ string, f map[string]string) (string, error) {
	t := uuid.NewString()
	v[t] = f
	return t, nil
}

func (v memoryVault) Read(_ context.Context, _, token, _ string) (map[string]string, error) {
	return v[token], nil
}

func TestPublicReportOpensOneCaseWithoutPersonalDetails(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set; skipping database test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx := postgres.NewTxManager(pool)
	cases := fraudcase.NewFraudCaseUsecase(postgres.NewFraudCaseRepository(pool), postgres.NewOutboxRepository(pool), tx)
	repo := postgres.NewFraudReportRepository(pool)
	svc := fraudreport.New(repo, cases, tx, memoryVault{})
	tenant := uuid.NewString()

	f := dom.Form{TenantID: tenant, BrandID: uuid.NewString(), BrandName: "Brand", HelpPhone: "+15005550100", UpdatedBy: "admin"}
	if err := svc.PutForm(ctx, &f); err != nil {
		t.Fatal(err)
	}
	in := dom.Submission{SubmissionID: uuid.NewString(), Kind: "SIM_CHANGE", Name: "Reporter Name", Phone: "(500) 555-0123",
		Line: "500 555 0124", HappenedOn: "2026-01-02", Details: "My phone lost signal.", DocumentsWanted: true}
	if _, err := svc.Submit(ctx, f.FormID, "198.51.100.1", in); !errors.Is(err, dom.ErrFormNotFound) {
		t.Fatalf("a form that is off took a report: %v", err)
	}
	f.Enabled = true
	if err := svc.PutForm(ctx, &f); err != nil {
		t.Fatal(err)
	}
	ref, err := svc.Submit(ctx, f.FormID, "198.51.100.1", in)
	if err != nil || !strings.HasPrefix(ref, "FR-") {
		t.Fatalf("%q %v", ref, err)
	}
	if again, err := svc.Submit(ctx, f.FormID, "198.51.100.1", in); err != nil || again != ref {
		t.Fatalf("sent twice: %q %v, want %q", again, err, ref)
	}
	list, _, err := cases.ListCases(ctx, tenant, "", "", "", 10, "")
	if err != nil || len(list) != 1 {
		t.Fatalf("cases = %d, %v", len(list), err)
	}
	c := list[0]
	if c.CaseType != "SIM_SWAP_FRAUD" || c.ReportChannel != "CUSTOMER_REPORT" || c.Priority != "P1" || strings.Contains(c.Description, "Reporter") || strings.Contains(c.Description, "0124") {
		t.Fatalf("%+v", c)
	}
	if _, err := svc.Contact(ctx, uuid.NewString(), c.ID, "agent"); !errors.Is(err, dom.ErrReportNotFound) {
		t.Fatalf("another tenant read the contact: %v", err)
	}
	who, err := svc.Contact(ctx, tenant, c.ID, "agent")
	if err != nil || *who != (dom.Contact{Name: "Reporter Name", Phone: "+15005550123", Line: "+15005550124"}) {
		t.Fatalf("%+v %v", who, err)
	}
	var viewer string
	if err := pool.QueryRow(ctx, `SELECT viewed_by FROM fraud.report_contact_views WHERE fraud_case_id = $1::uuid`, c.ID).Scan(&viewer); err != nil || viewer != "agent" {
		t.Fatalf("view: %q %v", viewer, err)
	}
	if err := svc.GiveDocuments(ctx, tenant, c.ID, "agent"); err != nil {
		t.Fatal(err)
	}
	if err := svc.GiveDocuments(ctx, tenant, c.ID, "agent"); !errors.Is(err, dom.ErrNoDocuments) {
		t.Fatalf("given twice: %v", err)
	}
	for i := 0; ; i++ {
		in.SubmissionID = uuid.NewString()
		if _, err = svc.Submit(ctx, f.FormID, "198.51.100.1", in); err != nil {
			if !errors.Is(err, dom.ErrTooMany) || i != 4 {
				t.Fatalf("report %d: %v", i+2, err)
			}
			break
		}
	}
	off := fraudreport.New(repo, cases, tx, nil)
	if p, err := off.PublicForm(ctx, f.FormID); err != nil || p.Accepting {
		t.Fatalf("without a vault: %+v %v", p, err)
	}
}
