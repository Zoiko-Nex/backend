// Package evidence writes partner-settlement's evidence to the Evidence Ledger
// inside the action's transaction (ZN-ADR-012): append, store the evidence_id
// on the row, and hand it back for the event. If the ledger cannot record the
// action, the action is not done.
package evidence

import (
	"context"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	pgstore "zoikonex/partner-settlement/internal/repository/postgres"
)

// ProducerService names this service in the ledger.
const ProducerService = "partner-settlement"

// Aggregate types in the ledger, also used to pick the row to stamp.
const (
	AggregateSettlementRun     = "SettlementRun"
	AggregatePartnerCostLine   = "PartnerCostLine"
	AggregateSettlementDispute = "SettlementDispute"
)

// ErrUnavailable: the ledger could not record the action (HTTP 503).
var ErrUnavailable = evidenceclient.ErrUnavailable

// IDStore stamps the evidence_id on the row the evidence is about.
type IDStore interface {
	SetEvidenceID(ctx context.Context, aggregateType, tenantID, aggregateID, evidenceID string) error
}

// Recorder records one action's evidence.
type Recorder struct {
	client evidenceclient.Client
	ids    IDStore
	now    func() time.Time
}

// NewRecorder: a nil client refuses every action.
func NewRecorder(client evidenceclient.Client, ids IDStore) *Recorder {
	return &Recorder{client: client, ids: ids, now: time.Now}
}

// Record appends the action and stamps its row. eventType names the action
// (for example evidence.settlement.period_closed.v1).
func (r *Recorder) Record(ctx context.Context, tenantID, brandID, aggregateType, aggregateID, eventType string, payload map[string]any) (string, error) {
	payload["event_type"] = eventType
	id, err := evidenceclient.Record(ctx, r.client, &evidenceclient.AppendRequest{
		AggregateType: aggregateType, AggregateID: aggregateID, ProducerService: ProducerService,
		OccurredAt: r.now().UTC(), Payload: payload, CorrelationID: pgstore.GetCorrelationID(ctx),
		TenantID: tenantID, BrandID: brandID,
	})
	if err != nil {
		return "", err
	}
	if err := r.ids.SetEvidenceID(ctx, aggregateType, tenantID, aggregateID, id); err != nil {
		return "", err
	}
	return id, nil
}
