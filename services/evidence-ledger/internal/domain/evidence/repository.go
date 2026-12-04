package evidence

import "context"

// Repository defines the storage interface for Evidence Ledger records.
//
// IMMUTABILITY CONTRACT: There is no Update or Delete method.
// Any implementation that adds Update/Delete violates ZN-ADR-012 and is prohibited.
//
// TRANSACTION CONTRACT: Append MUST be called within the same database transaction
// as the outbox write in the producing service — however, the evidence-ledger service
// is a separate database. The producing service calls the evidence-ledger gRPC endpoint
// which appends atomically to its own database. The producing service stores the
// returned evidence_id, then writes its outbox record — both in a single transaction
// on the producing service's database.
type Repository interface {
	// Append stores a new evidence record. Returns ErrDuplicate if already exists.
	Append(ctx context.Context, r *Record) error

	// GetByID retrieves a record by its evidence_id for verification.
	GetByID(ctx context.Context, tenantID, evidenceID string) (*Record, error)

	// GetByEventID returns the record this producer appended for eventID in
	// tenantID, or (nil, nil). It runs inside the append transaction, so the
	// lookup and the insert see the same snapshot (uq_evidence_producer_event
	// backs it under concurrency).
	GetByEventID(ctx context.Context, tenantID, producerService, eventID string) (*Record, error)

	// GetByChainSequence retrieves a record by its chain_sequence for chain traversal.
	GetByChainSequence(ctx context.Context, seq int64) (*Record, error)

	// GetByAggregate retrieves evidence records for a given aggregate (for audit queries).
	GetByAggregate(ctx context.Context, tenantID, aggregateType, aggregateID string) ([]*Record, error)

	// GetChainRange returns records with chain_sequence BETWEEN fromSeq AND toSeq,
	// ordered ascending, scoped to the given tenantID. Used by VerifyChain.
	GetChainRange(ctx context.Context, tenantID string, fromSeq, toSeq int64) ([]*Record, error)

	// NextSequence returns the next value from evidence.chain_sequence_seq.
	// Must be called within the same transaction as Append.
	NextSequence(ctx context.Context) (int64, error)

	// LatestPayloadHash returns the PayloadHash of the most recent record in the chain.
	// Returns GenesisHash if no records exist yet.
	LatestPayloadHash(ctx context.Context) (payloadHash string, chainSeq int64, err error)

	// LogVerification records a verification result in evidence.verification_log.
	LogVerification(ctx context.Context, entry *VerificationLogEntry) error
}

// VerificationLogEntry is the data written to evidence.verification_log after each verification.
type VerificationLogEntry struct {
	EvidenceID          string // the primary record being verified (first or single)
	TenantID            string
	VerifiedByService   string // "evidence-ledger/http" or the calling gRPC service
	VerificationType    string // "SINGLE" or "CHAIN_RANGE"
	Result              string // "VALID", "TAMPERED", "CHAIN_BREAK", "SIGNATURE_INVALID"
	ChainFromSeq        int64
	ChainToSeq          int64
	Detail              string
	CorrelationID       string
}
