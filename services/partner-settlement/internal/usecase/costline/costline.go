package costline

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	domain "zoikonex/partner-settlement/internal/domain/costline"
	srun "zoikonex/partner-settlement/internal/domain/settlementrun"
	pgstore "zoikonex/partner-settlement/internal/repository/postgres"
)

type CostLineUsecase interface {
	RecordCostLine(ctx context.Context, tenantID, brandID, partnerID, partnerName, ratedChargeID, settlementType string, costMinorUnits int64, revenueMinorUnits *int64, sharePct *string, currencyCode, roundingPolicyID, settlementPeriod, fxRateID, fxRateSource string, fxRateTimestamp *time.Time, policyVersionID, createdBy string) (*domain.PartnerCostLine, error)
	ReverseCostLine(ctx context.Context, tenantID, costLineID, reason, updatedBy string) (*domain.PartnerCostLine, error)
	GetCostLine(ctx context.Context, tenantID, costLineID string) (*domain.PartnerCostLine, error)
	ListCostLines(ctx context.Context, tenantID, partnerID, settlementType, status string, limit int, cursor string) ([]domain.PartnerCostLine, string, error)
	SumByPartner(ctx context.Context, tenantID, partnerID, currencyCode string) (int64, error)
	SumBySettlementType(ctx context.Context, tenantID, currencyCode string) (map[string]int64, error)
}

type costLineUsecase struct {
	costLineRepo domain.PartnerCostLineRepository
	outboxRepo   srun.OutboxRepository
	txManager    pgstore.TxManager
}

func NewCostLineUsecase(
	costLineRepo domain.PartnerCostLineRepository,
	outboxRepo srun.OutboxRepository,
	txManager pgstore.TxManager,
) CostLineUsecase {
	return &costLineUsecase{
		costLineRepo: costLineRepo,
		outboxRepo:   outboxRepo,
		txManager:    txManager,
	}
}

func (uc *costLineUsecase) RecordCostLine(ctx context.Context, tenantID, brandID, partnerID, partnerName, ratedChargeID, settlementType string, costMinorUnits int64, revenueMinorUnits *int64, sharePct *string, currencyCode, roundingPolicyID, settlementPeriod, fxRateID, fxRateSource string, fxRateTimestamp *time.Time, policyVersionID, createdBy string) (*domain.PartnerCostLine, error) {
	cl := &domain.PartnerCostLine{}
	id := generateUUID()

	event, err := cl.Record(id, tenantID, brandID, partnerID, partnerName, ratedChargeID, settlementType, costMinorUnits, revenueMinorUnits, sharePct, currencyCode, roundingPolicyID, settlementPeriod, fxRateID, fxRateSource, fxRateTimestamp, policyVersionID, createdBy)
	if err != nil {
		return nil, err
	}

	err = uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := uc.costLineRepo.Create(txCtx, cl); err != nil {
			return err
		}

		eventName := "settlement.partner_cost.recorded.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &srun.Outbox{
			AggregateType: "partner_cost_line",
			AggregateID:   cl.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		if err := uc.outboxRepo.Create(txCtx, outbox); err != nil {
			return err
		}

		// Evidence outbox event per ADR-006
		evidencePayload, _ := json.Marshal(map[string]any{
			"evidence_type":  "PartnerCostRecorded",
			"cost_line_id":   cl.ID,
			"tenant_id":      cl.TenantID,
			"partner_id":     cl.PartnerID,
			"amount":         cl.CostAmountMinorUnits,
			"currency":       cl.CurrencyCode,
			"fx_rate_id":     cl.FxRateID,
			"fx_rate_source": cl.FxRateSource,
			"timestamp":      cl.RecordedAt,
		})
		evidenceOutbox := &srun.Outbox{
			AggregateType: "evidence",
			AggregateID:   cl.ID,
			EventType:     "evidence.partner_cost.recorded.v1",
			PayloadJSON:   string(evidencePayload),
		}
		return uc.outboxRepo.Create(txCtx, evidenceOutbox)
	})

	if err != nil {
		return nil, err
	}
	return cl, nil
}

func (uc *costLineUsecase) ReverseCostLine(ctx context.Context, tenantID, costLineID, reason, updatedBy string) (*domain.PartnerCostLine, error) {
	var reversal *domain.PartnerCostLine

	err := uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		cl, err := uc.costLineRepo.GetByID(txCtx, tenantID, costLineID)
		if err != nil {
			return err
		}
		if cl == nil {
			return domain.ErrCostLineNotFound
		}

		reversalID := generateUUID()
		rev, event, err := cl.Reverse(reversalID, reason, updatedBy)
		if err != nil {
			return err
		}
		reversal = rev

		if err := uc.costLineRepo.Update(txCtx, cl); err != nil {
			return err
		}
		if err := uc.costLineRepo.Create(txCtx, reversal); err != nil {
			return err
		}

		eventName := "settlement.partner_cost.reversed.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &srun.Outbox{
			AggregateType: "partner_cost_line",
			AggregateID:   reversal.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})

	if err != nil {
		return nil, err
	}
	return reversal, nil
}

func (uc *costLineUsecase) GetCostLine(ctx context.Context, tenantID, costLineID string) (*domain.PartnerCostLine, error) {
	cl, err := uc.costLineRepo.GetByID(ctx, tenantID, costLineID)
	if err != nil {
		return nil, err
	}
	if cl == nil {
		return nil, domain.ErrCostLineNotFound
	}
	return cl, nil
}

func (uc *costLineUsecase) ListCostLines(ctx context.Context, tenantID, partnerID, settlementType, status string, limit int, cursor string) ([]domain.PartnerCostLine, string, error) {
	return uc.costLineRepo.ListByTenant(ctx, tenantID, partnerID, settlementType, status, limit, cursor)
}

func (uc *costLineUsecase) SumByPartner(ctx context.Context, tenantID, partnerID, currencyCode string) (int64, error) {
	return uc.costLineRepo.SumByPartner(ctx, tenantID, partnerID, currencyCode)
}

func (uc *costLineUsecase) SumBySettlementType(ctx context.Context, tenantID, currencyCode string) (map[string]int64, error) {
	return uc.costLineRepo.SumBySettlementType(ctx, tenantID, currencyCode)
}

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
