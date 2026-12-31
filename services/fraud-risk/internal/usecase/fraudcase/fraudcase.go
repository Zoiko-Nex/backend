package fraudcase

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"zoikonex/fraud-risk/internal/domain/fraudcase"
	"zoikonex/fraud-risk/internal/repository/postgres"
)

// FraudCaseUsecase defines the application-level operations for fraud case management.
// Every state-changing operation uses a transactional boundary to atomically
// persist the state change and the outbox event (P0-4 compliance).
type FraudCaseUsecase interface {
	OpenCase(ctx context.Context, tenantID, brandID, caseType, description string, riskScore int, customerID, subscriberID, accountID, reportChannel string) (*fraudcase.FraudCase, error)
	GetCase(ctx context.Context, tenantID, caseID string) (*fraudcase.FraudCase, error)
	InvestigateCase(ctx context.Context, tenantID, caseID, assignedTo, updatedBy string) error
	EscalateCase(ctx context.Context, tenantID, caseID, reason, updatedBy string) error
	ResolveCase(ctx context.Context, tenantID, caseID, resolutionNotes, recommendedAction, updatedBy string, fraudConfirmed *bool) error
	MarkFalsePositive(ctx context.Context, tenantID, caseID, reason, updatedBy string) error
	CloseCase(ctx context.Context, tenantID, caseID, updatedBy string) error
	UpdateRiskScore(ctx context.Context, tenantID, caseID string, newScore int, updatedBy string) error
	ListCases(ctx context.Context, tenantID, status, caseType, riskLevel string, limit int, cursor string) ([]fraudcase.FraudCase, string, error)
	ListByCustomer(ctx context.Context, tenantID, customerID string, limit int) ([]fraudcase.FraudCase, error)
	// HasOpenCase reports whether the account or customer has an open case.
	HasOpenCase(ctx context.Context, tenantID, accountID, customerID string) (bool, error)
	GetDashboard(ctx context.Context, tenantID string) (map[string]int, error)
	// SIMSwapMetrics summarises SIM_SWAP_FRAUD cases detected in [from, to).
	SIMSwapMetrics(ctx context.Context, tenantID string, from, to time.Time) (*fraudcase.SIMSwapMetrics, error)
}

func (u *fraudCaseUsecase) HasOpenCase(ctx context.Context, tenantID, accountID, customerID string) (bool, error) {
	id, err := u.repo.FindOpenCaseForSubject(ctx, tenantID, fraudcase.CaseSubject{AccountID: accountID, CustomerID: customerID})
	return id != "", err
}

type fraudCaseUsecase struct {
	repo       fraudcase.FraudCaseRepository
	outboxRepo fraudcase.OutboxRepository
	txManager  postgres.TxManager
}

func NewFraudCaseUsecase(
	repo fraudcase.FraudCaseRepository,
	outboxRepo fraudcase.OutboxRepository,
	txManager postgres.TxManager,
) FraudCaseUsecase {
	return &fraudCaseUsecase{
		repo:       repo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (u *fraudCaseUsecase) OpenCase(ctx context.Context, tenantID, brandID, caseType, description string, riskScore int, customerID, subscriberID, accountID, reportChannel string) (*fraudcase.FraudCase, error) {
	var created *fraudcase.FraudCase

	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		fc := &fraudcase.FraudCase{}
		event, err := fc.Open(uuid.NewString(), tenantID, brandID, caseType, description, riskScore, customerID, subscriberID, accountID, reportChannel)
		if err != nil {
			return err
		}

		if err := u.repo.Create(ctx, fc); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &fraudcase.Outbox{
			AggregateType: "FraudCase",
			AggregateID:   fc.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		if err := u.outboxRepo.Create(ctx, outboxMsg); err != nil {
			return err
		}

		created = fc
		return nil
	})

	return created, err
}

func (u *fraudCaseUsecase) GetCase(ctx context.Context, tenantID, caseID string) (*fraudcase.FraudCase, error) {
	fc, err := u.repo.GetByID(ctx, tenantID, caseID)
	if err != nil {
		return nil, err
	}
	if fc == nil {
		return nil, fraudcase.ErrCaseNotFound
	}
	return fc, nil
}

func (u *fraudCaseUsecase) InvestigateCase(ctx context.Context, tenantID, caseID, assignedTo, updatedBy string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		fc, err := u.repo.GetByID(ctx, tenantID, caseID)
		if err != nil {
			return err
		}
		if fc == nil {
			return fraudcase.ErrCaseNotFound
		}

		event, err := fc.Investigate(assignedTo, updatedBy)
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, fc); err != nil {
			return err
		}

		return u.publishEvent(ctx, "FraudCase", fc.ID, event.EventType, event)
	})
}

func (u *fraudCaseUsecase) EscalateCase(ctx context.Context, tenantID, caseID, reason, updatedBy string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		fc, err := u.repo.GetByID(ctx, tenantID, caseID)
		if err != nil {
			return err
		}
		if fc == nil {
			return fraudcase.ErrCaseNotFound
		}

		event, err := fc.Escalate(reason, updatedBy)
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, fc); err != nil {
			return err
		}

		return u.publishEvent(ctx, "FraudCase", fc.ID, event.EventType, event)
	})
}

func (u *fraudCaseUsecase) ResolveCase(ctx context.Context, tenantID, caseID, resolutionNotes, recommendedAction, updatedBy string, fraudConfirmed *bool) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		fc, err := u.repo.GetByID(ctx, tenantID, caseID)
		if err != nil {
			return err
		}
		if fc == nil {
			return fraudcase.ErrCaseNotFound
		}

		event, err := fc.Resolve(resolutionNotes, recommendedAction, updatedBy, fraudConfirmed)
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, fc); err != nil {
			return err
		}

		return u.publishEvent(ctx, "FraudCase", fc.ID, event.EventType, event)
	})
}

func (u *fraudCaseUsecase) MarkFalsePositive(ctx context.Context, tenantID, caseID, reason, updatedBy string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		fc, err := u.repo.GetByID(ctx, tenantID, caseID)
		if err != nil {
			return err
		}
		if fc == nil {
			return fraudcase.ErrCaseNotFound
		}

		event, err := fc.MarkFalsePositive(reason, updatedBy)
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, fc); err != nil {
			return err
		}

		return u.publishEvent(ctx, "FraudCase", fc.ID, event.EventType, event)
	})
}

func (u *fraudCaseUsecase) CloseCase(ctx context.Context, tenantID, caseID, updatedBy string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		fc, err := u.repo.GetByID(ctx, tenantID, caseID)
		if err != nil {
			return err
		}
		if fc == nil {
			return fraudcase.ErrCaseNotFound
		}

		event, err := fc.Close(updatedBy)
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, fc); err != nil {
			return err
		}

		return u.publishEvent(ctx, "FraudCase", fc.ID, event.EventType, event)
	})
}

func (u *fraudCaseUsecase) UpdateRiskScore(ctx context.Context, tenantID, caseID string, newScore int, updatedBy string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		fc, err := u.repo.GetByID(ctx, tenantID, caseID)
		if err != nil {
			return err
		}
		if fc == nil {
			return fraudcase.ErrCaseNotFound
		}

		event, err := fc.UpdateRiskScore(newScore, updatedBy)
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, fc); err != nil {
			return err
		}

		return u.publishEvent(ctx, "FraudCase", fc.ID, event.EventType, event)
	})
}

func (u *fraudCaseUsecase) ListCases(ctx context.Context, tenantID, status, caseType, riskLevel string, limit int, cursor string) ([]fraudcase.FraudCase, string, error) {
	if tenantID == "" {
		return nil, "", errors.New("tenant ID is required")
	}
	return u.repo.ListByTenant(ctx, tenantID, status, caseType, riskLevel, limit, cursor)
}

func (u *fraudCaseUsecase) ListByCustomer(ctx context.Context, tenantID, customerID string, limit int) ([]fraudcase.FraudCase, error) {
	if tenantID == "" || customerID == "" {
		return nil, errors.New("tenant ID and customer ID are required")
	}
	return u.repo.ListByCustomer(ctx, tenantID, customerID, limit)
}

func (u *fraudCaseUsecase) GetDashboard(ctx context.Context, tenantID string) (map[string]int, error) {
	if tenantID == "" {
		return nil, errors.New("tenant ID is required")
	}
	return u.repo.CountByStatus(ctx, tenantID)
}

// ─── Helpers ────────────────────────────────────────────────────────────────

func (u *fraudCaseUsecase) publishEvent(ctx context.Context, aggregateType, aggregateID, eventType string, event any) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}

	outboxMsg := &fraudcase.Outbox{
		AggregateType: aggregateType,
		AggregateID:   aggregateID,
		EventType:     eventType,
		PayloadJSON:   string(payload),
		Status:        "PENDING",
	}

	return u.outboxRepo.Create(ctx, outboxMsg)
}

// ErrInvalidPeriod refuses a metrics period whose end is not after its start.
var ErrInvalidPeriod = errors.New("the period's end must be after its start")

func (u *fraudCaseUsecase) SIMSwapMetrics(ctx context.Context, tenantID string, from, to time.Time) (*fraudcase.SIMSwapMetrics, error) {
	if !to.After(from) {
		return nil, ErrInvalidPeriod
	}
	return u.repo.SIMSwapMetrics(ctx, tenantID, from, to)
}
