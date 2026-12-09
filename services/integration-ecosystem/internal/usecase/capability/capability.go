// Package capability manages the Partner Capability Matrix — the registry of
// which operations each connector exposes (v2.2 §4.18 service #2).
//
// Registering an operation is a privileged, deliberate act: it is what turns a
// provider path into something the platform will call with real credentials. The
// certification lifecycle here is the §11 sandbox gate.
package capability

import (
	"context"
	"errors"
	"fmt"
	"time"

	domcap "zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

var (
	ErrConnectorNotFound = errors.New("connector not found")
	ErrOperationNotFound = errors.New("operation not found")
)

// RegisterRequest carries the inputs for adding an operation.
type RegisterRequest struct {
	OperationID   string
	ConnectorID   string
	TenantID      string
	OperationName string
	HTTPMethod    string
	PathTemplate  string
	StaticHeaders map[string]string
	TimeoutMs     int
	IsRetryable   bool
	Description   string
	CorrelationID string
}

// Usecase is the capability matrix port.
type Usecase interface {
	Register(ctx context.Context, req RegisterRequest) (*domcap.Operation, error)
	List(ctx context.Context, connectorID string) ([]domcap.Operation, error)
	Get(ctx context.Context, operationID string) (*domcap.Operation, error)
	Certify(ctx context.Context, operationID, status, actor string) (*domcap.Operation, error)
	// SetCompletionDeadline records (or, with nil, clears) how long a PENDING
	// invocation of the operation may wait for its completing callback.
	SetCompletionDeadline(ctx context.Context, operationID string, seconds *int, actor string) (*domcap.Operation, error)
	Delete(ctx context.Context, operationID string) error
}

type usecase struct {
	operations domcap.OperationRepository
	connectors connector.ConnectorRepository
	outboxRepo outbox.OutboxRepository
	txManager  postgres.TxManager
	newID      func() string
}

func NewUsecase(
	operations domcap.OperationRepository,
	connectors connector.ConnectorRepository,
	outboxRepo outbox.OutboxRepository,
	txManager postgres.TxManager,
	newID func() string,
) Usecase {
	return &usecase{operations: operations, connectors: connectors, outboxRepo: outboxRepo, txManager: txManager, newID: newID}
}

func (u *usecase) Register(ctx context.Context, req RegisterRequest) (*domcap.Operation, error) {
	// The connector must exist in this tenant. Without this check an operator
	// could attach operations to a connector id belonging to someone else and the
	// foreign key alone would happily accept it.
	conn, err := u.connectors.GetByID(ctx, req.ConnectorID)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, ErrConnectorNotFound
	}

	now := time.Now().UTC()
	op := &domcap.Operation{
		OperationID:         req.OperationID,
		ConnectorID:         req.ConnectorID,
		TenantID:            conn.TenantID,
		OperationName:       req.OperationName,
		HTTPMethod:          req.HTTPMethod,
		PathTemplate:        req.PathTemplate,
		StaticHeaders:       req.StaticHeaders,
		TimeoutMs:           req.TimeoutMs,
		IsRetryable:         req.IsRetryable,
		CertificationStatus: domcap.CertUncertified,
		Description:         req.Description,
		CorrelationID:       req.CorrelationID,
		CreatedAt:           now,
		UpdatedAt:           now,
		Version:             1,
	}
	if op.OperationID == "" {
		op.OperationID = u.newID()
	}
	if err := op.Validate(); err != nil {
		return nil, err
	}

	err = u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.operations.Create(ctx, op); err != nil {
			return err
		}
		return u.emit(ctx, op, "ConnectorOperationRegistered")
	})
	if err != nil {
		return nil, err
	}
	return op, nil
}

func (u *usecase) List(ctx context.Context, connectorID string) ([]domcap.Operation, error) {
	return u.operations.ListByConnector(ctx, connectorID)
}

func (u *usecase) Get(ctx context.Context, operationID string) (*domcap.Operation, error) {
	return u.operations.GetByID(ctx, operationID)
}

// Certify advances the sandbox-certification state machine and emits an event —
// connector.certified.v1 is one of the events v2.2 §4.18 lists for this domain.
func (u *usecase) Certify(ctx context.Context, operationID, status, actor string) (*domcap.Operation, error) {
	var out *domcap.Operation
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		op, err := u.operations.GetByID(ctx, operationID)
		if err != nil {
			return err
		}
		if op == nil {
			return ErrOperationNotFound
		}
		if err := op.Certify(status, actor); err != nil {
			return err
		}
		if err := u.operations.Update(ctx, op); err != nil {
			return err
		}
		eventType := "ConnectorOperationCertified"
		if status == domcap.CertRevoked {
			eventType = "ConnectorOperationRevoked"
		}
		if err := u.emit(ctx, op, eventType); err != nil {
			return err
		}
		out = op
		return nil
	})
	return out, err
}

// SetCompletionDeadline changes what reconciliation treats as a lost completion
// for this operation, so it is evented like certification: who set which value
// is part of the record an incident is later judged against.
func (u *usecase) SetCompletionDeadline(ctx context.Context, operationID string, seconds *int, actor string) (*domcap.Operation, error) {
	var out *domcap.Operation
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		op, err := u.operations.GetByID(ctx, operationID)
		if err != nil {
			return err
		}
		if op == nil {
			return ErrOperationNotFound
		}
		if err := op.SetCompletionDeadline(seconds); err != nil {
			return err
		}
		if err := u.operations.Update(ctx, op); err != nil {
			return err
		}
		deadline := "null"
		if seconds != nil {
			deadline = fmt.Sprintf("%d", *seconds)
		}
		payload := fmt.Sprintf(
			`{"operation_id":%q,"connector_id":%q,"tenant_id":%q,"operation_name":%q,"completion_deadline_seconds":%s,"set_by":%q,"timestamp":%q}`,
			op.OperationID, op.ConnectorID, op.TenantID, op.OperationName, deadline, actor,
			time.Now().UTC().Format(time.RFC3339),
		)
		if err := u.outboxRepo.Create(ctx, &outbox.Outbox{
			AggregateType: "ConnectorOperation",
			AggregateID:   op.OperationID,
			EventType:     "ConnectorOperationCompletionDeadlineSet",
			PayloadJSON:   payload,
			Status:        "PENDING",
		}); err != nil {
			return err
		}
		out = op
		return nil
	})
	return out, err
}

func (u *usecase) Delete(ctx context.Context, operationID string) error {
	return u.operations.Delete(ctx, operationID)
}

// emit writes the domain event to the outbox in the same transaction as the state
// change (P0-4). A broker outage cannot lose it: the row is already committed.
func (u *usecase) emit(ctx context.Context, op *domcap.Operation, eventType string) error {
	payload := fmt.Sprintf(
		`{"operation_id":%q,"connector_id":%q,"tenant_id":%q,"operation_name":%q,"certification_status":%q,"timestamp":%q}`,
		op.OperationID, op.ConnectorID, op.TenantID, op.OperationName, op.CertificationStatus,
		time.Now().UTC().Format(time.RFC3339),
	)
	return u.outboxRepo.Create(ctx, &outbox.Outbox{
		AggregateType: "ConnectorOperation",
		AggregateID:   op.OperationID,
		EventType:     eventType,
		PayloadJSON:   payload,
		Status:        "PENDING",
	})
}
