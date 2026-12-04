package usecase

import (
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"testing"
	"time"

	"zoikonex/evidence-ledger/internal/domain/evidence"
)

// ─── Fakes ───────────────────────────────────────────────────────────────

// fakeTxManager runs fn directly (no real transaction), optionally injecting
// a failure before or after fn runs to exercise error propagation.
type fakeTxManager struct {
	failBefore error
}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	if f.failBefore != nil {
		return f.failBefore
	}
	return fn(ctx)
}

// fakeSigner is a minimal deterministic Signer for usecase-level tests.
type fakeSigner struct {
	keyID    string
	failSign error
}

func (s *fakeSigner) Sign(input []byte) (signature, keyID, algorithm string, err error) {
	if s.failSign != nil {
		return "", "", "", s.failSign
	}
	return base64.StdEncoding.EncodeToString([]byte("sig:" + s.keyID + ":" + string(input))), s.keyID, "FAKE_ALGO", nil
}

func (s *fakeSigner) Verify(input []byte, signature, keyID string) error {
	raw, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return err
	}
	if string(raw) != "sig:"+keyID+":"+string(input) {
		return errors.New("signature mismatch")
	}
	return nil
}

// fakeRepository is an in-memory evidence.Repository fake. It is NOT
// concurrency-safe beyond a coarse mutex, which is sufficient for these tests.
type fakeRepository struct {
	mu      sync.Mutex
	records []*evidence.Record
	nextSeq int64

	// Error injection hooks.
	failNextSequence      error
	failLatestPayloadHash error
	failAppend            error

	verificationLogs []*evidence.VerificationLogEntry
}

func newFakeRepository() *fakeRepository {
	return &fakeRepository{nextSeq: 1}
}

func (f *fakeRepository) Append(ctx context.Context, r *evidence.Record) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAppend != nil {
		return f.failAppend
	}
	// Simulate DB append-only enforcement: reject if a record with this
	// EvidenceID or ChainSequence already exists.
	for _, existing := range f.records {
		if existing.EvidenceID == r.EvidenceID {
			return errors.New("fakeRepository: duplicate evidence_id (append-only violation)")
		}
		if existing.ChainSequence == r.ChainSequence {
			return errors.New("fakeRepository: duplicate chain_sequence (append-only violation)")
		}
	}
	f.records = append(f.records, r)
	return nil
}

func (f *fakeRepository) GetByEventID(ctx context.Context, tenantID, producerService, eventID string) (*evidence.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.records {
		if r.TenantID == tenantID && r.ProducerService == producerService && r.EventID == eventID {
			return r, nil
		}
	}
	return nil, nil
}

func (f *fakeRepository) GetByID(ctx context.Context, tenantID, evidenceID string) (*evidence.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.records {
		if r.TenantID == tenantID && r.EvidenceID == evidenceID {
			return r, nil
		}
	}
	return nil, nil
}

func (f *fakeRepository) GetByChainSequence(ctx context.Context, seq int64) (*evidence.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.records {
		if r.ChainSequence == seq {
			return r, nil
		}
	}
	return nil, nil
}

func (f *fakeRepository) GetByAggregate(ctx context.Context, tenantID, aggregateType, aggregateID string) ([]*evidence.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*evidence.Record
	for _, r := range f.records {
		if r.TenantID == tenantID && r.AggregateType == aggregateType && r.AggregateID == aggregateID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeRepository) GetChainRange(ctx context.Context, tenantID string, fromSeq, toSeq int64) ([]*evidence.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*evidence.Record
	for _, r := range f.records {
		if r.TenantID == tenantID && r.ChainSequence >= fromSeq && r.ChainSequence <= toSeq {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeRepository) NextSequence(ctx context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failNextSequence != nil {
		return 0, f.failNextSequence
	}
	seq := f.nextSeq
	f.nextSeq++
	return seq, nil
}

func (f *fakeRepository) LatestPayloadHash(ctx context.Context) (string, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failLatestPayloadHash != nil {
		return "", 0, f.failLatestPayloadHash
	}
	if len(f.records) == 0 {
		return evidence.GenesisHash, 0, nil
	}
	last := f.records[len(f.records)-1]
	return last.PayloadHash, last.ChainSequence, nil
}

func (f *fakeRepository) LogVerification(ctx context.Context, entry *evidence.VerificationLogEntry) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verificationLogs = append(f.verificationLogs, entry)
	return nil
}

// ─── AppendUseCase tests ─────────────────────────────────────────────────

func validAppendInput() *AppendInput {
	return &AppendInput{
		TenantID:        "tn_1",
		BrandID:         "brand_1",
		AggregateType:   "Invoice",
		AggregateID:     "inv_1",
		ProducerService: "billing-invoice",
		// No event_id: these tests append the same fixture repeatedly to build
		// a chain, and a repeated event_id is an idempotent replay (see
		// append_idempotency_test.go), not a new record.
		EventID:             "",
		OccurredAt:          time.Date(2026, 7, 3, 12, 0, 0, 0, time.UTC),
		JurisdictionCode:    "US-CA",
		DataResidencyRegion: "us-west",
		PolicyVersionID:     "policy_v1",
		CorrelationID:       "cor_1",
		CausationID:         "cau_1",
		Payload:             map[string]any{"amount_minor_units": int64(1999), "currency_code": "USD"},
	}
}

func TestAppendUseCase_Execute_HappyPath_FirstRecordUsesGenesisHash(t *testing.T) {
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	uc := NewAppendUseCase(repo, signer, &fakeTxManager{})

	out, err := uc.Execute(context.Background(), validAppendInput())
	if err != nil {
		t.Fatalf("Execute: unexpected error: %v", err)
	}
	if out.ChainSequence != 1 {
		t.Errorf("ChainSequence = %d, want 1", out.ChainSequence)
	}
	if out.EvidenceID == "" {
		t.Error("EvidenceID must be set")
	}
	if out.PayloadHash == "" {
		t.Error("PayloadHash must be set")
	}
	if len(repo.records) != 1 {
		t.Fatalf("repo has %d records, want 1", len(repo.records))
	}
	if repo.records[0].PreviousHash != evidence.GenesisHash {
		t.Errorf("first record PreviousHash = %q, want GenesisHash", repo.records[0].PreviousHash)
	}
}

func TestAppendUseCase_Execute_SecondRecordChainsToFirst(t *testing.T) {
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	uc := NewAppendUseCase(repo, signer, &fakeTxManager{})

	_, err := uc.Execute(context.Background(), validAppendInput())
	if err != nil {
		t.Fatalf("first Execute: %v", err)
	}
	_, err = uc.Execute(context.Background(), validAppendInput())
	if err != nil {
		t.Fatalf("second Execute: %v", err)
	}

	if len(repo.records) != 2 {
		t.Fatalf("repo has %d records, want 2", len(repo.records))
	}
	first, second := repo.records[0], repo.records[1]
	if second.ChainSequence != first.ChainSequence+1 {
		t.Errorf("second.ChainSequence = %d, want %d", second.ChainSequence, first.ChainSequence+1)
	}
	if second.PreviousHash != first.PayloadHash {
		t.Errorf("second.PreviousHash = %q, want first.PayloadHash %q", second.PreviousHash, first.PayloadHash)
	}

	// Full chain must verify.
	if err := evidence.VerifyChain(repo.records); err != nil {
		t.Errorf("VerifyChain() over appended records: %v", err)
	}
}

func TestAppendUseCase_Execute_MultipleAppends_ProduceVerifiableChain(t *testing.T) {
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	uc := NewAppendUseCase(repo, signer, &fakeTxManager{})

	for i := 0; i < 5; i++ {
		if _, err := uc.Execute(context.Background(), validAppendInput()); err != nil {
			t.Fatalf("Execute[%d]: %v", i, err)
		}
	}

	if err := evidence.VerifyChain(repo.records); err != nil {
		t.Fatalf("VerifyChain(): %v", err)
	}
	for _, r := range repo.records {
		if err := r.Verify(signer); err != nil {
			t.Errorf("record seq=%d Verify(): %v", r.ChainSequence, err)
		}
	}
}

func TestAppendUseCase_Execute_DomainValidationErrorPropagates(t *testing.T) {
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	uc := NewAppendUseCase(repo, signer, &fakeTxManager{})

	in := validAppendInput()
	in.TenantID = "" // triggers evidence.ErrMissingTenantID inside evidence.Append

	_, err := uc.Execute(context.Background(), in)
	if err == nil {
		t.Fatal("want error for missing tenant_id, got nil")
	}
	if !errors.Is(err, evidence.ErrMissingTenantID) {
		t.Errorf("Execute() error = %v, want wrapped ErrMissingTenantID", err)
	}
	if len(repo.records) != 0 {
		t.Errorf("repo has %d records, want 0 (failed append must not persist)", len(repo.records))
	}
}

func TestAppendUseCase_Execute_NilPayloadRejected(t *testing.T) {
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	uc := NewAppendUseCase(repo, signer, &fakeTxManager{})

	in := validAppendInput()
	in.Payload = nil

	_, err := uc.Execute(context.Background(), in)
	if !errors.Is(err, evidence.ErrMissingPayload) {
		t.Fatalf("Execute() error = %v, want wrapped ErrMissingPayload", err)
	}
}

func TestAppendUseCase_Execute_NextSequenceFailure_Propagates(t *testing.T) {
	repo := newFakeRepository()
	repo.failNextSequence = errors.New("sequence exhausted")
	signer := &fakeSigner{keyID: "key-v1"}
	uc := NewAppendUseCase(repo, signer, &fakeTxManager{})

	_, err := uc.Execute(context.Background(), validAppendInput())
	if err == nil {
		t.Fatal("want error when NextSequence fails, got nil")
	}
}

func TestAppendUseCase_Execute_LatestPayloadHashFailure_Propagates(t *testing.T) {
	repo := newFakeRepository()
	repo.failLatestPayloadHash = errors.New("db read failed")
	signer := &fakeSigner{keyID: "key-v1"}
	uc := NewAppendUseCase(repo, signer, &fakeTxManager{})

	_, err := uc.Execute(context.Background(), validAppendInput())
	if err == nil {
		t.Fatal("want error when LatestPayloadHash fails, got nil")
	}
}

func TestAppendUseCase_Execute_RepoAppendFailure_Propagates(t *testing.T) {
	repo := newFakeRepository()
	repo.failAppend = errors.New("db write failed")
	signer := &fakeSigner{keyID: "key-v1"}
	uc := NewAppendUseCase(repo, signer, &fakeTxManager{})

	_, err := uc.Execute(context.Background(), validAppendInput())
	if err == nil {
		t.Fatal("want error when repo.Append fails, got nil")
	}
}

func TestAppendUseCase_Execute_AppendOnlyEnforcement_DuplicateChainSequenceRejected(t *testing.T) {
	// Simulates a would-be UPDATE/re-append at the same chain position — the
	// repository (standing in for the DB trigger) must reject it, and the
	// usecase must surface that failure rather than silently succeeding.
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}

	// Pre-seed a record at seq=1 directly (simulating existing chain state)
	// and pin NextSequence to also return 1, forcing a collision.
	seed, err := evidence.Append("ev_seed", "tn_1", "brand_1", 1,
		"Invoice", "inv_1", "billing-invoice", "evt_1",
		time.Now().UTC(), "US-CA", "us-west", "cor_1", "cau_1", "policy_v1",
		map[string]any{"seed": true}, evidence.GenesisHash, signer, "tester")
	if err != nil {
		t.Fatalf("seed Append: %v", err)
	}
	repo.records = append(repo.records, seed)
	repo.nextSeq = 1 // force collision on the next Execute

	uc := NewAppendUseCase(repo, signer, &fakeTxManager{})
	_, err = uc.Execute(context.Background(), validAppendInput())
	if err == nil {
		t.Fatal("want error on duplicate chain_sequence (append-only violation), got nil")
	}
	if len(repo.records) != 1 {
		t.Errorf("repo has %d records, want 1 (duplicate append must not add a second record)", len(repo.records))
	}
}

func TestAppendUseCase_Execute_TxManagerFailure_Propagates(t *testing.T) {
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	uc := NewAppendUseCase(repo, signer, &fakeTxManager{failBefore: errors.New("tx begin failed")})

	_, err := uc.Execute(context.Background(), validAppendInput())
	if err == nil {
		t.Fatal("want error when transaction manager fails, got nil")
	}
}

// ─── VerifyUseCase tests ─────────────────────────────────────────────────

func TestVerifyUseCase_VerifySingle_NotFound(t *testing.T) {
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	uc := NewVerifyUseCase(repo, signer)

	out, err := uc.VerifySingle(context.Background(), "tn_1", "does-not-exist")
	if err != nil {
		t.Fatalf("VerifySingle: unexpected error: %v", err)
	}
	if out != nil {
		t.Errorf("VerifySingle() = %+v, want nil for not-found", out)
	}
}

func TestVerifyUseCase_VerifySingle_Valid(t *testing.T) {
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	appendUC := NewAppendUseCase(repo, signer, &fakeTxManager{})
	appendOut, err := appendUC.Execute(context.Background(), validAppendInput())
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	verifyUC := NewVerifyUseCase(repo, signer)
	out, err := verifyUC.VerifySingle(context.Background(), "tn_1", appendOut.EvidenceID)
	if err != nil {
		t.Fatalf("VerifySingle: %v", err)
	}
	if out == nil {
		t.Fatal("VerifySingle() = nil, want result")
	}
	if !out.Valid || !out.HashValid || !out.SignatureValid {
		t.Errorf("VerifySingle() = %+v, want fully valid", out)
	}
	if len(repo.verificationLogs) != 1 {
		t.Errorf("verificationLogs = %d, want 1 log entry", len(repo.verificationLogs))
	} else if repo.verificationLogs[0].Result != "VALID" {
		t.Errorf("log Result = %q, want VALID", repo.verificationLogs[0].Result)
	}
}

func TestVerifyUseCase_VerifySingle_TamperedPayload(t *testing.T) {
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	appendUC := NewAppendUseCase(repo, signer, &fakeTxManager{})
	appendOut, err := appendUC.Execute(context.Background(), validAppendInput())
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	// Simulate tampering directly on the stored record.
	repo.records[0].PayloadJSON = []byte(`{"tampered":true}`)

	verifyUC := NewVerifyUseCase(repo, signer)
	out, err := verifyUC.VerifySingle(context.Background(), "tn_1", appendOut.EvidenceID)
	if err != nil {
		t.Fatalf("VerifySingle: %v", err)
	}
	if out.Valid {
		t.Error("VerifySingle() Valid = true, want false after tamper")
	}
	if out.HashValid {
		t.Error("VerifySingle() HashValid = true, want false after tamper")
	}
	if len(repo.verificationLogs) != 1 || repo.verificationLogs[0].Result != "TAMPERED" {
		t.Errorf("verificationLogs = %+v, want single TAMPERED entry", repo.verificationLogs)
	}
}

func TestVerifyUseCase_VerifySingle_WrongSigningKeyID(t *testing.T) {
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	appendUC := NewAppendUseCase(repo, signer, &fakeTxManager{})
	appendOut, err := appendUC.Execute(context.Background(), validAppendInput())
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	// Simulate the record claiming a signing key that doesn't match what it
	// was actually signed with — signature check must fail.
	repo.records[0].SigningKeyID = "key-v2-does-not-exist"

	verifyUC := NewVerifyUseCase(repo, signer)
	out, err := verifyUC.VerifySingle(context.Background(), "tn_1", appendOut.EvidenceID)
	if err != nil {
		t.Fatalf("VerifySingle: %v", err)
	}
	if out.Valid || out.SignatureValid {
		t.Errorf("VerifySingle() = %+v, want invalid signature", out)
	}
	if !out.HashValid {
		t.Error("VerifySingle() HashValid = false, want true (payload itself wasn't tampered)")
	}
	if len(repo.verificationLogs) != 1 || repo.verificationLogs[0].Result != "SIGNATURE_INVALID" {
		t.Errorf("verificationLogs = %+v, want single SIGNATURE_INVALID entry", repo.verificationLogs)
	}
}

func TestVerifyUseCase_VerifyChainRange_Valid(t *testing.T) {
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	appendUC := NewAppendUseCase(repo, signer, &fakeTxManager{})
	for i := 0; i < 3; i++ {
		if _, err := appendUC.Execute(context.Background(), validAppendInput()); err != nil {
			t.Fatalf("Execute[%d]: %v", i, err)
		}
	}

	verifyUC := NewVerifyUseCase(repo, signer)
	out, err := verifyUC.VerifyChainRange(context.Background(), "tn_1", 1, 3)
	if err != nil {
		t.Fatalf("VerifyChainRange: %v", err)
	}
	if !out.Valid || !out.ChainValid {
		t.Errorf("VerifyChainRange() = %+v, want valid", out)
	}
	if out.ChainSequence != 3 {
		t.Errorf("VerifyChainRange() ChainSequence = %d, want 3 (last record)", out.ChainSequence)
	}
}

func TestVerifyUseCase_VerifyChainRange_BreakDetected(t *testing.T) {
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	appendUC := NewAppendUseCase(repo, signer, &fakeTxManager{})
	for i := 0; i < 3; i++ {
		if _, err := appendUC.Execute(context.Background(), validAppendInput()); err != nil {
			t.Fatalf("Execute[%d]: %v", i, err)
		}
	}

	// Introduce a chain break: corrupt the middle record's previous_hash.
	repo.records[1].PreviousHash = "corrupted00000000000000000000000000000000000000000000000000000"

	verifyUC := NewVerifyUseCase(repo, signer)
	out, err := verifyUC.VerifyChainRange(context.Background(), "tn_1", 1, 3)
	if err != nil {
		t.Fatalf("VerifyChainRange: %v", err)
	}
	if out.Valid || out.ChainValid {
		t.Errorf("VerifyChainRange() = %+v, want invalid due to chain break", out)
	}
	if len(repo.verificationLogs) != 1 || repo.verificationLogs[0].Result != "CHAIN_BREAK" {
		t.Errorf("verificationLogs = %+v, want single CHAIN_BREAK entry", repo.verificationLogs)
	}
}

func TestVerifyUseCase_VerifyChainRange_EmptyRange(t *testing.T) {
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	verifyUC := NewVerifyUseCase(repo, signer)

	out, err := verifyUC.VerifyChainRange(context.Background(), "tn_1", 1, 10)
	if err != nil {
		t.Fatalf("VerifyChainRange: %v", err)
	}
	if !out.Valid {
		t.Errorf("VerifyChainRange() over empty range = %+v, want Valid=true (vacuously)", out)
	}
}

func TestVerifyUseCase_VerifyChainRange_TenantIsolation(t *testing.T) {
	// Records from a different tenant must never appear in another tenant's
	// chain range, even if chain sequences overlap.
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	appendUC := NewAppendUseCase(repo, signer, &fakeTxManager{})

	inTenantA := validAppendInput()
	inTenantA.TenantID = "tn_A"
	inTenantB := validAppendInput()
	inTenantB.TenantID = "tn_B"

	if _, err := appendUC.Execute(context.Background(), inTenantA); err != nil {
		t.Fatalf("Execute tenant A: %v", err)
	}
	if _, err := appendUC.Execute(context.Background(), inTenantB); err != nil {
		t.Fatalf("Execute tenant B: %v", err)
	}

	verifyUC := NewVerifyUseCase(repo, signer)
	out, err := verifyUC.VerifyChainRange(context.Background(), "tn_A", 1, 100)
	if err != nil {
		t.Fatalf("VerifyChainRange: %v", err)
	}
	if out.EvidenceID == "" {
		t.Fatal("expected at least one record for tenant A")
	}
	for _, r := range repo.records {
		if r.TenantID == "tn_A" && r.EvidenceID != out.EvidenceID {
			t.Errorf("unexpected extra tn_A record leaked into result: %s", r.EvidenceID)
		}
	}
}
