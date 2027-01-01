// Package lineallocation marks lines the company group uses itself and keeps
// who carries them (issue #193).
package lineallocation

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	dom "zoikonex/order-management-provisioning/internal/domain/lineallocation"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

type Deps struct {
	Repo     dom.Repository
	Evidence evidenceclient.Client
	Outbox   outbox.OutboxRepository
	Tx       pgstore.TxManager
}

type Usecase struct{ Deps }

func New(d Deps) *Usecase { return &Usecase{d} }

func (u *Usecase) List(ctx context.Context, tenantID, brandID string) ([]dom.Line, error) {
	return u.Repo.List(ctx, tenantID, brandID)
}

// Set writes the change on all its lines, or on none, and answers the brand's
// internal lines.
func (u *Usecase) Set(ctx context.Context, tenantID, brandID, actor string, c dom.Change) ([]dom.Line, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	for _, id := range c.SIMIDs {
		if uuid.Validate(id) != nil {
			return nil, dom.ErrNotFound
		}
	}
	var out []dom.Line
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		// A person's name stays in our own table: not in evidence, not in events.
		evidence, err := evidenceclient.Record(ctx, u.Evidence, &evidenceclient.AppendRequest{TenantID: tenantID, BrandID: brandID,
			AggregateType: "LineAllocation", AggregateID: uuid.NewString(), ProducerService: "order-management-provisioning", OccurredAt: time.Now().UTC(),
			Payload: map[string]any{"sim_ids": c.SIMIDs, "use_code": c.Use, "company": c.Company, "cost_center": c.CostCenter, "remove": c.Remove,
				"reason": c.Reason, "by": actor}})
		if err != nil {
			return err
		}
		changed, err := u.Repo.Apply(ctx, tenantID, brandID, c, evidence, actor)
		if err != nil {
			return err
		}
		for _, x := range changed {
			if err := Announce(ctx, u.Outbox, tenantID, brandID, actor, x); err != nil {
				return err
			}
		}
		out, err = u.Repo.List(ctx, tenantID, brandID)
		return err
	})
	return out, err
}

// Announce tells the other services whether a line is internal.
func Announce(ctx context.Context, to outbox.OutboxRepository, tenantID, brandID, actor string, c dom.Changed) error {
	b, err := json.Marshal(map[string]any{"tenant_id": tenantID, "brand_id": brandID, "sim_id": c.SIMID, "internal": c.Use != "", "use_code": c.Use,
		"changed_by": actor, "changed_at": c.At.UTC(), "correlation_id": pgstore.GetCorrelationID(ctx), "timestamp": c.At.UTC()})
	if err != nil {
		return err
	}
	return to.Create(ctx, &outbox.Outbox{AggregateType: "LineAllocation", AggregateID: c.SIMID, EventType: dom.EventChanged, PayloadJSON: string(b), Status: "PENDING"})
}
