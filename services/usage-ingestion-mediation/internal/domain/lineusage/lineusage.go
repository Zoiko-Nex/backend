// Package lineusage works out what lines used from the carrier's running counts.
package lineusage

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"
)

var ErrInvalid = errors.New("invalid line usage")

// Reading is what the carrier counted on a line at ReadAt.
type Reading struct {
	TenantID, BrandID, Line string
	Internal                bool // a line the company group uses itself
	ReadAt                  time.Time
	Buckets                 []Bucket
}

// Bucket is one allowance's running count in the carrier's own unit.
type Bucket struct {
	Category, Scope, Reference string
	Amount, Unit               string
}

// Key names the allowance among the line's others.
func (b Bucket) Key() string { return b.Category + "|" + b.Scope + "|" + b.Reference }

type factor struct{ times, by int64 }

// The carrier's own limits show a GB is 1024 MB (6 GB is a limit of 6144).
var units = map[string]map[string]factor{
	"DATA":  {"B": {1, 1 << 20}, "KB": {1, 1 << 10}, "MB": {1, 1}, "GB": {1 << 10, 1}, "TB": {1 << 20, 1}},
	"VOICE": {"MINUTE": {1, 1}, "SECOND": {1, 60}},
	"SMS":   {"MESSAGE": {1, 1}},
}

// Unit is what a category is counted in.
var Unit = map[string]string{"DATA": "MB", "VOICE": "MINUTE", "SMS": "MESSAGE"}

var amount = regexp.MustCompile(`^[0-9]{1,13}(\.[0-9]{1,12})?$`)

// Counted answers how to turn the amount into the category's unit. False: the
// carrier sent something we do not know, which is left out and never guessed.
func (b Bucket) Counted() (times, by int64, ok bool) {
	f, ok := units[b.Category][b.Unit]
	return f.times, f.by, ok && amount.MatchString(b.Amount)
}

// Day is the day the use since the last reading belongs to. Lines are read just
// after midnight UTC, so that is the day before.
func (r Reading) Day() time.Time { return r.ReadAt.UTC().Add(-12 * time.Hour).Truncate(24 * time.Hour) }

func (r Reading) Check() error {
	if r.TenantID == "" || r.BrandID == "" || r.Line == "" || r.ReadAt.IsZero() {
		return fmt.Errorf("%w: the reading is incomplete", ErrInvalid)
	}
	return nil
}

// Month is what a brand's lines used in a month.
type Month struct {
	Month    string `json:"month"`
	Category string `json:"category"`
	Unit     string `json:"unit"`
	Internal bool   `json:"internal"`
	Lines    int64  `json:"lines"`  // lines that were read
	Amount   string `json:"amount"` // exact decimal
}

type Repository interface {
	// Lock lets one transaction at a time add to a line. It answers when the
	// line was last read, nil when it never was.
	Lock(ctx context.Context, tenantID, line string) (*time.Time, error)
	// Add stores the bucket's count and adds what is new to the day. With
	// baseline, the count is only where counting starts.
	Add(ctx context.Context, r Reading, b Bucket, baseline bool) error
	Months(ctx context.Context, tenantID, brandID string, from, to time.Time) ([]Month, error)
}
