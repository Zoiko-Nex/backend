// Package lineusage reads each line in service once a day at the carrier and
// passes the reading on.
package lineusage

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"zoikonex/order-management-provisioning/internal/domain/lineaction"
	dom "zoikonex/order-management-provisioning/internal/domain/lineusage"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
)

const (
	// pause keeps well under the 4 calls a second the carrier allows.
	pause = 500 * time.Millisecond
	// giveUp failures in a row leave a brand alone until the next hour.
	giveUp = 3
	// callWait bounds one reading.
	callWait = 20 * time.Second
)

// Gateway reads a line at the carrier. It changes nothing there.
type Gateway interface {
	Configured(tenantID, brandID string) bool
	LineUsage(ctx context.Context, l *lineaction.Line) (*lineaction.Usage, error)
}

type Usecase struct {
	Repo    dom.Repository
	Gateway Gateway
	Outbox  outbox.OutboxRepository
	Logger  *slog.Logger
	Now     func() time.Time
	Pause   time.Duration // 0: the usual one
}

// Start reads what is due at once and then every hour.
func (u *Usecase) Start(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		u.ReadDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ReadDue reads every line not read today (UTC). A line that cannot be read
// waits for tomorrow: the next reading holds what this one missed.
func (u *Usecase) ReadDue(ctx context.Context) {
	day := u.Now().UTC().Truncate(24 * time.Hour)
	brands, err := u.Repo.Brands(ctx, day)
	if err != nil {
		u.Logger.Error("line usage not read", slog.String("error", err.Error()))
		return
	}
	for _, b := range brands {
		if !u.Gateway.Configured(b.TenantID, b.BrandID) {
			continue
		}
		read, failed, err := u.readBrand(ctx, b, day)
		log := u.Logger.With(slog.String("tenant_id", b.TenantID), slog.String("brand_id", b.BrandID), slog.Int("read", read), slog.Int("failed", failed))
		if err != nil {
			log.Error("line usage: some lines were not read", slog.String("alert", "LINE_USAGE_NOT_READ"), slog.String("error", err.Error()))
		} else {
			log.Info("line usage read")
		}
	}
}

// readBrand answers the last error, nil when every line was read.
func (u *Usecase) readBrand(ctx context.Context, b dom.Brand, day time.Time) (read, failed int, last error) {
	wait := u.Pause
	if wait == 0 {
		wait = pause
	}
	for inRow := 0; inRow < giveUp; {
		d, err := u.Repo.Take(ctx, b, day)
		if err != nil {
			return read, failed, err
		}
		if d == nil {
			break
		}
		if err := u.readLine(ctx, d); err != nil {
			failed, inRow, last = failed+1, inRow+1, err
		} else {
			read, inRow = read+1, 0
		}
		select {
		case <-ctx.Done():
			return read, failed, ctx.Err()
		case <-time.After(wait):
		}
	}
	return read, failed, last
}

func (u *Usecase) readLine(ctx context.Context, d *dom.Due) error {
	call, cancel := context.WithTimeout(ctx, callWait)
	defer cancel()
	usage, err := u.Gateway.LineUsage(call, &d.Line)
	if err != nil {
		return err
	}
	b, err := json.Marshal(map[string]any{"tenant_id": d.TenantID, "brand_id": d.BrandID, "sim_id": d.SIMID, "internal": d.Internal,
		"read_at": usage.ReadAt.UTC(), "buckets": usage.Allowances, "timestamp": usage.ReadAt.UTC()})
	if err != nil {
		return err
	}
	return u.Outbox.Create(ctx, &outbox.Outbox{AggregateType: "LineUsage", AggregateID: d.SIMID, EventType: dom.EventRead, PayloadJSON: string(b), Status: "PENDING"})
}
