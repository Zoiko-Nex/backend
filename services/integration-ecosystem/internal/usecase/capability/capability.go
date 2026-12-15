// Package capability manages the Partner Capability Matrix — the registry of
// which operations each connector exposes (v2.2 §4.18 service #2).
//
// Registering an operation is a privileged, deliberate act: it is what turns a
// provider path into something the platform will call with real credentials. The
// certification lifecycle here is the §11 sandbox gate.
package capability

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	domcap "zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

var (
	ErrConnectorNotFound = errors.New("connector not found")
	ErrOperationNotFound = errors.New("operation not found")
	// ErrTestEvidenceRequired refuses a UAT sign-off that rests on nothing.
	ErrTestEvidenceRequired = errors.New("no successful call of this operation is on record; run it first, or describe in at least 10 characters how it was tested")
)

// minEvidenceNote keeps a written explanation from being a single keystroke.
const minEvidenceNote = 10

// SuccessFinder finds the recorded call that proves an operation worked.
type SuccessFinder interface {
	LatestSuccess(ctx context.Context, connectorID, operationName string) (*invocation.Record, error)
}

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
	// Certify advances the certification state. SANDBOX_PASSED needs evidence: the
	// newest recorded success is attached by itself, otherwise note must say how
	// the operation was tested.
	Certify(ctx context.Context, operationID, status, actor, note string) (*domcap.Operation, error)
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
	successes  SuccessFinder
}

func NewUsecase(
	operations domcap.OperationRepository,
	connectors connector.ConnectorRepository,
	outboxRepo outbox.OutboxRepository,
	txManager postgres.TxManager,
	newID func() string,
	successes SuccessFinder,
) Usecase {
	return &usecase{operations: operations, connectors: connectors, outboxRepo: outboxRepo, txManager: txManager, newID: newID, successes: successes}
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
func (u *usecase) Certify(ctx context.Context, operationID, status, actor, note string) (*domcap.Operation, error) {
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
		evidence := map[string]string{"actor": actor}
		if note = strings.TrimSpace(note); note != "" {
			evidence["evidence_note"] = note
		}
		if status == domcap.CertSandboxPassed {
			proof, err := u.successes.LatestSuccess(ctx, op.ConnectorID, op.OperationName)
			if err != nil {
				return err
			}
			if proof != nil {
				evidence["evidence_invocation_id"] = proof.InvocationID
			} else if utf8.RuneCountInString(note) < minEvidenceNote {
				return ErrTestEvidenceRequired
			}
		}
		if err := u.operations.Update(ctx, op); err != nil {
			return err
		}
		eventType := "ConnectorOperationCertified"
		if status == domcap.CertRevoked {
			eventType = "ConnectorOperationRevoked"
		}
		if err := u.emitWith(ctx, op, eventType, evidence); err != nil {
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
	return u.emitWith(ctx, op, eventType, nil)
}

func (u *usecase) emitWith(ctx context.Context, op *domcap.Operation, eventType string, extra map[string]string) error {
	event := map[string]string{
		"operation_id": op.OperationID, "connector_id": op.ConnectorID, "tenant_id": op.TenantID,
		"operation_name": op.OperationName, "certification_status": op.CertificationStatus,
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	}
	for k, v := range extra {
		event[k] = v
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return u.outboxRepo.Create(ctx, &outbox.Outbox{
		AggregateType: "ConnectorOperation",
		AggregateID:   op.OperationID,
		EventType:     eventType,
		PayloadJSON:   string(payload),
		Status:        "PENDING",
	})
}
