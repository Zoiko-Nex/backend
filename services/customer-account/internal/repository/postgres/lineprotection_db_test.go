package postgres

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/customer-account/internal/domain/lineprotection"
)

// Database test for line protection (backend #196, migration 000006).
// Needs INTEGRATION_TEST_DSN pointing at a database with the customer-account
// migrations applied; skips without it.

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

// seedAccount creates a party with a primary billing address, a customer and
// an account, and returns the account id.
func seedAccount(t *testing.T, pool *pgxpool.Pool, tenant, brand, accountNumber, zip string) string {
	t.Helper()
	ctx := context.Background()
	party, customer, acct := uuid.NewString(), uuid.NewString(), uuid.NewString()
	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO customer.parties (party_id, tenant_id, brand_id, party_type, pii_token) VALUES ($1,$2,$3,'INDIVIDUAL',gen_random_uuid())`,
			[]any{party, tenant, brand}},
		{`INSERT INTO customer.addresses (party_id, tenant_id, pii_token, address_type, country_code, postal_code, is_primary)
		  VALUES ($1,$3,gen_random_uuid(),'SHIPPING','US','99999',TRUE), ($1,$3,gen_random_uuid(),'BILLING','US',$2,TRUE)`,
			[]any{party, zip, tenant}},
		{`INSERT INTO customer.customers (customer_id, party_id, tenant_id, brand_id, customer_type) VALUES ($1,$2,$3,$4,'RETAIL')`,
			[]any{customer, party, tenant, brand}},
		{`INSERT INTO customer.accounts (account_id, customer_id, tenant_id, brand_id, account_number, account_type, account_status)
		  VALUES ($1,$2,$3,$4,$5,'RETAIL','ACTIVE')`,
			[]any{acct, customer, tenant, brand, accountNumber}},
	}
	for _, s := range stmts {
		if _, err := pool.Exec(ctx, s.sql, s.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM customer.protection_requests WHERE tenant_id = $1`, tenant)
		_, _ = pool.Exec(c, `DELETE FROM customer.protection_measures WHERE tenant_id = $1`, tenant)
		_, _ = pool.Exec(c, `DELETE FROM customer.line_alert_holds WHERE tenant_id = $1`, tenant)
		_, _ = pool.Exec(c, `DELETE FROM customer.line_protections WHERE tenant_id = $1`, tenant)
		_, _ = pool.Exec(c, `DELETE FROM customer.accounts WHERE account_id = $1`, acct)
		_, _ = pool.Exec(c, `DELETE FROM customer.customers WHERE customer_id = $1`, customer)
		_, _ = pool.Exec(c, `DELETE FROM customer.addresses WHERE party_id = $1`, party)
		_, _ = pool.Exec(c, `DELETE FROM customer.parties WHERE party_id = $1`, party)
	})
	return acct
}

func TestLineProtectionAndRequestsRoundTrip(t *testing.T) {
	pool := testPool(t)
	repo := NewLineProtectionRepository(pool)
	ctx := context.Background()
	tenant, brand, other := uuid.NewString(), uuid.NewString(), uuid.NewString()
	acct := seedAccount(t, pool, tenant, brand, "ZM-DBTEST-1", "10001-2233")
	_ = seedAccount(t, pool, other, brand, "ZM-DBTEST-2", "20002")

	now := time.Now().UTC()
	p := &lineprotection.Protection{TenantID: tenant, BrandID: brand, AccountID: acct, MSISDN: "6465550100",
		PINHash: "hash", PINSetAt: &now, CreatedBy: "agent"}
	if err := repo.CreateProtection(ctx, p); err != nil {
		t.Fatalf("create: %v", err)
	}
	dup := *p
	if err := repo.CreateProtection(ctx, &dup); !errors.Is(err, lineprotection.ErrLineTaken) {
		t.Fatalf("second active protection for the line: %v", err)
	}

	line, err := repo.ActiveLine(ctx, tenant, "6465550100")
	if err != nil || line == nil {
		t.Fatalf("line: %v, %v", line, err)
	}
	if line.AccountNumber != "ZM-DBTEST-1" || line.AccountStatus != "ACTIVE" || line.PostalCode != "10001-2233" ||
		line.Protection.PINHash != "hash" {
		t.Fatalf("line %+v (billing postal code must win)", line)
	}
	if l, _ := repo.ActiveLine(ctx, other, "6465550100"); l != nil {
		t.Fatal("another tenant sees the line")
	}

	for _, reason := range []string{lineprotection.ReasonPINMismatch, lineprotection.ReasonZIPMismatch, lineprotection.ReasonLocked} {
		v := &lineprotection.RequestRecord{RequestType: lineprotection.TypePortOut, TenantID: tenant, BrandID: brand, ProtectionID: p.ProtectionID, MSISDN: "6465550100",
			AnsweredCode: "8C", Reason: reason, ReviewStatus: lineprotection.ReviewNone}
		if err := repo.RecordRequest(ctx, v); err != nil || v.RequestID == "" {
			t.Fatalf("record: %v", err)
		}
	}
	if n, err := repo.CountFailures(ctx, tenant, "6465550100", now.Add(-time.Hour)); err != nil || n != 2 {
		t.Fatalf("failures %d, %v (a lock refusal is not a failure)", n, err)
	}

	held := &lineprotection.RequestRecord{RequestType: lineprotection.TypeSIMChange, TenantID: tenant, MSISDN: "2125550199", AnsweredCode: "DENIED",
		Reason: lineprotection.ReasonNotRegistered, ReviewStatus: lineprotection.ReviewOpen}
	if err := repo.RecordRequest(ctx, held); err != nil {
		t.Fatalf("record held: %v", err)
	}
	open, err := repo.ListOpenRequests(ctx, tenant, 10)
	if err != nil || len(open) != 1 || open[0].RequestID != held.RequestID || open[0].RequestType != lineprotection.TypeSIMChange || open[0].ProtectionID != "" {
		t.Fatalf("open %+v, %v", open, err)
	}
	if o, _ := repo.ListOpenRequests(ctx, other, 10); len(o) != 0 {
		t.Fatal("another tenant sees the queue")
	}
	at := time.Now().UTC()
	held.ResolvedAt, held.ResolvedBy, held.ResolutionNote = &at, "agent", "checked"
	if err := repo.ResolveRequest(ctx, held); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if err := repo.ResolveRequest(ctx, held); !errors.Is(err, lineprotection.ErrNotOpen) {
		t.Fatalf("resolve twice: %v", err)
	}

	p.SIMChangeLocked, p.SIMLockChangedAt, p.SIMLockChangedBy, p.SIMLockReason, p.UpdatedBy = true, &at, "agent", "customer asked", "colleague"
	if err := repo.UpdateProtection(ctx, p); err != nil || p.Version != 2 {
		t.Fatalf("update: %v, version %d", err, p.Version)
	}
	var setBy string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(pin_set_by, '') FROM customer.line_protections WHERE protection_id = $1`, p.ProtectionID).Scan(&setBy); err != nil || setBy != "agent" {
		t.Errorf("a lock change says %q set the PIN, %v", setBy, err)
	}
	// A new number keeps the PIN and the locks; only the customer's own line moves.
	var customer string
	if err := pool.QueryRow(ctx, `SELECT customer_id::text FROM customer.accounts WHERE account_id = $1`, p.AccountID).Scan(&customer); err != nil {
		t.Fatal(err)
	}
	if m, err := repo.MoveNumber(ctx, tenant, other, "6465550100", "6465550177", "agent"); err != nil || m != nil {
		t.Errorf("another customer's line moved: %+v, %v", m, err)
	}
	m, err := repo.MoveNumber(ctx, tenant, customer, "6465550100", "6465550177", "agent")
	if err != nil || m == nil || m.MSISDN != "6465550177" || !m.SIMChangeLocked || m.PINHash == "" {
		t.Fatalf("moved: %+v, %v", m, err)
	}
	if m, err := repo.MoveNumber(ctx, tenant, customer, "6465550100", "6465550177", "agent"); err != nil || m != nil {
		t.Errorf("moved twice: %+v, %v", m, err)
	}
	if m, err = repo.MoveNumber(ctx, tenant, customer, "6465550177", "6465550100", "agent"); err != nil || m == nil {
		t.Fatalf("moved back: %v", err)
	}
	p.Version = m.Version
	stale := *p
	stale.Version = 1
	if err := repo.UpdateProtection(ctx, &stale); !errors.Is(err, lineprotection.ErrVersionConflict) {
		t.Fatalf("stale update: %v", err)
	}
	got, err := repo.GetProtection(ctx, tenant, p.ProtectionID)
	if err != nil || !got.SIMChangeLocked || got.PortOutLocked || got.SIMLockReason != "customer asked" || got.PINHash != "hash" {
		t.Fatalf("get %+v, %v", got, err)
	}
	list, err := repo.ListProtectionsByAccount(ctx, tenant, acct)
	if err != nil || len(list) != 1 {
		t.Fatalf("list %+v, %v", list, err)
	}
}

func TestProtectionRequestSummaryAndMeasures(t *testing.T) {
	pool := testPool(t)
	repo := NewLineProtectionRepository(pool)
	ctx := context.Background()
	tenant, other, brand := uuid.NewString(), uuid.NewString(), uuid.NewString()
	_ = seedAccount(t, pool, tenant, brand, "ZM-DBTEST-3", "10001")
	_ = seedAccount(t, pool, other, brand, "ZM-DBTEST-4", "10002")

	rec := func(tenantID, typ, code, reason string) string {
		r := &lineprotection.RequestRecord{RequestType: typ, TenantID: tenantID, MSISDN: "6465550100",
			AnsweredCode: code, Reason: reason, ReviewStatus: lineprotection.ReviewNone}
		if err := repo.RecordRequest(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r.RequestID
	}
	a := rec(tenant, lineprotection.TypeSIMChange, "ALLOWED", lineprotection.ReasonApproved)
	b := rec(tenant, lineprotection.TypeSIMChange, "DENIED", lineprotection.ReasonSIMLocked)
	c := rec(tenant, lineprotection.TypeSIMChange, "DENIED", lineprotection.ReasonNotRegistered)
	rec(tenant, lineprotection.TypePortOut, "7A", lineprotection.ReasonApproved)
	rec(other, lineprotection.TypeSIMChange, "ALLOWED", lineprotection.ReasonApproved)

	now := time.Now().UTC()
	sum, err := repo.SummariseRequests(ctx, tenant, lineprotection.TypeSIMChange, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || sum.Received != 3 || sum.ByCode["ALLOWED"] != 1 || sum.ByCode["DENIED"] != 2 ||
		sum.ByReason[lineprotection.ReasonSIMLocked] != 1 || len(sum.RequestIDs) != 3 {
		t.Fatalf("%+v %v", sum, err)
	}
	ids := map[string]bool{a: true, b: true, c: true}
	for _, id := range sum.RequestIDs {
		if !ids[id] {
			t.Fatalf("unexpected request %s", id)
		}
	}
	if s, _ := repo.SummariseRequests(ctx, tenant, lineprotection.TypeSIMChange, now.Add(time.Hour), now.Add(2*time.Hour)); s.Received != 0 {
		t.Fatalf("future period %+v", s)
	}

	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	early := &lineprotection.Measure{TenantID: tenant, Name: "SMS one-time code", Description: "Code to the line.",
		AppliesTo: "SIM_CHANGE", DeployedAt: day(1), CreatedBy: "c"}
	late := &lineprotection.Measure{TenantID: tenant, Name: "SIM-change lock", Description: "Customer lock.",
		AppliesTo: "SIM_CHANGE", DeployedAt: day(17), CreatedBy: "c"}
	for _, m := range []*lineprotection.Measure{early, late} {
		if err := repo.CreateMeasure(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	retired := day(10)
	early.RetiredAt, early.RetirementReason, early.UpdatedBy = &retired, "not enough on its own", "c"
	if err := repo.RetireMeasure(ctx, early); err != nil || early.Version != 2 {
		t.Fatalf("retire %v %d", err, early.Version)
	}
	if err := repo.RetireMeasure(ctx, early); !errors.Is(err, lineprotection.ErrVersionConflict) {
		t.Fatalf("retire again: %v", err)
	}
	inFirstWeek, _ := repo.ListMeasures(ctx, tenant, day(1), day(8))
	inLastWeek, _ := repo.ListMeasures(ctx, tenant, day(18), day(25))
	spanning, _ := repo.ListMeasures(ctx, tenant, day(5), day(20))
	all, _ := repo.ListMeasures(ctx, tenant, time.Time{}, time.Time{})
	if len(inFirstWeek) != 1 || inFirstWeek[0].MeasureID != early.MeasureID ||
		len(inLastWeek) != 1 || inLastWeek[0].MeasureID != late.MeasureID || len(spanning) != 2 || len(all) != 2 {
		t.Fatalf("first %d last %d spanning %d all %d", len(inFirstWeek), len(inLastWeek), len(spanning), len(all))
	}
	if o, _ := repo.ListMeasures(ctx, other, time.Time{}, time.Time{}); len(o) != 0 {
		t.Fatal("another tenant sees the measures")
	}
}

// D08 A3.3: the fallback email is the verified one, primary first; an
// unverified email, another tenant's line and an erased customer give none.
func TestLineAlertEmail(t *testing.T) {
	pool := testPool(t)
	repo := NewLineProtectionRepository(pool)
	ctx := context.Background()
	tenant, brand := uuid.NewString(), uuid.NewString()
	acct := seedAccount(t, pool, tenant, brand, "ZM-DBTEST-3", "10001")
	now := time.Now().UTC()
	if err := repo.CreateProtection(ctx, &lineprotection.Protection{TenantID: tenant, BrandID: brand, AccountID: acct,
		MSISDN: "6465550111", PINHash: "hash", PINSetAt: &now, CreatedBy: "agent"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	var party string
	if err := pool.QueryRow(ctx, `SELECT c.party_id FROM customer.accounts a JOIN customer.customers c ON c.customer_id = a.customer_id
		WHERE a.account_id = $1`, acct).Scan(&party); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.AlertEmailToken(ctx, tenant, "6465550111"); err != nil || got != "" {
		t.Fatalf("no contacts: %q, %v", got, err)
	}
	// Only a verified email that is in the vault counts. For 30 days after one is
	// replaced the alert goes to the earlier one; a row from before the vault
	// (no token) is never used.
	const earlier, current, long = "aaaaaaaa-0000-4000-8000-00000000000e", "aaaaaaaa-0000-4000-8000-00000000000c", "aaaaaaaa-0000-4000-8000-00000000000f"
	if _, err := pool.Exec(ctx, `INSERT INTO customer.contact_methods (party_id, tenant_id, contact_type, contact_value, pii_token, status, ended_at, is_verified)
		VALUES ($1,$2,'EMAIL','before-the-vault@example.com',NULL,'ACTIVE',NULL,TRUE),
		       ($1,$2,'EMAIL',NULL,$3,'REPLACED',now() - interval '40 days',TRUE),
		       ($1,$2,'EMAIL',NULL,$4,'REPLACED',now() - interval '2 days',TRUE),
		       ($1,$2,'EMAIL',NULL,gen_random_uuid(),'REPLACED',now() - interval '1 day',FALSE),
		       ($1,$2,'EMAIL',NULL,$5,'ACTIVE',NULL,TRUE)`, party, tenant, long, earlier, current); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.AlertEmailToken(ctx, tenant, "6465550111"); got != earlier {
		t.Fatalf("got %q, want the email replaced two days ago", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE customer.contact_methods SET ended_at = now() - interval '31 days' WHERE pii_token = $2 AND party_id = $1`, party, earlier); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM customer.contact_methods WHERE party_id = $1`, party)
	})
	if got, _ := repo.AlertEmailToken(ctx, tenant, "6465550111"); got != current {
		t.Fatalf("got %q, want the current email", got)
	}
	if got, _ := repo.AlertEmailToken(ctx, uuid.NewString(), "6465550111"); got != "" {
		t.Fatalf("another tenant got %q", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE customer.customers SET erased_at = now() WHERE party_id = $1`, party); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.AlertEmailToken(ctx, tenant, "6465550111"); got != "" {
		t.Fatalf("erased customer got %q", got)
	}
}

// The SIM-change recheck and the Evidence Ledger stamp (migrations 000006 and
// 000007): only an allowed SIM-change check is confirmed, and every evidence
// target's statement matches the schema.
func TestSIMChangeConfirmationAndEvidenceID(t *testing.T) {
	pool := testPool(t)
	repo := NewLineProtectionRepository(pool)
	ctx := context.Background()
	tenant := uuid.NewString()
	record := func(code, reason string) *lineprotection.RequestRecord {
		r := &lineprotection.RequestRecord{RequestType: lineprotection.TypeSIMChange, TenantID: tenant, MSISDN: "6465550100",
			AnsweredCode: code, Reason: reason, ReviewStatus: lineprotection.ReviewNone}
		if err := repo.RecordRequest(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	allowed := record("ALLOWED", lineprotection.ReasonApproved)
	denied := record("DENIED", lineprotection.ReasonSIMLocked)

	evidenceID := uuid.NewString()
	if err := repo.SetEvidenceID(ctx, "ProtectionRequest", tenant, allowed.RequestID, evidenceID); err != nil {
		t.Fatalf("stamp: %v", err)
	}
	if err := repo.SetEvidenceID(ctx, "ProtectionRequest", uuid.NewString(), allowed.RequestID, evidenceID); err == nil {
		t.Fatal("another tenant stamped the request")
	}
	for aggregate := range evidenceTargets {
		if err := repo.SetEvidenceID(ctx, aggregate, tenant, uuid.NewString(), evidenceID); err == nil || !strings.HasSuffix(err.Error(), "not found") {
			t.Errorf("%s: %v, want not found", aggregate, err)
		}
	}

	at := time.Now().UTC().Truncate(time.Microsecond)
	allowed.ConfirmedAt, allowed.ConfirmCode, allowed.ConfirmReason = &at, "ALLOWED", lineprotection.ReasonApproved
	if err := repo.RecordConfirmation(ctx, allowed); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	denied.ConfirmedAt, denied.ConfirmCode, denied.ConfirmReason = &at, "ALLOWED", lineprotection.ReasonApproved
	if err := repo.RecordConfirmation(ctx, denied); !errors.Is(err, lineprotection.ErrNotConfirmable) {
		t.Fatalf("a denied check was confirmed: %v", err)
	}
	var gotEvidence, gotCode string
	var gotAt time.Time
	if err := pool.QueryRow(ctx, `SELECT evidence_id::text, confirm_code, confirmed_at FROM customer.protection_requests
		WHERE request_id = $1::uuid`, allowed.RequestID).Scan(&gotEvidence, &gotCode, &gotAt); err != nil {
		t.Fatal(err)
	}
	if gotEvidence != evidenceID || gotCode != "ALLOWED" || !gotAt.Equal(at) {
		t.Fatalf("stored %s %s %v", gotEvidence, gotCode, gotAt)
	}
}

// Safe Connections alert holds (migration 000008): one active hold per line,
// the check sees it whatever the line's status, the email lookup skips a held
// line, and a released hold stops withholding.
func TestLineAlertHolds(t *testing.T) {
	pool := testPool(t)
	repo := NewLineProtectionRepository(pool)
	ctx := context.Background()
	tenant, brand := uuid.NewString(), uuid.NewString()
	acct := seedAccount(t, pool, tenant, brand, "ZM-DBTEST-5", "10001")
	p := &lineprotection.Protection{TenantID: tenant, BrandID: brand, AccountID: acct, MSISDN: "6465550122", CreatedBy: "agent"}
	if err := repo.CreateProtection(ctx, p); err != nil {
		t.Fatal(err)
	}
	var party string
	if err := pool.QueryRow(ctx, `SELECT c.party_id FROM customer.accounts a JOIN customer.customers c ON c.customer_id = a.customer_id
		WHERE a.account_id = $1`, acct).Scan(&party); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO customer.contact_methods (party_id, tenant_id, contact_type, pii_token, is_verified)
		VALUES ($1,$2,'EMAIL','aaaaaaaa-0000-4000-8000-000000000001',TRUE)`, party, tenant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM customer.contact_methods WHERE party_id = $1`, party)
	})

	if held, err := repo.AlertWithheld(ctx, tenant, "6465550122"); err != nil || held {
		t.Fatalf("no hold yet: %v %v", held, err)
	}
	now := time.Now().UTC()
	h := &lineprotection.AlertHold{TenantID: tenant, BrandID: brand, ProtectionID: p.ProtectionID,
		ReasonCode: lineprotection.HoldReasonSafeConnections, CaseRef: "SC-1", PlacedAt: now, PlacedBy: "handler"}
	if err := repo.CreateAlertHold(ctx, h); err != nil || h.HoldID == "" || h.Status != lineprotection.HoldActive {
		t.Fatalf("create: %+v %v", h, err)
	}
	second := *h
	if err := repo.CreateAlertHold(ctx, &second); !errors.Is(err, lineprotection.ErrHoldExists) {
		t.Fatalf("second active hold: %v", err)
	}
	if held, _ := repo.AlertWithheld(ctx, tenant, "6465550122"); !held {
		t.Fatal("the hold is not seen")
	}
	if held, _ := repo.AlertWithheld(ctx, uuid.NewString(), "6465550122"); held {
		t.Fatal("another tenant sees the hold")
	}
	if got, _ := repo.AlertEmailToken(ctx, tenant, "6465550122"); got != "" {
		t.Fatalf("a held line's email was returned: %q", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE customer.line_protections SET status = 'RETIRED' WHERE protection_id = $1`, p.ProtectionID); err != nil {
		t.Fatal(err)
	}
	if held, _ := repo.AlertWithheld(ctx, tenant, "6465550122"); !held {
		t.Fatal("the hold stopped when the line's protection was retired")
	}
	if _, err := pool.Exec(ctx, `UPDATE customer.line_protections SET status = 'ACTIVE' WHERE protection_id = $1`, p.ProtectionID); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetEvidenceID(ctx, "LineAlertHold", tenant, h.HoldID, uuid.NewString()); err != nil {
		t.Fatalf("stamp: %v", err)
	}

	got, err := repo.GetAlertHold(ctx, tenant, h.HoldID)
	if err != nil || got == nil || got.CaseRef != "SC-1" || got.Version != 1 {
		t.Fatalf("get %+v %v", got, err)
	}
	if other, _ := repo.GetAlertHold(ctx, uuid.NewString(), h.HoldID); other != nil {
		t.Fatal("another tenant reads the hold")
	}
	stale := *got
	if err := got.Release(time.Now().UTC(), "separation complete", "handler"); err != nil {
		t.Fatal(err)
	}
	if err := repo.ReleaseAlertHold(ctx, got); err != nil || got.Version != 2 {
		t.Fatalf("release: %v v%d", err, got.Version)
	}
	_ = stale.Release(time.Now().UTC(), "again", "handler")
	if err := repo.ReleaseAlertHold(ctx, &stale); !errors.Is(err, lineprotection.ErrVersionConflict) {
		t.Fatalf("released twice: %v", err)
	}
	if held, _ := repo.AlertWithheld(ctx, tenant, "6465550122"); held {
		t.Fatal("a released hold still withholds")
	}
	if got, _ := repo.AlertEmailToken(ctx, tenant, "6465550122"); got != "aaaaaaaa-0000-4000-8000-000000000001" {
		t.Fatalf("after release the email is %q", got)
	}
	list, err := repo.ListAlertHolds(ctx, tenant, p.ProtectionID)
	if err != nil || len(list) != 1 || list[0].Status != lineprotection.HoldReleased || list[0].ReleaseNote != "separation complete" {
		t.Fatalf("list %+v %v", list, err)
	}
	again := &lineprotection.AlertHold{TenantID: tenant, ProtectionID: p.ProtectionID,
		ReasonCode: lineprotection.HoldReasonSafeConnections, PlacedAt: time.Now().UTC(), PlacedBy: "handler"}
	if err := repo.CreateAlertHold(ctx, again); err != nil {
		t.Fatalf("a new hold after release: %v", err)
	}
}
