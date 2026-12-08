package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestRuntimeBuiltQueriesRunAgainstTheSchema covers what
// TestEveryQueryPreparesAgainstTheMigratedSchema cannot: statements assembled
// at run time from optional filters or a LIMIT. Each is run once with every
// filter set and once with none, so both shapes of the SQL reach Postgres.
// Results are not asserted; only that the database accepts the statement.
// Needs INTEGRATION_TEST_DSN; skips without it.
func TestRuntimeBuiltQueriesRunAgainstTheSchema(t *testing.T) {
	pool := testPool(t)
	tenant := uuid.NewString()
	ctx := tenantCtx(tenant)
	bg := context.Background()
	now := time.Now().UTC()

	connectors := NewConnectorRepository(pool)
	subs := NewWebhookSubscriptionRepository(pool)
	deliveries := NewWebhookDeliveryRepository(pool)
	attempts := NewWebhookAttemptRepository(pool)
	outboxes := NewOutboxRepository(pool)

	run := func(name string, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, filters := range []bool{false, true} {
		pick := func(v string) string {
			if filters {
				return v
			}
			return ""
		}
		_, err := connectors.ListByTenant(ctx, tenant, pick("MVNE_PLATFORM"), pick("ACTIVE"))
		run("connectors.ListByTenant", err)
		_, err = subs.ListByTenant(ctx, pick("ACTIVE"))
		run("subscriptions.ListByTenant", err)
		_, err = deliveries.ListByTenant(ctx, pick(uuid.NewString()), pick("PENDING"), 10)
		run("deliveries.ListByTenant", err)
		_, err = attempts.ListByTenant(ctx, pick("RETRYABLE"), 10)
		run("attempts.ListByTenant", err)
	}
	_, err := deliveries.ClaimDue(bg, 5, now)
	run("deliveries.ClaimDue", err)
	_, err = outboxes.GetPending(bg, 5)
	run("outbox.GetPending", err)
	_, err = deliveries.ErasePayloads(bg, now, 5)
	run("deliveries.ErasePayloads", err)
}
