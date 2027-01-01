// Package lineallocation tells which lines the company group uses itself, and
// what for (issue #193). Such a line is internal: customer figures leave it
// out, and billing holds its bills until the hold is ended there.
package lineallocation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const EventChanged = "ordering.line_allocation.changed.v1"

// Uses an internal line may have.
var Uses = []string{"INT-CORP", "INT-EXEC", "INT-STAFF", "INT-BRAND", "INT-SUPPORT", "INT-QA", "INT-DEV", "INT-DEMO", "INT-UNASSIGNED"}

var (
	ErrInvalid  = errors.New("invalid line allocation")
	ErrNotFound = errors.New("not every line is a live line of this brand")
)

// MaxLines is how many lines one change may name.
const MaxLines = 500

// Line is an internal line and who carries it.
type Line struct {
	SIMID         string    `json:"sim_id"`
	MSISDN        string    `json:"msisdn"`
	ICCID         string    `json:"iccid"`
	Status        string    `json:"status"`
	CustomerID    string    `json:"customer_id,omitempty"`
	AccountID     string    `json:"account_id,omitempty"`
	PlanReference string    `json:"plan_reference,omitempty"`
	Use           string    `json:"use_code"`
	Company       string    `json:"company"`
	CostCenter    string    `json:"cost_center"`
	AssignedUser  string    `json:"assigned_user"`
	Reason        string    `json:"reason"`
	UpdatedBy     string    `json:"updated_by"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Change marks lines as internal, changes who carries them, or with Remove
// makes them customers' lines again. A nil field keeps what is stored.
type Change struct {
	SIMIDs       []string `json:"sim_ids"`
	Use          *string  `json:"use_code"`
	Company      *string  `json:"company"`
	CostCenter   *string  `json:"cost_center"`
	AssignedUser *string  `json:"assigned_user"`
	Remove       bool     `json:"remove"`
	Reason       string   `json:"reason"`
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

func (c *Change) Validate() error {
	slices.Sort(c.SIMIDs)
	c.SIMIDs, c.Reason = slices.Compact(c.SIMIDs), strings.TrimSpace(c.Reason)
	switch {
	case len(c.SIMIDs) == 0 || len(c.SIMIDs) > MaxLines:
		return invalid("name 1 to %d lines in sim_ids", MaxLines)
	case c.Reason == "" || len(c.Reason) > 1000:
		return invalid("a reason is required, up to 1000 letters")
	case c.Use != nil && !slices.Contains(Uses, *c.Use):
		return invalid("use_code must be one of %s", strings.Join(Uses, ", "))
	case c.Remove && (c.Use != nil || c.Company != nil || c.CostCenter != nil || c.AssignedUser != nil):
		return invalid("remove goes with no other field")
	}
	for _, f := range []struct {
		name string
		v    *string
		max  int
	}{{"company", c.Company, 200}, {"cost_center", c.CostCenter, 100}, {"assigned_user", c.AssignedUser, 200}} {
		if f.v == nil {
			continue
		}
		if *f.v = strings.TrimSpace(*f.v); len(*f.v) > f.max {
			return invalid("%s has up to %d letters", f.name, f.max)
		}
	}
	return nil
}

// Changed is a line whose allocation was written. Use is "" once removed.
type Changed struct {
	SIMID, Use string
	At         time.Time
}

type Repository interface {
	List(ctx context.Context, tenantID, brandID string) ([]Line, error)
	// Apply writes the change on all its lines, or fails with ErrNotFound when
	// one is not a live line of the brand.
	Apply(ctx context.Context, tenantID, brandID string, c Change, evidenceID, actor string) ([]Changed, error)
	// Move takes an allocation to the line's new SIM; nil when there is none.
	Move(ctx context.Context, tenantID, simID, newSIMID, actor string) (*Changed, error)
}
