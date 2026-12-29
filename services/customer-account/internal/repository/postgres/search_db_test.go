package postgres_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	dom "zoikonex/customer-account/internal/domain/search"
	"zoikonex/customer-account/internal/repository/postgres"
	"zoikonex/customer-account/internal/usecase/search"
)

// found answers the same tokens and customer ids to every question.
type found struct {
	tokens, ids []string
	asked       []string
	err         error
}

func (f *found) Search(_ context.Context, _, field, value, by string) ([]string, error) {
	f.asked = append(f.asked, field+" "+value+" "+by)
	return f.tokens, f.err
}

func (f *found) Holders(_ context.Context, _, by, value string) ([]string, error) {
	f.asked = append(f.asked, by+" "+value)
	return f.ids, f.err
}

func TestCustomerSearch(t *testing.T) {
	pool := postgres.TestPool(t)
	ctx, tenant := context.Background(), uuid.NewString()
	number := "ACC-" + uuid.NewString()[:8]
	acct := postgres.SeedAccount(t, pool, tenant, uuid.NewString(), number, "10010")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	var id, party, nameToken string
	if err := pool.QueryRow(ctx, `UPDATE customer.parties p SET masked_name = 'T*** P***' FROM customer.customers c JOIN customer.accounts a ON a.customer_id = c.customer_id
		WHERE a.account_id = $1 AND p.party_id = c.party_id RETURNING c.customer_id::text, p.party_id::text, p.pii_token::text`, acct).Scan(&id, &party, &nameToken); err != nil {
		t.Fatal(err)
	}
	current, replaced := uuid.NewString(), uuid.NewString()
	for token, status := range map[string]string{current: "ACTIVE", replaced: "REPLACED"} {
		exec(`INSERT INTO customer.contact_methods (party_id, tenant_id, contact_type, pii_token, status) VALUES ($1, $2, 'EMAIL', $3, $4)`, party, tenant, token, status)
	}
	exec(`INSERT INTO customer.line_protections (tenant_id, brand_id, account_id, msisdn) VALUES ($1, $2, $3, '6465550100')`, tenant, uuid.NewString(), acct)
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM customer.contact_methods WHERE tenant_id = $1`, `DELETE FROM customer.line_protections WHERE tenant_id = $1`} {
			_, _ = pool.Exec(ctx, q, tenant)
		}
	})

	f := &found{}
	u := search.New(postgres.NewSearchRepository(pool), f, f)
	look := func(in, by, value string, want int) {
		t.Helper()
		got, more, err := u.Search(ctx, in, "agent@example.test", dom.Query{By: by, Value: value})
		if err != nil || len(got) != want || more {
			t.Fatalf("%s: %d found, more %v, %v", by, len(got), more, err)
		}
		if want == 1 && (got[0].CustomerID != id || got[0].MaskedName != "T*** P***") {
			t.Fatalf("%s found %+v", by, got[0])
		}
	}
	look(tenant, dom.ByAccount, number, 1)
	look(tenant, dom.ByAccount, acct, 1)
	look(tenant, dom.ByCustomer, id, 1)
	look(uuid.NewString(), dom.ByAccount, number, 0)
	look(uuid.NewString(), dom.ByCustomer, id, 0)
	look(tenant, dom.ByName, "Testname", 0)
	look(tenant, dom.ByPhone, "+1 646 555 0100", 1) // the line only
	f.tokens = []string{nameToken}
	look(tenant, dom.ByName, "Testname", 1)
	f.tokens = []string{replaced}
	look(tenant, dom.ByEmail, "old@example.test", 0)
	f.tokens, f.ids = []string{current}, []string{id}
	look(tenant, dom.ByPhone, "6465550100", 1) // contact, SIM and line: shown once
	look(tenant, dom.ByBill, "INV-1", 1)
	look(uuid.NewString(), dom.ByBill, "INV-1", 0)

	// A service that does not answer is an error, never "nothing found".
	f.err = errors.New("down")
	if _, _, err := u.Search(ctx, tenant, "a", dom.Query{By: dom.ByOrder, Value: "x"}); !errors.Is(err, search.ErrUnavailable) {
		t.Fatalf("service down: %v", err)
	}
	if _, _, err := search.New(postgres.NewSearchRepository(pool), nil, nil).Search(ctx, tenant, "a", dom.Query{By: dom.ByName, Value: "Testname"}); !errors.Is(err, search.ErrUnavailable) {
		t.Fatalf("no vault: %v", err)
	}
	f.err = nil

	var logged, shown int
	if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE $2::uuid = ANY(customer_ids)) FROM customer.customer_searches
		WHERE tenant_id = $1 AND searched_by = 'agent@example.test'`, tenant, id).Scan(&logged, &shown); err != nil || logged != 9 || shown != 7 {
		t.Fatalf("%d logged, %d with the customer, %v", logged, shown, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM customer.customer_searches WHERE tenant_id = $1`, tenant); err == nil {
		t.Error("the log could be deleted")
	}
	exec(`INSERT INTO customer.customer_searches (tenant_id, searched_by, field, customer_ids)
		SELECT $1, 'busy', 'NAME', '{}' FROM generate_series(1, $2)`, tenant, dom.PerMinute)
	if _, _, err := u.Search(ctx, tenant, "busy", dom.Query{By: dom.ByAccount, Value: number}); !errors.Is(err, dom.ErrTooMany) {
		t.Errorf("over the limit: %v", err)
	}
	exec(`UPDATE customer.customers SET erased_at = NOW() WHERE customer_id = $1`, id)
	look(tenant, dom.ByAccount, number, 0)
}
