// Package shipment sends SIM cards to customers (closure item 27): asked for on
// the customer page, packed by whoever works the SIM stock, then followed until
// it arrived, came back or was lost. Each move also moves the SIM's custody.
// Nothing is charged for it.
package shipment

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	"zoikonex/order-management-provisioning/internal/domain/custody"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	dom "zoikonex/order-management-provisioning/internal/domain/shipment"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	custodyuc "zoikonex/order-management-provisioning/internal/usecase/custody"
)

const service = "order-management-provisioning"

type Deps struct {
	Repo     dom.Repository
	Custody  custody.Repository
	Evidence evidenceclient.Client
	Outbox   outbox.OutboxRepository
	Tx       pgstore.TxManager
	Now      func() time.Time
}

type Usecase struct{ Deps }

func New(d Deps) *Usecase {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Usecase{d}
}

// Request asks for a SIM to be sent. customer-account checked the customer and
// that the address is theirs.
type Request struct {
	TenantID      string `json:"-"`
	CustomerID    string `json:"-"`
	BrandID       string `json:"brand_id"`
	RequestKey    string `json:"request_key"`
	AddressID     string `json:"address_id"`
	Area          string `json:"area"`
	Country       string `json:"country_code"`
	Reason        string `json:"reason"`
	CheckID       string `json:"check_id"`
	CheckMethod   string `json:"check_method"`
	Actor         string `json:"actor"`
	CorrelationID string `json:"-"`
}

// Move is what happened to a parcel.
type Move struct {
	To       string `json:"status"`
	ICCID    string `json:"iccid"`
	Courier  string `json:"courier"`
	Tracking string `json:"tracking_number"`
	Note     string `json:"note"`
	Version  int    `json:"version"`
	Actor    string `json:"-"`
}

func invalid(what string) error { return fmt.Errorf("%w: %s", dom.ErrInvalid, what) }

func (u *Usecase) Request(ctx context.Context, r Request) (*dom.Shipment, error) {
	r.Reason = strings.TrimSpace(r.Reason)
	for name, v := range map[string]string{"brand_id": r.BrandID, "address_id": r.AddressID, "check_id": r.CheckID} {
		if uuid.Validate(v) != nil {
			return nil, invalid(name + " must be a UUID")
		}
	}
	switch {
	case r.RequestKey == "" || len(r.RequestKey) > 255:
		return nil, invalid("request_key is required, up to 255 letters")
	case r.Actor == "" || r.CheckMethod == "":
		return nil, invalid("actor and check_method are required")
	case r.Reason == "" || len(r.Reason) > 500:
		return nil, invalid("reason is required, up to 500 letters")
	case len(r.Area) > 60 || len(r.Country) > 3:
		return nil, invalid("area or country_code is too long")
	}
	s := &dom.Shipment{ID: uuid.NewString(), TenantID: r.TenantID, BrandID: r.BrandID, RequestKey: r.RequestKey, CustomerID: r.CustomerID,
		AddressID: r.AddressID, Area: r.Area, Country: r.Country, Reason: r.Reason, CheckID: r.CheckID, CheckMethod: r.CheckMethod,
		Status: dom.ToPack, CreatedBy: r.Actor, UpdatedBy: r.Actor, CorrelationID: r.CorrelationID}
	err := u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		stored, created, err := u.Repo.Create(ctx, s)
		if err != nil || !created {
			if err == nil && (stored.CustomerID != s.CustomerID || stored.AddressID != s.AddressID) {
				return fmt.Errorf("%w: this request key was used for another shipment", dom.ErrConflict)
			}
			s = stored
			return err
		}
		return u.publish(ctx, s)
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (u *Usecase) ByCustomer(ctx context.Context, tenantID, customerID string) ([]dom.Shipment, error) {
	return u.Repo.ListByCustomer(ctx, tenantID, customerID)
}

func (u *Usecase) Get(ctx context.Context, tenantID, customerID, id string) (*dom.Shipment, error) {
	s, err := u.Repo.Get(ctx, tenantID, "", id, false)
	if err == nil && s.CustomerID != customerID {
		return nil, dom.ErrNotFound
	}
	return s, err
}

func (u *Usecase) List(ctx context.Context, tenantID, brandID, status string) ([]dom.Shipment, error) {
	switch status {
	case dom.ToPack, dom.Sent, dom.Delivered, dom.Returned, dom.Lost, dom.Cancelled:
		return u.Repo.List(ctx, tenantID, brandID, status)
	}
	return nil, invalid("status is not known")
}

// Move records what happened to a parcel of the brand.
func (u *Usecase) Move(ctx context.Context, tenantID, brandID, id string, m Move) (s *dom.Shipment, err error) {
	m.ICCID, m.Courier, m.Tracking, m.Note = strings.TrimSpace(m.ICCID), strings.TrimSpace(m.Courier), strings.TrimSpace(m.Tracking), strings.TrimSpace(m.Note)
	switch {
	case m.Actor == "":
		return nil, invalid("the request must name who makes it")
	case len(m.Courier) > 60 || len(m.Tracking) > 100 || len(m.Note) > 500:
		return nil, invalid("courier, tracking_number or note is too long")
	case m.To == dom.Sent && (m.ICCID == "" || m.Courier == ""):
		return nil, invalid("the SIM number and the courier are required")
	case (m.To == dom.Cancelled || m.To == dom.Returned || m.To == dom.Lost) && m.Note == "":
		return nil, invalid("say what happened in note")
	}
	err = u.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if s, err = u.Repo.Get(ctx, tenantID, brandID, id, true); err != nil {
			return err
		}
		if s.Version != m.Version {
			return dom.ErrStale
		}
		place, ok := dom.Allowed(s.Status, m.To)
		if !ok {
			return fmt.Errorf("%w: a parcel that is %s cannot become %s", dom.ErrConflict, s.Status, m.To)
		}
		now := u.Now().UTC()
		if m.To == dom.Sent {
			s.ICCID, s.Courier, s.Tracking, s.SentAt = m.ICCID, m.Courier, m.Tracking, &now
		} else {
			s.FinishedAt = &now
		}
		s.Status, s.Note, s.UpdatedBy = m.To, m.Note, m.Actor
		if place != "" {
			if err := u.moveSIM(ctx, s, place); err != nil {
				return err
			}
		}
		if err := u.publish(ctx, s); err != nil {
			return err
		}
		return u.Repo.Save(ctx, s)
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// moveSIM changes the custody of the parcel's SIM by the custody rules.
func (u *Usecase) moveSIM(ctx context.Context, s *dom.Shipment, place string) error {
	card, err := u.Custody.GetForUpdate(ctx, s.TenantID, s.BrandID, custody.ICCIDKey(s.ICCID))
	if err != nil {
		return err
	}
	if card == nil {
		return fmt.Errorf("%w: %v", dom.ErrConflict, custody.ErrSIMNotFound)
	}
	if s.SIMID == "" {
		free, err := u.Repo.MayTake(ctx, s.TenantID, card.SIMID, s.CustomerID)
		if err != nil {
			return err
		}
		if !free {
			return fmt.Errorf("%w: this SIM is not checked with the carrier yet, or belongs to another customer", dom.ErrConflict)
		}
		s.SIMID, s.ICCID = card.SIMID, card.ICCID
	}
	// Somebody may already have recorded the same place on the custody screen.
	if card.Custody == place && place != custody.Dispatched {
		return nil
	}
	if err := custody.Check(card.Custody, place, card.SIMType, card.Status); err != nil {
		return fmt.Errorf("%w: %v", dom.ErrConflict, err)
	}
	return custodyuc.Apply(ctx, u.Custody, u.Outbox, s.TenantID, card, &custody.Event{ICCID: card.ICCID, FromState: card.Custody,
		ToState: place, Reason: "SIM sent to a customer", UploadReference: "shipment " + s.ID, CreatedBy: s.UpdatedBy})
}

// publish records the shipment in the Evidence Ledger and queues its event.
// Neither carries the area or the full SIM number.
func (u *Usecase) publish(ctx context.Context, s *dom.Shipment) (err error) {
	payload := map[string]any{"shipment_id": s.ID, "tenant_id": s.TenantID, "brand_id": s.BrandID, "customer_id": s.CustomerID,
		"address_id": s.AddressID, "sim_id": s.SIMID, "status": s.Status, "courier": s.Courier, "tracking_number": s.Tracking,
		"check_id": s.CheckID, "check_method": s.CheckMethod, "actor": s.UpdatedBy, "correlation_id": s.CorrelationID}
	s.EvidenceID, err = evidenceclient.Record(ctx, u.Evidence, &evidenceclient.AppendRequest{TenantID: s.TenantID, BrandID: s.BrandID,
		AggregateType: "SIMShipment", AggregateID: s.ID, ProducerService: service, OccurredAt: u.Now().UTC(),
		CorrelationID: s.CorrelationID, Payload: payload})
	if err != nil {
		return err
	}
	payload["evidence_id"] = s.EvidenceID
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return u.Outbox.Create(ctx, &outbox.Outbox{AggregateType: "SIMShipment", AggregateID: s.ID,
		EventType: dom.Events[s.Status], PayloadJSON: string(b), Status: "PENDING"})
}
