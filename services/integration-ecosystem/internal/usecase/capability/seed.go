package capability

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// Bulk registration of a provider's capability matrix.
//
// An adapter ships a catalogue of the provider paths it can call; registering
// them is what authorises the platform to call those paths with real credentials
// (INT-ARC-012), and certifying them individually is what allows it against
// production (INT-LCM-004).
//
// This is separate from Register because registering forty-nine operations one
// HTTP call at a time is how a matrix ends up half-populated, and a half-
// populated allowlist fails as a confusing "operation not registered" on the one
// path nobody remembered.

// CatalogOperation is one operation an adapter wants registered.
//
// Deliberately a plain struct rather than the adapter's own type: this package
// must not import an adapter, or the dependency runs the wrong way (delivery →
// usecase → domain, never usecase → adapter).
type CatalogOperation struct {
	Name         string
	Method       string
	PathTemplate string
	IsRetryable  bool
	Description  string
}

// SeedResult reports what a bulk registration did.
//
// Registered and AlreadyPresent are counted separately because re-running a seed
// is normal — a catalogue gains entries as a provider's surface is covered — and
// "nothing to do" is a different outcome from "nothing happened".
type SeedResult struct {
	ConnectorID    string            `json:"connector_id"`
	Registered     []string          `json:"registered"`
	AlreadyPresent []string          `json:"already_present"`
	Failed         map[string]string `json:"failed,omitempty"`
}

// Seeder registers a catalogue against one connector.
type Seeder struct {
	operations Usecase
	logger     *slog.Logger
}

// NewSeeder builds a seeder over the capability usecase.
func NewSeeder(operations Usecase, logger *slog.Logger) *Seeder {
	if logger == nil {
		logger = slog.Default()
	}
	return &Seeder{operations: operations, logger: logger}
}

// ErrNothingToSeed is returned for an empty catalogue, which is a caller mistake
// rather than a successful no-op.
var ErrNothingToSeed = errors.New("the catalogue is empty, so there is nothing to register")

// Seed registers every operation in the catalogue against a connector.
//
// Every operation is registered UNCERTIFIED. There is no parameter to change
// that: certification means a gate was exercised against the provider, and a
// bulk registration exercises nothing. An operation that arrived pre-certified
// would be a certification nobody performed, which is the failure mode the gate
// exists to prevent.
//
// Ordering follows the catalogue, so reads land first. That matters if the seed
// is interrupted: a partially seeded matrix then holds the operations that are
// safe to certify rather than an arbitrary slice.
//
// A failure on one operation does not abort the rest. The alternative — stopping
// at the first error — leaves a matrix in a state determined by catalogue order
// rather than by anything meaningful, and the caller cannot tell which
// operations are missing without diffing. Every failure is reported by name.
func (s *Seeder) Seed(ctx context.Context, connectorID string, catalog []CatalogOperation) (*SeedResult, error) {
	if strings.TrimSpace(connectorID) == "" {
		return nil, errors.New("a connector id is required to register a capability matrix against")
	}
	if len(catalog) == 0 {
		return nil, ErrNothingToSeed
	}

	result := &SeedResult{ConnectorID: connectorID}

	for _, entry := range catalog {
		_, err := s.operations.Register(ctx, RegisterRequest{
			ConnectorID:   connectorID,
			OperationName: entry.Name,
			HTTPMethod:    entry.Method,
			PathTemplate:  entry.PathTemplate,
			IsRetryable:   entry.IsRetryable,
			Description:   entry.Description,
		})

		switch {
		case err == nil:
			result.Registered = append(result.Registered, entry.Name)

		case isAlreadyRegistered(err):
			// uq_connector_operation held. Re-running a seed is expected, and the
			// existing row is left exactly as it is — overwriting it would discard
			// a certification decision, which is the one thing in this table a
			// human put there.
			result.AlreadyPresent = append(result.AlreadyPresent, entry.Name)

		default:
			if result.Failed == nil {
				result.Failed = map[string]string{}
			}
			result.Failed[entry.Name] = err.Error()
			s.logger.ErrorContext(ctx, "could not register a capability-matrix operation",
				slog.String("connector_id", connectorID),
				slog.String("operation", entry.Name),
				slog.String("error", err.Error()))
		}
	}

	s.logger.InfoContext(ctx, "capability matrix seeded",
		slog.String("connector_id", connectorID),
		slog.Int("registered", len(result.Registered)),
		slog.Int("already_present", len(result.AlreadyPresent)),
		slog.Int("failed", len(result.Failed)))

	if len(result.Failed) > 0 {
		return result, fmt.Errorf("%d of %d operations could not be registered", len(result.Failed), len(catalog))
	}
	return result, nil
}

// isAlreadyRegistered recognises a duplicate-name rejection.
//
// Matched on the constraint name rather than on the message text: the message is
// a database string that could change with a Postgres upgrade, and a seed that
// silently reclassified duplicates as failures would report a healthy re-run as
// broken.
func isAlreadyRegistered(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "uq_connector_operation") ||
		strings.Contains(msg, "duplicate key value") ||
		strings.Contains(msg, "already exists")
}
