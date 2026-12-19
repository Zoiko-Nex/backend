// Package carrierusage reads a line's usage from the carrier and keeps each
// read as an immutable snapshot (MVNO-C business flows, section 6).
package carrierusage

import (
	"context"
	"encoding/json"

	dom "zoikonex/usage-ingestion-mediation/internal/domain/carrierusage"
	"zoikonex/usage-ingestion-mediation/internal/domain/outbox"
)

// TxManager runs a function in one transaction.
type TxManager interface {
	WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error
}

// Usecase refreshes and reads carrier usage.
type Usecase interface {
	Refresh(ctx context.Context, tenantID, brandID, msisdn, iccid, actor string) (*dom.Snapshot, error)
	Latest(ctx context.Context, tenantID, msisdn string) (*dom.Snapshot, error)
}

type usecase struct {
	gateway dom.Gateway
	repo    dom.Repository
	outbox  outbox.Repository
	tx      TxManager
}

// New builds the usecase.
func New(gateway dom.Gateway, repo dom.Repository, ob outbox.Repository, tx TxManager) Usecase {
	return &usecase{gateway: gateway, repo: repo, outbox: ob, tx: tx}
}

// Refresh reads the line's usage from the carrier and records it with the
// event usage.carrier_usage.recorded.v1, in one transaction.
func (u *usecase) Refresh(ctx context.Context, tenantID, brandID, msisdn, iccid, actor string) (*dom.Snapshot, error) {
	m, err := dom.NormalizeMSISDN(msisdn)
	if err != nil {
		return nil, err
	}
	i, err := dom.NormalizeICCID(iccid)
	if err != nil {
		return nil, err
	}
	reading, err := u.gateway.ReadUsage(ctx, m, i)
	if err != nil {
		return nil, err
	}
	s := &dom.Snapshot{TenantID: tenantID, BrandID: brandID, MSISDN: m, ICCIDLast4: i[len(i)-4:],
		Provider: reading.Provider, ContractVersion: reading.ContractVersion, InvocationID: reading.InvocationID,
		ReadAt: reading.ReadAt.UTC(), Buckets: reading.Buckets, CreatedBy: actor}
	if s.Buckets == nil {
		s.Buckets = []dom.Bucket{}
	}
	err = u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.Create(ctx, s); err != nil {
			return err
		}
		payload, err := json.Marshal(map[string]any{
			"snapshot_id": s.SnapshotID, "tenant_id": s.TenantID, "msisdn_last4": m[len(m)-4:],
			"provider": s.Provider, "read_at": s.ReadAt, "bucket_count": len(s.Buckets),
		})
		if err != nil {
			return err
		}
		return u.outbox.Create(ctx, &outbox.OutboxEntry{AggregateType: "CarrierUsageSnapshot", AggregateID: s.SnapshotID,
			EventType: "usage.carrier_usage.recorded.v1", PayloadJSON: payload, Status: "PENDING",
			SchemaVersion: "v1", TenantID: tenantID, BrandID: brandID})
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Latest returns the newest snapshot of a line.
func (u *usecase) Latest(ctx context.Context, tenantID, msisdn string) (*dom.Snapshot, error) {
	m, err := dom.NormalizeMSISDN(msisdn)
	if err != nil {
		return nil, err
	}
	s, err := u.repo.Latest(ctx, tenantID, m)
	if err == nil && s == nil {
		err = dom.ErrNotFound
	}
	return s, err
}
