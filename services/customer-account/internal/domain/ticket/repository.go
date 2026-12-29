package ticket

import (
	"context"
	"time"
)

// Filter picks tickets. Status OPEN_ONLY leaves out solved and closed ones.
type Filter struct {
	BrandID, CustomerID, Status, Queue, Assignee string
	Number                                       int64
	Unassigned, Late                             bool
	Limit, Offset                                int
}

const OpenOnly = "OPEN_ONLY"

// Holder is the customer a ticket is about.
type Holder struct {
	BrandID string
	Account string // the newest one, open before closed; "" when there is none
	Erased  bool
}

type Repository interface {
	// Settings answers version 0 when the brand never saved any.
	Settings(ctx context.Context, tenantID, brandID string) (*Settings, error)
	SaveSettings(ctx context.Context, s *Settings) error

	Holder(ctx context.Context, tenantID, customerID string) (*Holder, error)

	// Add gives the ticket its number. false: the request key is already used.
	Add(ctx context.Context, t *Ticket) (bool, error)
	ByKey(ctx context.Context, tenantID, key string) (*Ticket, error)
	Ticket(ctx context.Context, tenantID, id string, lock bool) (*Ticket, error)
	Tickets(ctx context.Context, tenantID string, f Filter) ([]Ticket, error)
	Save(ctx context.Context, t *Ticket) error
	// NextLate takes one ticket with a missed target that is not noted, or nil.
	NextLate(ctx context.Context, now time.Time) (*Ticket, error)

	AddEntry(ctx context.Context, e *Entry) error
	// EntryByKey answers nil when the key is new.
	EntryByKey(ctx context.Context, ticketID, key string) (*Entry, error)
	Entries(ctx context.Context, tenantID, ticketID string) ([]Entry, error)
	// RemoveWords takes the words out of an entry that still has them.
	RemoveWords(ctx context.Context, tenantID, ticketID, entryID, actor string) error
}
