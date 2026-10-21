// Package resultcode orchestrates changes to the provider result-code registry
// (ZN-INT-IDD-001 §8).
//
// A registry row decides what the invocation ledger records for every call to a
// provider: whether a refused activation reads as a refusal or a success. So a
// change to it is a material class B change, and it is evidenced the way the
// rest of the service evidences them — an outbox event in the same transaction,
// naming who changed which codes, from which document.
package resultcode

import (
	"context"
	"encoding/json"

	"zoikonex/integration-ecosystem/internal/domain/outbox"
	domrc "zoikonex/integration-ecosystem/internal/domain/resultcode"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
)

// eventImported is the outbox event type for a registry change.
const eventImported = "ConnectorResultCodesImported"

// Usecase is the registry's write path.
type Usecase struct {
	repo   domrc.Repository
	outbox outbox.OutboxRepository
	tx     postgres.TxManager
}

// NewUsecase builds the usecase.
func NewUsecase(repo domrc.Repository, outboxRepo outbox.OutboxRepository, tx postgres.TxManager) *Usecase {
	return &Usecase{repo: repo, outbox: outboxRepo, tx: tx}
}

// ImportRequest is one provider document's codes.
type ImportRequest struct {
	ConnectorID    string
	Actor          string
	SourceDocument string
	SourceVersion  string
	Entries        []domrc.Entry
}

// List returns a connector's active rows.
func (u *Usecase) List(ctx context.Context, connectorID string) ([]domrc.Entry, error) {
	return u.repo.List(ctx, connectorID)
}

// Import upserts the rows and, when anything changed, records the change in the
// same transaction. A re-import that changes nothing emits nothing: there is no
// change to evidence.
func (u *Usecase) Import(ctx context.Context, req ImportRequest) (domrc.ImportResult, error) {
	var result domrc.ImportResult
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		result, err = u.repo.Import(ctx, req.ConnectorID, req.Actor, req.Entries)
		if err != nil || !result.Changed() {
			return err
		}
		payload, err := json.Marshal(map[string]any{
			"connector_id":    req.ConnectorID,
			"actor":           req.Actor,
			"source_document": req.SourceDocument,
			"source_version":  req.SourceVersion,
			"created":         result.Created,
			"updated":         result.Updated,
			"unchanged":       result.Unchanged,
			"changed_codes":   result.ChangedCodes,
		})
		if err != nil {
			return err
		}
		return u.outbox.Create(ctx, &outbox.Outbox{
			AggregateType: "Connector",
			AggregateID:   req.ConnectorID,
			EventType:     eventImported,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		})
	})
	if err != nil {
		return domrc.ImportResult{}, err
	}
	return result, nil
}
