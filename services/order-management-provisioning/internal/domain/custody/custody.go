// Package custody keeps a SIM's physical custody apart from its provider and
// stock status (MVNO-C business flows sections 4 and 6): provider
// availability does not prove the brand holds the SIM or may resell it.
package custody

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// Custody states (ordering.sim_records.custody_state).
const (
	Unrecorded   = "UNRECORDED"
	InStock      = "IN_STOCK"
	Dispatched   = "DISPATCHED"
	WithCustomer = "WITH_CUSTOMER"
	Returned     = "RETURNED"
	Lost         = "LOST"
	Quarantined  = "QUARANTINED"
	Retired      = "RETIRED"
)

// transitions lists the moves custody may make. A returned or found SIM goes
// through QUARANTINED (inspection) before it is stock again; RETIRED is final.
var transitions = map[string][]string{
	Unrecorded:   {InStock, Dispatched, WithCustomer, Quarantined, Lost, Retired},
	InStock:      {Dispatched, Quarantined, Lost, Retired},
	Dispatched:   {WithCustomer, Returned, Lost},
	WithCustomer: {Returned, Lost},
	Returned:     {Quarantined, Retired},
	Lost:         {Quarantined, Retired},
	Quarantined:  {InStock, Retired},
}

var (
	ErrUnknownState     = errors.New("custody_state must be IN_STOCK, DISPATCHED, WITH_CUSTOMER, RETURNED, LOST, QUARANTINED or RETIRED")
	ErrNotAllowed       = errors.New("this custody change is not allowed from the SIM's current custody")
	ErrReasonRequired   = errors.New("a reason is required for every custody change")
	ErrNotStock         = errors.New("only a SIM still in INVENTORY can go back IN_STOCK")
	ErrESIMNoCustody    = errors.New("an eSIM has no physical custody: it can only be QUARANTINED or RETIRED")
	ErrSIMNotFound      = errors.New("no SIM with this ICCID in the brand's stock")
	ErrTooManyChanges   = errors.New("between 1 and 5000 custody changes per upload")
	ErrUploadRefMissing = errors.New("upload_reference is required: it names the stock count or intake the changes come from")
	ErrBrandRequired    = errors.New("a brand is required: custody belongs to one brand's stock")
)

// ValidBrand reports whether id names a brand: a UUID other than the nil UUID.
// Custody is read and changed only within one brand.
func ValidBrand(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u != uuid.Nil
}

// ICCIDKey is the ICCID identity of migration 000011 (uq_sim_records_iccid_global):
// spaces and dashes removed, upper-cased. The repository matches on the same
// expression in SQL; this form is only what a response echoes back.
func ICCIDKey(raw string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if r == '-' || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, raw))
}

// Valid reports whether s is a custody state a change may set.
func Valid(s string) bool {
	_, ok := transitions[s]
	return (ok && s != Unrecorded) || s == Retired
}

// Check decides whether a SIM may move from one custody to another.
func Check(from, to, simType, simStatus string) error {
	if !Valid(to) {
		return ErrUnknownState
	}
	if simType == "ESIM" && to != Quarantined && to != Retired {
		return ErrESIMNoCustody
	}
	allowed := false
	for _, t := range transitions[from] {
		if t == to {
			allowed = true
		}
	}
	if !allowed {
		return ErrNotAllowed
	}
	if to == InStock && simStatus != "INVENTORY" {
		return ErrNotStock
	}
	return nil
}

// SIM is what a custody change is checked against.
type SIM struct {
	SIMID    string
	BrandID  string
	ICCID    string
	SIMType  string
	Status   string
	Custody  string
	Location string
}

// Event is one recorded custody change.
type Event struct {
	EventID         string    `json:"event_id"`
	ICCID           string    `json:"iccid"`
	FromState       string    `json:"from_state"`
	ToState         string    `json:"to_state"`
	Location        string    `json:"location,omitempty"`
	Reason          string    `json:"reason"`
	UploadReference string    `json:"upload_reference,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	CreatedBy       string    `json:"created_by"`
}

// Repository reads and changes custody. Every method is tenant-scoped. ICCIDs
// are matched by ICCIDKey on both sides, so a SIM stored or asked for with
// spaces or dashes is still found; stored ICCIDs are never rewritten.
type Repository interface {
	// GetForUpdate locks and returns the brand's SIM with this ICCID, or nil.
	GetForUpdate(ctx context.Context, tenantID, brandID, iccid string) (*SIM, error)
	// Apply sets the SIM's custody and appends the event.
	Apply(ctx context.Context, tenantID string, sim *SIM, e *Event) error
	// History returns the custody events of the brand's SIM with this ICCID.
	History(ctx context.Context, tenantID, brandID, iccid string) ([]Event, error)
}
