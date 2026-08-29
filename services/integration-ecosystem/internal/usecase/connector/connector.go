package connector

import (
	"context"
	"encoding/json"
	"errors"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// ConnectorUsecase orchestrates all connector lifecycle operations.
type ConnectorUsecase interface {
	RegisterConnector(ctx context.Context, req RegisterConnectorRequest) error
	ActivateConnector(ctx context.Context, id string) error
	CertifyConnector(ctx context.Context, id, certifiedBy string) error
	SuspendConnector(ctx context.Context, id, reason string) error
	RetireConnector(ctx context.Context, id string) error
	GetConnector(ctx context.Context, id string) (*connector.Connector, error)
	ListConnectors(ctx context.Context, tenantID, connType, status string) ([]connector.Connector, error)
}

// RegisterConnectorRequest carries the inputs for registering a new connector.
//
// The second block is what makes a connector callable. Those columns have existed
// since migration 000001 but were never settable through the API, so every
// connector was registered without a base_url — a catalogue entry that could never
// be dialled.
type RegisterConnectorRequest struct {
	ConnectorID         string
	TenantID            string
	BrandID             string
	DataResidencyRegion string
	ConnectorName       string
	ConnectorType       string
	ProviderName        string
	AuthType            string
	VaultCredentialPath string

	BaseURL            string
	APIVersion         string
	HealthCheckURL     string
	ContractVersion    string
	TimeoutMs          int
	RateLimitPerMinute int
	RetryPolicy        *connector.RetryPolicy

	// ED-2026-08 §4.1 topology. Independent governed attributes — none is derived
	// from tenancy_mode (AC-11).
	TenancyMode         string
	ContractingEntity   string
	CredentialScope     string
	FundsFlowMode       string
	MerchantOrPayeeRole string
	RegulatedRole       string
	DataProcessingRole  string
	RevenuePresentation string
	ArrangementVersion  string
}

type connectorUsecase struct {
	repo       connector.ConnectorRepository
	outboxRepo outbox.OutboxRepository
	txManager  postgres.TxManager
}

func NewConnectorUsecase(
	repo connector.ConnectorRepository,
	outboxRepo outbox.OutboxRepository,
	txManager postgres.TxManager,
) ConnectorUsecase {
	return &connectorUsecase{
		repo:       repo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (u *connectorUsecase) RegisterConnector(ctx context.Context, req RegisterConnectorRequest) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c := &connector.Connector{}
		event, err := c.Register(
			req.ConnectorID, req.TenantID, req.BrandID,
			req.DataResidencyRegion, req.ConnectorName,
			req.ConnectorType, req.ProviderName,
			req.AuthType, req.VaultCredentialPath,
		)
		if err != nil {
			return err
		}

		// Applied after Register so its defaults (TimeoutMs 5000) are in place and
		// can be overridden, and so a bad base_url fails before anything is written.
		if err := c.ApplyCallableConfig(
			req.BaseURL, req.APIVersion, req.HealthCheckURL, req.ContractVersion,
			req.TimeoutMs, req.RateLimitPerMinute, req.RetryPolicy,
		); err != nil {
			return err
		}

		if err := c.ApplyTopology(
			req.TenancyMode, req.ContractingEntity, req.CredentialScope, req.FundsFlowMode,
			req.MerchantOrPayeeRole, req.RegulatedRole, req.DataProcessingRole,
			req.RevenuePresentation, req.ArrangementVersion,
		); err != nil {
			return err
		}

		if err := u.repo.Create(ctx, c); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Connector",
			AggregateID:   c.ConnectorID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		})
	})
}

// CertifyConnector records that the applicable §11.3 gates have passed
// (INT-LCM-004). It is the only way a connector reaches CERTIFIED, and only a
// CERTIFIED connector can be activated.
//
// It is not exposed as a route of its own. The governed activation flow calls
// it after every §10 condition has been checked and a second identity has
// approved — which is what makes certification mean something. A connector
// cannot certify itself into ACTIVE by asking.
func (u *connectorUsecase) CertifyConnector(ctx context.Context, id, certifiedBy string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("connector not found")
		}
		// Certifying something already certified or already live is a no-op rather
		// than an error: the approval flow is idempotent on retry, and re-stamping
		// is refused by the domain anyway.
		if c.Status == connector.StatusCertified || c.Status == connector.StatusActive {
			return nil
		}

		event, err := c.Certify(certifiedBy)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Connector",
			AggregateID:   c.ConnectorID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		})
	})
}

func (u *connectorUsecase) ActivateConnector(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("connector not found")
		}

		event, err := c.Activate()
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Connector",
			AggregateID:   c.ConnectorID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		})
	})
}

func (u *connectorUsecase) SuspendConnector(ctx context.Context, id, reason string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("connector not found")
		}

		event, err := c.Suspend(reason)
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Connector",
			AggregateID:   c.ConnectorID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		})
	})
}

func (u *connectorUsecase) RetireConnector(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("connector not found")
		}

		event, err := c.Retire()
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Connector",
			AggregateID:   c.ConnectorID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		})
	})
}

func (u *connectorUsecase) GetConnector(ctx context.Context, id string) (*connector.Connector, error) {
	return u.repo.GetByID(ctx, id)
}

func (u *connectorUsecase) ListConnectors(ctx context.Context, tenantID, connType, status string) ([]connector.Connector, error) {
	return u.repo.ListByTenant(ctx, tenantID, connType, status)
}
