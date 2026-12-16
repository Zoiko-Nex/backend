package connector

import (
	"context"
	"encoding/json"
	"errors"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	"zoikonex/integration-ecosystem/internal/domain/providercatalog"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// ConnectorUsecase orchestrates all connector lifecycle operations.
// ErrInvalidUATMode is an unknown uat_mode value.
var ErrInvalidUATMode = errors.New("uat_mode must be PROVIDER_SANDBOX or PRODUCTION_TEST_SUBSCRIBERS")

// ErrConnectorNotFound means no connector with that id belongs to the caller's
// tenant. Another tenant's connector and a missing one are the same error, so
// a lifecycle call cannot be used to learn which connector ids exist (#71).
var ErrConnectorNotFound = errors.New("connector not found")

type ConnectorUsecase interface {
	RegisterConnector(ctx context.Context, req RegisterConnectorRequest) error
	ActivateConnector(ctx context.Context, id string) error
	CertifyConnector(ctx context.Context, id, certifiedBy string) error
	// OpenSandbox moves a connector into SANDBOX (UAT). Reached only through a
	// governed SANDBOX activation request.
	OpenSandbox(ctx context.Context, id string) error
	SuspendConnector(ctx context.Context, id, reason string) error
	// ResumeConnector ends a suspension and returns the state it went back to.
	ResumeConnector(ctx context.Context, id string) (string, error)
	// SetTimeout changes the time limit of provider calls and records who did it.
	SetTimeout(ctx context.Context, id string, timeoutMs int, actor string) (*connector.Connector, error)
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
	// UATMode — see connector.Connector.UATMode. Empty means PROVIDER_SANDBOX.
	UATMode string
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
	// A listed provider's fixed settings come from the catalogue: a setting
	// left out is filled, one that contradicts it is refused (#172).
	if p, ok := providercatalog.Lookup(req.ProviderName); ok {
		s := providercatalog.Settings{ConnectorType: req.ConnectorType, AuthType: req.AuthType, BaseURL: req.BaseURL,
			APIVersion: req.APIVersion, UATMode: req.UATMode, TimeoutMs: req.TimeoutMs}
		if err := p.Apply(&s); err != nil {
			return err
		}
		req.ConnectorType, req.AuthType, req.BaseURL = s.ConnectorType, s.AuthType, s.BaseURL
		req.APIVersion, req.UATMode, req.TimeoutMs = s.APIVersion, s.UATMode, s.TimeoutMs
	}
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

		if req.UATMode != "" {
			if !guardrail.ValidUATMode(req.UATMode) {
				return ErrInvalidUATMode
			}
			c.UATMode = req.UATMode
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
			return ErrConnectorNotFound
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

// OpenSandbox takes a DRAFT or CONTRACTED connector to SANDBOX, where UAT runs.
// Idempotent for a connector already in SANDBOX. A connector already CERTIFIED
// or live is refused: dropping a live connection back into UAT mode would
// silently narrow who it may serve.
func (u *connectorUsecase) OpenSandbox(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if c == nil {
			return ErrConnectorNotFound
		}
		if c.Status == connector.StatusSandbox {
			return nil
		}

		var events []*connector.ConnectorEvent
		if c.Status == connector.StatusDraft {
			event, err := c.Contract()
			if err != nil {
				return err
			}
			events = append(events, event)
		}
		event, err := c.EnterSandbox()
		if err != nil {
			return err
		}
		events = append(events, event)

		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}
		for _, event := range events {
			payload, err := json.Marshal(event)
			if err != nil {
				return err
			}
			if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
				AggregateType: "Connector",
				AggregateID:   c.ConnectorID,
				EventType:     event.EventType,
				PayloadJSON:   string(payload),
				Status:        "PENDING",
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (u *connectorUsecase) ActivateConnector(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if c == nil {
			return ErrConnectorNotFound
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
			return ErrConnectorNotFound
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

// change loads a connector, applies mutate and stores it together with the event
// mutate returns, in one transaction.
func (u *connectorUsecase) change(ctx context.Context, id string, mutate func(*connector.Connector) (eventType string, event any, err error)) (*connector.Connector, error) {
	var out *connector.Connector
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if c == nil {
			return ErrConnectorNotFound
		}
		eventType, event, err := mutate(c)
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
		out = c
		return u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "Connector",
			AggregateID:   c.ConnectorID,
			EventType:     eventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (u *connectorUsecase) ResumeConnector(ctx context.Context, id string) (string, error) {
	c, err := u.change(ctx, id, func(c *connector.Connector) (string, any, error) {
		event, err := c.Resume()
		if err != nil {
			return "", nil, err
		}
		return event.EventType, event, nil
	})
	if err != nil {
		return "", err
	}
	return c.Status, nil
}

func (u *connectorUsecase) SetTimeout(ctx context.Context, id string, timeoutMs int, actor string) (*connector.Connector, error) {
	return u.change(ctx, id, func(c *connector.Connector) (string, any, error) {
		from := c.TimeoutMs
		if err := c.SetTimeout(timeoutMs); err != nil {
			return "", nil, err
		}
		return "ConnectorTimeoutChanged", map[string]any{
			"connector_id": c.ConnectorID, "tenant_id": c.TenantID, "changed_by": actor,
			"timeout_ms_from": from, "timeout_ms_to": c.TimeoutMs,
		}, nil
	})
}

func (u *connectorUsecase) RetireConnector(ctx context.Context, id string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if c == nil {
			return ErrConnectorNotFound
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
