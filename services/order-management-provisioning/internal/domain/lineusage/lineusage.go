// Package lineusage is the daily reading of what the carrier counted on each
// line. The readings are kept by usage-ingestion-mediation and never charged from.
package lineusage

import (
	"context"
	"time"

	"zoikonex/order-management-provisioning/internal/domain/lineaction"
)

// EventRead carries one reading, without the line's number.
const EventRead = "ordering.line.usage_read.v1"

// Brand has lines that were not read today.
type Brand struct{ TenantID, BrandID string }

// Due is a line to read now.
type Due struct {
	lineaction.Line
	Internal bool
}

type Repository interface {
	Brands(ctx context.Context, day time.Time) ([]Brand, error)
	// Take marks one line of the brand as read on day and answers it, nil when
	// none is left. Nobody else gets the same line that day.
	Take(ctx context.Context, b Brand, day time.Time) (*Due, error)
}
