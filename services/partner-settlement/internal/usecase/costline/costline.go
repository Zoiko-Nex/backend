package costline

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	domain "zoikonex/partner-settlement/internal/domain/costline"
	srun "zoikonex/partner-settlement/internal/domain/settlementrun"
	pgstore "zoikonex/partner-settlement/internal/repository/postgres"
	"zoikonex/partner-settlement/internal/usecase/evidence"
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
	evidence     *evidence.Recorder
}

func NewCostLineUsecase(
	costLineRepo domain.PartnerCostLineRepository,
	outboxRepo srun.OutboxRepository,
	txManager pgstore.TxManager,
	ev *evidence.Recorder,
) CostLineUsecase {
	return &costLineUsecase{
		costLineRepo: costLineRepo,
		outboxRepo:   outboxRepo,
		txManager:    txManager,
		evidence:     ev,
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

		// Evidence (ZN-ADR-012): recorded before the event, which carries its id.
		evidenceID, err := uc.evidence.Record(txCtx, cl.TenantID, cl.BrandID, evidence.AggregatePartnerCostLine, cl.ID,
			"evidence.partner_cost.recorded.v1", map[string]any{
				"cost_line_id":   cl.ID,
				"tenant_id":      cl.TenantID,
				"partner_id":     cl.PartnerID,
				"amount":         cl.CostAmountMinorUnits,
				"currency":       cl.CurrencyCode,
				"fx_rate_id":     cl.FxRateID,
				"fx_rate_source": cl.FxRateSource,
				"timestamp":      cl.RecordedAt,
			})
		if err != nil {
			return err
		}
		cl.EvidenceID, event.EvidenceID = evidenceID, evidenceID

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
		return uc.outboxRepo.Create(txCtx, outbox)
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

		// Evidence (ZN-ADR-012): a reversal is a financial correction.
		evidenceID, err := uc.evidence.Record(txCtx, reversal.TenantID, reversal.BrandID, evidence.AggregatePartnerCostLine, reversal.ID,
			"evidence.partner_cost.reversed.v1", map[string]any{
				"cost_line_id":          reversal.ID,
				"reversed_cost_line_id": cl.ID,
				"tenant_id":             reversal.TenantID,
				"partner_id":            reversal.PartnerID,
				"amount":                reversal.CostAmountMinorUnits,
				"currency":              reversal.CurrencyCode,
				"reason":                reason,
				"reversed_by":           updatedBy,
			})
		if err != nil {
			return err
		}
		reversal.EvidenceID, event.EvidenceID = evidenceID, evidenceID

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
