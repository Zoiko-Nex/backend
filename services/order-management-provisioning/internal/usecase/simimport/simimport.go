// Package simimport stages carrier SIM exports as batches and publishes an
// approved batch into stock through the existing SIM import (backend #192).
package simimport

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	actdom "zoikonex/order-management-provisioning/internal/domain/activation"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	dom "zoikonex/order-management-provisioning/internal/domain/simimport"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucactivation "zoikonex/order-management-provisioning/internal/usecase/activation"
)

// Events.
const (
	EventStaged   = "ordering.sim_import_batch.staged.v1"
	EventApproved = "ordering.sim_import_batch.approved.v1"
	EventRejected = "ordering.sim_import_batch.rejected.v1"
)

// publishChunk matches the SIM import's own per-call limit.
const publishChunk = 5000

// Publisher is the existing SIM import (activation usecase): it adds SIMs as
// UNVERIFIED INVENTORY, leaves an ICCID the tenant holds as it is, and refuses
// one another tenant holds.
type Publisher interface {
	ImportSIMs(ctx context.Context, tenantID, brandID, batchRef, jurisdiction string, sims []actdom.InventorySIM) (*ucactivation.ImportResult, error)
}

// Ownership tells which ICCIDs another tenant, or another brand of the tenant,
// holds. It classifies a staged batch; the database's one-holder-per-ICCID
// rule (migration 000011) decides again, authoritatively, when the batch is
// published.
type Ownership interface {
	HeldElsewhere(ctx context.Context, tenantID, brandID string, iccids []string) (otherTenant, otherBrand []string, err error)
}

// Deps are the usecase's collaborators.
type Deps struct {
	Repo      dom.Repository
	Publisher Publisher
	Ownership Ownership
	Outbox    outbox.OutboxRepository
	Tx        pgstore.TxManager
	Now       func() time.Time
}

// Usecase stages, decides and reads SIM import batches.
type Usecase struct{ d Deps }

// New builds the usecase.
func New(d Deps) *Usecase {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Usecase{d: d}
}

// StageInput is one carrier export.
type StageInput struct {
	TenantID, BrandID string
	BatchReference    string
	SourceAccount     string
	SourceFileName    string
	SourceFileSHA256  string
	SnapshotAt        time.Time
	JurisdictionCode  string
	Rows              []dom.SourceRow
	Actor             string
}

const zeroBrand = "00000000-0000-0000-0000-000000000000"

// Stage records the export and every row's outcome. Staging the same file
// under the same reference again returns the batch already staged; another
// file under that reference is refused.
func (u *Usecase) Stage(ctx context.Context, in StageInput) (*dom.Batch, bool, error) {
	if !hasBrand(in.BrandID) {
		return nil, false, dom.ErrBrandRequired
	}
	b := &dom.Batch{TenantID: in.TenantID, BrandID: in.BrandID, BatchReference: in.BatchReference,
		SourceAccount: in.SourceAccount, SourceFileName: in.SourceFileName, SourceFileSHA256: in.SourceFileSHA256,
		SnapshotAt: in.SnapshotAt.UTC(), JurisdictionCode: strings.ToUpper(strings.TrimSpace(in.JurisdictionCode)),
		StagedBy: in.Actor}
	if b.JurisdictionCode == "" {
		b.JurisdictionCode = "US"
	}
	if err := b.Validate(len(in.Rows)); err != nil {
		return nil, false, err
	}
	var replay bool
	err := u.d.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		existing, err := u.d.Repo.GetByReference(ctx, in.TenantID, b.BrandID, b.BatchReference)
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.SourceFileSHA256 != b.SourceFileSHA256 {
				return dom.ErrReferenceConflict
			}
			*b, replay = *existing, true
			return nil
		}
		var iccids []string
		for _, r := range in.Rows {
			if d, ok := dom.NormalizeICCID(r.ICCID); ok {
				iccids = append(iccids, d)
			}
		}
		otherTenant, otherBrand := map[string]bool{}, map[string]bool{}
		if len(iccids) > 0 {
			// No lock: staging writes no stock. A SIM taken elsewhere after
			// this check is refused when the batch is published.
			tenants, brands, err := u.d.Ownership.HeldElsewhere(ctx, in.TenantID, in.BrandID, iccids)
			if err != nil {
				return err
			}
			for _, h := range tenants {
				otherTenant[h] = true
			}
			for _, h := range brands {
				otherBrand[h] = true
			}
		}
		rows := dom.Classify(in.Rows, otherTenant, otherBrand)
		b.TotalRows = len(rows)
		b.AcceptedRows, b.QuarantinedRows, b.DuplicateRows = dom.Totals(rows)
		if err := u.d.Repo.Create(ctx, b, rows); err != nil {
			return err
		}
		return u.event(ctx, b, EventStaged)
	})
	if err != nil {
		return nil, false, err
	}
	return b, replay, nil
}

// Approve publishes the batch's ACCEPTED rows through the SIM import and
// records the decision, in one transaction. The SIMs arrive UNVERIFIED.
func (u *Usecase) Approve(ctx context.Context, tenantID, brandID, batchID string, version int, note, actor string) (*dom.Batch, error) {
	return u.decide(ctx, tenantID, brandID, batchID, version, note, actor, dom.StatusApproved)
}

// Reject records the decision; nothing is published.
func (u *Usecase) Reject(ctx context.Context, tenantID, brandID, batchID string, version int, note, actor string) (*dom.Batch, error) {
	return u.decide(ctx, tenantID, brandID, batchID, version, note, actor, dom.StatusRejected)
}

func (u *Usecase) decide(ctx context.Context, tenantID, brandID, batchID string, version int, note, actor, status string) (*dom.Batch, error) {
	if !hasBrand(brandID) {
		return nil, dom.ErrBrandRequired
	}
	note = strings.TrimSpace(note)
	if note == "" {
		return nil, dom.ErrNoteRequired
	}
	var out *dom.Batch
	err := u.d.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		b, err := u.d.Repo.GetByID(ctx, tenantID, brandID, batchID)
		if err != nil {
			return err
		}
		if b == nil {
			return dom.ErrNotFound
		}
		if b.Status != dom.StatusStaged {
			return dom.ErrNotStaged
		}
		if b.Version != version {
			return dom.ErrVersionConflict
		}
		if status == dom.StatusApproved {
			if err := u.publish(ctx, b); err != nil {
				return err
			}
		}
		now := u.d.Now().UTC()
		b.Status, b.DecidedBy, b.DecidedAt, b.DecisionNote = status, actor, &now, note
		if err := u.d.Repo.Decide(ctx, b); err != nil {
			return err
		}
		out = b
		event := EventRejected
		if status == dom.StatusApproved {
			event = EventApproved
		}
		return u.event(ctx, b, event)
	})
	return out, err
}

// publish writes the ACCEPTED rows in ascending ICCID order, chunk by chunk,
// so that every import writes ICCIDs in one global order and two concurrent
// publications of overlapping ICCIDs never wait on each other in a cycle.
func (u *Usecase) publish(ctx context.Context, b *dom.Batch) error {
	published, held, refused := 0, 0, 0
	after := ""
	for {
		rows, err := u.d.Repo.AcceptedAfter(ctx, b.TenantID, b.BrandID, b.BatchID, after, publishChunk)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		after = rows[len(rows)-1].ICCID
		sims := make([]actdom.InventorySIM, len(rows))
		for i, r := range rows {
			sims[i] = actdom.InventorySIM{ICCID: r.ICCID, SIMType: r.SIMType, EID: r.EID}
		}
		res, err := u.d.Publisher.ImportSIMs(ctx, b.TenantID, b.BrandID, b.BatchReference, b.JurisdictionCode, sims)
		if err != nil {
			return err
		}
		published += res.Added
		held += len(res.AlreadyHeld)
		refused += len(res.OtherTenant)
	}
	b.PublishedRows, b.AlreadyHeldRows, b.RefusedOtherTenant = &published, &held, &refused
	return nil
}

// Get returns one batch of the brand. Another brand's batch is not found.
func (u *Usecase) Get(ctx context.Context, tenantID, brandID, batchID string) (*dom.Batch, error) {
	if !hasBrand(brandID) {
		return nil, dom.ErrBrandRequired
	}
	b, err := u.d.Repo.GetByID(ctx, tenantID, brandID, batchID)
	if err == nil && b == nil {
		err = dom.ErrNotFound
	}
	return b, err
}

func hasBrand(brandID string) bool { return brandID != "" && brandID != zeroBrand }

// List returns the brand's batches, newest first.
func (u *Usecase) List(ctx context.Context, tenantID, brandID string, limit int) ([]dom.Batch, error) {
	if !hasBrand(brandID) {
		return nil, dom.ErrBrandRequired
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return u.d.Repo.List(ctx, tenantID, brandID, limit)
}

// Rows returns a batch's rows, optionally of one outcome. Another brand's
// batch is not found.
func (u *Usecase) Rows(ctx context.Context, tenantID, brandID, batchID, outcome string, limit, offset int) ([]dom.Row, error) {
	outcome = strings.ToUpper(strings.TrimSpace(outcome))
	if outcome != "" && !dom.ValidOutcome(outcome) {
		return nil, dom.ErrInvalidOutcome
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	if b, err := u.Get(ctx, tenantID, brandID, batchID); err != nil || b == nil {
		return nil, err
	}
	return u.d.Repo.Rows(ctx, tenantID, brandID, batchID, outcome, limit, offset)
}

func (u *Usecase) event(ctx context.Context, b *dom.Batch, eventType string) error {
	payload, err := json.Marshal(map[string]any{
		"batch_id": b.BatchID, "tenant_id": b.TenantID, "brand_id": b.BrandID, "batch_reference": b.BatchReference,
		"source_account": b.SourceAccount, "status": b.Status, "total_rows": b.TotalRows,
		"accepted_rows": b.AcceptedRows, "quarantined_rows": b.QuarantinedRows, "duplicate_rows": b.DuplicateRows,
		"published_rows": b.PublishedRows, "already_held_rows": b.AlreadyHeldRows,
		"refused_other_tenant": b.RefusedOtherTenant, "decided_by": b.DecidedBy,
	})
	if err != nil {
		return err
	}
	return u.d.Outbox.Create(ctx, &outbox.Outbox{AggregateType: "SIMImportBatch", AggregateID: b.BatchID,
		EventType: eventType, PayloadJSON: string(payload), Status: "PENDING"})
}
