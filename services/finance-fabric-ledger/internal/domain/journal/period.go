package journal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrPeriodInvalid = errors.New("a period is a month such as 2026-06")
	ErrPeriodClosed  = errors.New("this accounting period is closed")
	ErrPeriodRequest = errors.New("this period cannot be changed")
)

const periodLayout = "2006-01"

// PeriodOf is the ledger period a moment falls in.
func PeriodOf(t time.Time) string { return t.UTC().Format(periodLayout) }

// PeriodChange is one decision to close a month of the books or open it again.
type PeriodChange struct {
	ID        string    `json:"change_id"`
	TenantID  string    `json:"-"`
	Period    string    `json:"period"`
	Closed    bool      `json:"closed"`
	Reason    string    `json:"reason"`
	ChangedBy string    `json:"changed_by"`
	CreatedAt time.Time `json:"created_at"`
}

// Check refuses closing a month that has not ended: everything posted today
// would be refused.
func (c *PeriodChange) Check(now time.Time) error {
	switch {
	case !ValidPeriod(c.Period):
		return ErrPeriodInvalid
	case strings.TrimSpace(c.Reason) == "" || c.ChangedBy == "":
		return fmt.Errorf("%w: reason is required", ErrPeriodRequest)
	case c.Closed && c.Period >= PeriodOf(now):
		return fmt.Errorf("%w: %s has not ended", ErrPeriodRequest, c.Period)
	}
	return nil
}

func ValidPeriod(p string) bool {
	_, err := time.Parse(periodLayout, p)
	return err == nil && len(p) == len(periodLayout)
}

type PeriodRepository interface {
	// PeriodClosed must be called within a transaction: the answer holds until it
	// ends, because closing waits for it.
	PeriodClosed(ctx context.Context, tenantID, period string) (bool, error)
	// AddPeriodChange must be called within a transaction. It is false when the
	// period is already so.
	AddPeriodChange(ctx context.Context, c *PeriodChange) (bool, error)
	// ListPeriodChanges answers the decisions, newest first.
	ListPeriodChanges(ctx context.Context, tenantID, period string, limit, offset int) ([]PeriodChange, error)
}
