package missedpayment

import (
	"context"
	"time"
)

type Repository interface {
	SaveSettings(ctx context.Context, s *Settings) error
	GetSettings(ctx context.Context, tenantID, brandID string) (*Settings, error)
	// WorkingSettings reads every tenant's brands the scheduler works: those
	// switched on, and those switched off with a bill still being followed, so a
	// suspended customer who pays is still restored, or with a step finished since
	// a time whose customer was not told yet.
	WorkingSettings(ctx context.Context, since time.Time) ([]Settings, error)

	// AddCase answers false when the bill already has a case, here or one that
	// staff run by hand (dunning.cases).
	AddCase(ctx context.Context, c *Case) (bool, error)
	// Live lists the brand's cases that are open or suspended.
	Live(ctx context.Context, tenantID, brandID string) ([]Case, error)
	List(ctx context.Context, tenantID, brandID, status string, limit, offset int) ([]Case, error)
	// Lock reads a case with its steps and holds it until the transaction ends.
	Lock(ctx context.Context, tenantID, id string) (*Case, error)
	SaveCase(ctx context.Context, c *Case) error
	// PutStep adds a step, or brings a dropped one back.
	PutStep(ctx context.Context, s Step) error
	SaveStep(ctx context.Context, s *Step) error
	GetStep(ctx context.Context, tenantID, stepID string) (*Step, error)

	// Untold lists the brand's steps finished since a time whose customer was not
	// told yet and for whom the news is still true.
	Untold(ctx context.Context, tenantID, brandID string, since time.Time) ([]Step, error)

	// InDispute reports whether the bill has an open dispute.
	InDispute(ctx context.Context, tenantID, invoiceID string) (bool, error)
}
