// Package shipment is a SIM card sent to a customer (closure item 27).
package shipment

import (
	"context"
	"errors"
	"time"

	"zoikonex/order-management-provisioning/internal/domain/custody"
)

const (
	ToPack    = "TO_PACK"
	Sent      = "SENT"
	Delivered = "DELIVERED"
	Returned  = "RETURNED"
	Lost      = "LOST"
	Cancelled = "CANCELLED"
)

const (
	EventRequested = "ordering.sim_shipment.requested.v1"
	EventSent      = "ordering.sim_shipment.sent.v1"
	EventDelivered = "ordering.sim_shipment.delivered.v1"
	EventReturned  = "ordering.sim_shipment.returned.v1"
	EventLost      = "ordering.sim_shipment.lost.v1"
	EventCancelled = "ordering.sim_shipment.cancelled.v1"
)

// Events names the event of each status a shipment enters.
var Events = map[string]string{ToPack: EventRequested, Sent: EventSent, Delivered: EventDelivered, Returned: EventReturned,
	Lost: EventLost, Cancelled: EventCancelled}

// Shown is how many shipments one answer lists.
const Shown = 100

var (
	ErrNotFound = errors.New("no such shipment")
	ErrInvalid  = errors.New("invalid shipment")
	ErrConflict = errors.New("not possible now")
	ErrStale    = errors.New("somebody else changed this shipment; load it again")
)

// moves lists what may follow each status, and where the SIM then is. A lost SIM
// that is found is inspected first, on the custody screen.
var moves = map[string]map[string]string{
	ToPack:    {Sent: custody.Dispatched, Cancelled: ""},
	Sent:      {Delivered: custody.WithCustomer, Returned: custody.Returned, Lost: custody.Lost},
	Delivered: {Returned: custody.Returned},
}

// Allowed answers where the SIM is after the move, or that it may not happen.
func Allowed(from, to string) (place string, ok bool) {
	place, ok = moves[from][to]
	return place, ok
}

// Shipment is one parcel. The street address is never here: AddressID names it
// in customer-account.
type Shipment struct {
	ID          string     `json:"shipment_id"`
	TenantID    string     `json:"tenant_id"`
	BrandID     string     `json:"brand_id"`
	RequestKey  string     `json:"-"`
	CustomerID  string     `json:"customer_id"`
	AddressID   string     `json:"address_id"`
	Area        string     `json:"area"`
	Reason      string     `json:"reason"`
	CheckID     string     `json:"-"`
	CheckMethod string     `json:"-"`
	SIMID       string     `json:"sim_id,omitempty"`
	ICCID       string     `json:"iccid,omitempty"`
	Courier     string     `json:"courier,omitempty"`
	Tracking    string     `json:"tracking_number,omitempty"`
	Note        string     `json:"note,omitempty"`
	Status      string     `json:"status"`
	SentAt      *time.Time `json:"sent_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	Country     string     `json:"country_code,omitempty"`
	Version     int        `json:"version"`
	CreatedAt   time.Time  `json:"requested_at"`
	CreatedBy   string     `json:"requested_by"`
	UpdatedBy   string     `json:"updated_by"`

	CorrelationID string `json:"-"`
	EvidenceID    string `json:"evidence_id,omitempty"`
}

type Repository interface {
	// Create stores a request; the same request key answers the first one, and
	// created is then false.
	Create(ctx context.Context, s *Shipment) (stored *Shipment, created bool, err error)
	// Get locks the shipment when lock is set. brandID "" is any brand.
	Get(ctx context.Context, tenantID, brandID, id string, lock bool) (*Shipment, error)
	// Save writes a move. ErrStale when the version is not the stored one.
	Save(ctx context.Context, s *Shipment) error
	ListByCustomer(ctx context.Context, tenantID, customerID string) ([]Shipment, error)
	// List answers the brand's parcels of one status; the oldest first when they
	// still need work, else the newest.
	List(ctx context.Context, tenantID, brandID, status string) ([]Shipment, error)
	// MayTake reports whether the SIM is free, or already this customer's.
	MayTake(ctx context.Context, tenantID, simID, customerID string) (bool, error)
}
