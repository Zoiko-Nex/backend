package journal

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"zoikonex/finance-fabric-ledger/internal/domain/journal"
	"zoikonex/finance-fabric-ledger/internal/domain/outbox"
	pgstore "zoikonex/finance-fabric-ledger/internal/repository/postgres"
)

// ChangePeriod closes a month of a tenant's books, or opens it again. Asking for
// what already is changes nothing.
func (u *journalUsecase) ChangePeriod(ctx context.Context, c journal.PeriodChange) (*journal.PeriodChange, error) {
	if err := c.Check(time.Now()); err != nil {
		return nil, err
	}
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		added, err := u.repo.AddPeriodChange(ctx, &c)
		if err != nil {
			return err
		}
		event := "finance.accounting_period.reopened.v1"
		if c.Closed {
			event = "finance.accounting_period.closed.v1"
		}
		if !added {
			return fmt.Errorf("%w: it is already so", journal.ErrPeriodRequest)
		}
		payload, err := json.Marshal(map[string]any{"tenant_id": c.TenantID, "change": c,
			"correlation_id": pgstore.GetCorrelationID(ctx), "timestamp": c.CreatedAt})
		if err != nil {
			return err
		}
		return u.outboxRepo.Create(ctx, &outbox.Outbox{AggregateType: "AccountingPeriod", AggregateID: c.ID,
			EventType: event, PayloadJSON: string(payload), Status: "PENDING", TenantID: c.TenantID})
	})
	return &c, err
}

func (u *journalUsecase) PeriodClosed(ctx context.Context, tenantID, period string) (closed bool, err error) {
	if !journal.ValidPeriod(period) {
		return false, journal.ErrPeriodInvalid
	}
	err = u.txManager.WithinTransaction(ctx, func(ctx context.Context) (err error) {
		closed, err = u.repo.PeriodClosed(ctx, tenantID, period)
		return err
	})
	return closed, err
}

func (u *journalUsecase) PeriodChanges(ctx context.Context, tenantID, period string, limit, offset int) ([]journal.PeriodChange, error) {
	return u.repo.ListPeriodChanges(ctx, tenantID, period, limit, offset)
}

// openPeriod refuses posting into a closed month, inside the posting's transaction.
func (u *journalUsecase) openPeriod(ctx context.Context, tenantID, period string) error {
	if !journal.ValidPeriod(period) {
		return journal.ErrPeriodInvalid
	}
	closed, err := u.repo.PeriodClosed(ctx, tenantID, period)
	if err == nil && closed {
		err = fmt.Errorf("%w: %s", journal.ErrPeriodClosed, period)
	}
	return err
}
