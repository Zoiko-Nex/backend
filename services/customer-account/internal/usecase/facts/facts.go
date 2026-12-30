// Package facts queues this service's events and writes its facts to the
// Evidence Ledger.
package facts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/repository/postgres"
)

const producer = "customer-account"

var ErrEvidenceUnavailable = errors.New("the evidence ledger could not record this change")

type Recorder struct {
	Evidence evidenceclient.Client
	Outbox   outbox.OutboxRepository
	Now      func() time.Time
}

// Event queues an event in the caller's transaction.
func (r Recorder) Event(ctx context.Context, aggregate, id, name, tenantID, brandID string, more map[string]any) error {
	more["tenant_id"], more["brand_id"], more["occurred_at"] = tenantID, brandID, r.Now().UTC().Format(time.RFC3339Nano)
	body, err := json.Marshal(more)
	if err != nil {
		return err
	}
	// The outbox takes the tenant from the context; a worker has none in it.
	ctx = context.WithValue(ctx, postgres.TenantIDKey, tenantID)
	return r.Outbox.Create(ctx, &outbox.Outbox{AggregateType: aggregate, AggregateID: id, EventType: name, PayloadJSON: string(body), Status: "PENDING"})
}

// Record writes the fact to the Evidence Ledger, then queues its event. Without
// the ledger the change does not happen.
func (r Recorder) Record(ctx context.Context, aggregate, id, name, tenantID, brandID string, more map[string]any) (string, error) {
	fact := map[string]any{"event_type": name}
	for k, v := range more {
		fact[k] = v
	}
	evidenceID, err := evidenceclient.Record(ctx, r.Evidence, &evidenceclient.AppendRequest{AggregateType: aggregate, AggregateID: id,
		ProducerService: producer, OccurredAt: r.Now().UTC(), Payload: fact, CorrelationID: postgres.GetCorrelationID(ctx), TenantID: tenantID, BrandID: brandID})
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrEvidenceUnavailable, err)
	}
	more["evidence_id"] = evidenceID
	return evidenceID, r.Event(ctx, aggregate, id, name, tenantID, brandID, more)
}
