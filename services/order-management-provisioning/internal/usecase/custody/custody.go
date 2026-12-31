// Package custody records physical custody changes of a brand's SIMs, one
// stock count or intake at a time (MVNO-C business flows sections 4 and 6).
package custody

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	dom "zoikonex/order-management-provisioning/internal/domain/custody"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

// EventChanged is published for every custody change.
const EventChanged = "ordering.sim_custody.changed.v1"

// Change is one requested custody change.
type Change struct {
	ICCID        string `json:"iccid"`
	CustodyState string `json:"custody_state"`
	Location     string `json:"location,omitempty"`
	Reason       string `json:"reason"`
}

// Outcome is what happened to one change. Each change stands alone: a refused
// change does not stop the others.
type Outcome struct {
	ICCID     string `json:"iccid"`
	Applied   bool   `json:"applied"`
	FromState string `json:"from_state,omitempty"`
	ToState   string `json:"to_state,omitempty"`
	Refusal   string `json:"refusal,omitempty"`
}

// Usecase records custody.
type Usecase struct {
	repo   dom.Repository
	outbox outbox.OutboxRepository
	tx     pgstore.TxManager
}

// New builds the usecase.
func New(repo dom.Repository, ob outbox.OutboxRepository, tx pgstore.TxManager) *Usecase {
	return &Usecase{repo: repo, outbox: ob, tx: tx}
}

// Record applies an upload of custody changes. Each change is its own
// transaction, so one refused or failed change leaves the others applied.
func (u *Usecase) Record(ctx context.Context, tenantID, brandID, uploadRef, actor string, changes []Change) ([]Outcome, error) {
	if !dom.ValidBrand(brandID) {
		return nil, dom.ErrBrandRequired
	}
	uploadRef = strings.TrimSpace(uploadRef)
	if uploadRef == "" {
		return nil, dom.ErrUploadRefMissing
	}
	if len(changes) == 0 || len(changes) > 5000 {
		return nil, dom.ErrTooManyChanges
	}
	out := make([]Outcome, 0, len(changes))
	for _, c := range changes {
		o := Outcome{ICCID: dom.ICCIDKey(c.ICCID), ToState: strings.ToUpper(strings.TrimSpace(c.CustodyState))}
		err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
			if strings.TrimSpace(c.Reason) == "" {
				return dom.ErrReasonRequired
			}
			sim, err := u.repo.GetForUpdate(ctx, tenantID, brandID, o.ICCID)
			if err != nil {
				return err
			}
			if sim == nil {
				return dom.ErrSIMNotFound
			}
			o.FromState = sim.Custody
			if err := dom.Check(sim.Custody, o.ToState, sim.SIMType, sim.Status); err != nil {
				return err
			}
			e := &dom.Event{ICCID: sim.ICCID, FromState: sim.Custody, ToState: o.ToState,
				Location: strings.TrimSpace(c.Location), Reason: strings.TrimSpace(c.Reason), UploadReference: uploadRef, CreatedBy: actor}
			return Apply(ctx, u.repo, u.outbox, tenantID, sim, e)
		})
		if err != nil {
			o.Refusal = refusal(err)
		} else {
			o.Applied = true
		}
		out = append(out, o)
	}
	return out, nil
}

// Apply stores one checked change and queues its event, in the caller's transaction.
func Apply(ctx context.Context, repo dom.Repository, ob outbox.OutboxRepository, tenantID string, sim *dom.SIM, e *dom.Event) error {
	if err := repo.Apply(ctx, tenantID, sim, e); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"tenant_id": tenantID, "brand_id": sim.BrandID, "sim_id": sim.SIMID,
		"iccid_last4": last4(sim.ICCID), "from_state": e.FromState, "to_state": e.ToState,
		"upload_reference": e.UploadReference, "actor": e.CreatedBy})
	if err != nil {
		return err
	}
	return ob.Create(ctx, &outbox.Outbox{AggregateType: "SIM", AggregateID: sim.SIMID,
		EventType: EventChanged, PayloadJSON: string(payload), Status: "PENDING"})
}

// History returns the custody changes of the brand's SIM, oldest first. It
// needs a brand: without one it reads nothing.
func (u *Usecase) History(ctx context.Context, tenantID, brandID, iccid string) ([]dom.Event, error) {
	if !dom.ValidBrand(brandID) {
		return nil, dom.ErrBrandRequired
	}
	return u.repo.History(ctx, tenantID, brandID, dom.ICCIDKey(iccid))
}

// refusal shows a rule's refusal as it is and hides anything unexpected.
func refusal(err error) string {
	for _, known := range []error{dom.ErrReasonRequired, dom.ErrSIMNotFound, dom.ErrUnknownState, dom.ErrNotAllowed,
		dom.ErrNotStock, dom.ErrESIMNoCustody} {
		if errors.Is(err, known) {
			return err.Error()
		}
	}
	return "the change could not be recorded; try it again"
}

func last4(s string) string {
	if len(s) <= 4 {
		return s
	}
	return s[len(s)-4:]
}
