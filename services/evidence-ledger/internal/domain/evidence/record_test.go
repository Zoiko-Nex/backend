package evidence

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"
)

// ─── Test fakes ────────────────────────────────────────────────────────────

// fakeSigner is a deterministic, in-memory Signer for domain-layer tests.
// It signs by base64-encoding "sig:<keyID>:<input>" so tests can assert on
// exactly what was signed/verified without touching real crypto.
type fakeSigner struct {
	keyID     string
	algorithm string
	// failSign, when non-nil, makes Sign return this error.
	failSign error
	// trusted, when non-nil, restricts Verify to these keyIDs (simulating a
	// rotated signer that lost trust in an old key). If nil, any keyID that
	// matches the signature encoding verifies successfully.
	trusted map[string]bool
}

func newFakeSigner(keyID string) *fakeSigner {
	return &fakeSigner{keyID: keyID, algorithm: "FAKE_ALGO"}
}

func (s *fakeSigner) Sign(input []byte) (signature, keyID, algorithm string, err error) {
	if s.failSign != nil {
		return "", "", "", s.failSign
	}
	raw := "sig:" + s.keyID + ":" + string(input)
	return base64.StdEncoding.EncodeToString([]byte(raw)), s.keyID, s.algorithm, nil
}

func (s *fakeSigner) Verify(input []byte, signature, keyID string) error {
	if s.trusted != nil && !s.trusted[keyID] {
		return errors.New("fakeSigner: key_id not trusted")
	}
	raw, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return errors.New("fakeSigner: bad base64")
	}
	expected := "sig:" + keyID + ":" + string(input)
	if string(raw) != expected {
		return errors.New("fakeSigner: signature mismatch")
	}
	return nil
}

// ─── Append: happy path ─────────────────────────────────────────────────────

func validAppendArgs() (id, tenantID, brandID string, chainSeq int64,
	aggregateType, aggregateID, producerService, eventID string,
	occurredAt time.Time,
	jurisdictionCode, dataResidencyRegion, correlationID, causationID, policyVersionID string,
	payload interface{},
	previousHash string,
) {
	return "ev_1", "tn_1", "brand_1", 1,
		"Invoice", "inv_1", "billing-invoice", "evt_1",
		time.Date(2026, 7, 3, 12, 0, 0, 0, time.UTC),
		"US-CA", "us-west", "cor_1", "cau_1", "policy_v1",
		map[string]any{"amount_minor_units": int64(1999), "currency_code": "USD"},
		GenesisHash
}

func TestAppend_HappyPath(t *testing.T) {
	id, tenantID, brandID, chainSeq, aggregateType, aggregateID, producerService, eventID,
		occurredAt, jurisdictionCode, dataResidencyRegion, correlationID, causationID, policyVersionID,
		payload, previousHash := validAppendArgs()

	signer := newFakeSigner("key-v1")

	r, err := Append(id, tenantID, brandID, chainSeq,
		aggregateType, aggregateID, producerService, eventID,
		occurredAt, jurisdictionCode, dataResidencyRegion, correlationID, causationID, policyVersionID,
		payload, previousHash, signer, "tester")
	if err != nil {
		t.Fatalf("Append: unexpected error: %v", err)
	}
	if r.EvidenceID != id {
		t.Errorf("EvidenceID = %q, want %q", r.EvidenceID, id)
	}
	if r.ChainSequence != chainSeq {
		t.Errorf("ChainSequence = %d, want %d", r.ChainSequence, chainSeq)
	}
	if r.PreviousHash != previousHash {
		t.Errorf("PreviousHash = %q, want %q", r.PreviousHash, previousHash)
	}
	if r.PayloadHash == "" {
		t.Error("PayloadHash must not be empty")
	}
	if len(r.PayloadHash) != 64 {
		t.Errorf("PayloadHash length = %d, want 64 (sha256 hex)", len(r.PayloadHash))
	}
	if r.SigningKeyID != "key-v1" {
		t.Errorf("SigningKeyID = %q, want key-v1", r.SigningKeyID)
	}
	if r.SigningAlgorithm != "FAKE_ALGO" {
		t.Errorf("SigningAlgorithm = %q, want FAKE_ALGO", r.SigningAlgorithm)
	}
	if r.Signature == "" {
		t.Error("Signature must not be empty")
	}
	if r.RecordedAt.IsZero() {
		t.Error("RecordedAt must be set")
	}
	if r.RecordedAt.Location() != time.UTC {
		t.Errorf("RecordedAt must be UTC, got %v", r.RecordedAt.Location())
	}

	// Record must independently verify.
	if err := r.Verify(signer); err != nil {
		t.Errorf("Verify() on freshly appended record: %v", err)
	}
}

// ─── Append: required-field validation ──────────────────────────────────────

func TestAppend_RequiredFieldValidation(t *testing.T) {
	signer := newFakeSigner("key-v1")
	occurredAt := time.Now().UTC()

	tests := []struct {
		name                string
		tenantID            string
		aggregateType       string
		aggregateID         string
		producerService     string
		dataResidencyRegion string
		payload             interface{}
		signer              Signer
		wantErr             error
	}{
		{
			name: "missing tenant_id", tenantID: "",
			aggregateType: "Invoice", aggregateID: "inv_1", producerService: "billing-invoice",
			dataResidencyRegion: "us-west", payload: map[string]any{"a": 1}, signer: signer,
			wantErr: ErrMissingTenantID,
		},
		{
			name: "missing aggregate_type", tenantID: "tn_1",
			aggregateType: "", aggregateID: "inv_1", producerService: "billing-invoice",
			dataResidencyRegion: "us-west", payload: map[string]any{"a": 1}, signer: signer,
			wantErr: ErrMissingAggregateType,
		},
		{
			name: "missing aggregate_id", tenantID: "tn_1",
			aggregateType: "Invoice", aggregateID: "", producerService: "billing-invoice",
			dataResidencyRegion: "us-west", payload: map[string]any{"a": 1}, signer: signer,
			wantErr: ErrMissingAggregateID,
		},
		{
			name: "missing producer_service", tenantID: "tn_1",
			aggregateType: "Invoice", aggregateID: "inv_1", producerService: "",
			dataResidencyRegion: "us-west", payload: map[string]any{"a": 1}, signer: signer,
			wantErr: ErrMissingProducerService,
		},
		{
			name: "nil payload", tenantID: "tn_1",
			aggregateType: "Invoice", aggregateID: "inv_1", producerService: "billing-invoice",
			dataResidencyRegion: "us-west", payload: nil, signer: signer,
			wantErr: ErrMissingPayload,
		},
		{
			name: "missing signer", tenantID: "tn_1",
			aggregateType: "Invoice", aggregateID: "inv_1", producerService: "billing-invoice",
			dataResidencyRegion: "us-west", payload: map[string]any{"a": 1}, signer: nil,
			wantErr: ErrMissingSigningKey,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Append("ev_1", tt.tenantID, "brand_1", 1,
				tt.aggregateType, tt.aggregateID, tt.producerService, "evt_1",
				occurredAt, "US-CA", tt.dataResidencyRegion, "cor_1", "cau_1", "policy_v1",
				tt.payload, GenesisHash, tt.signer, "tester")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Append() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestAppend_MissingDataResidencyRegion(t *testing.T) {
	signer := newFakeSigner("key-v1")
	_, err := Append("ev_1", "tn_1", "brand_1", 1,
		"Invoice", "inv_1", "billing-invoice", "evt_1",
		time.Now().UTC(), "US-CA", "", "cor_1", "cau_1", "policy_v1",
		map[string]any{"a": 1}, GenesisHash, signer, "tester")
	if err == nil {
		t.Fatal("want error for missing data_residency_region, got nil")
	}
}

// ─── Append: malformed / empty payload ──────────────────────────────────────

func TestAppend_EmptyMapPayload_StillSerialises(t *testing.T) {
	// An empty (but non-nil) map serialises to "{}", which is valid JSON and
	// not the same as ErrMissingPayload — only nil or literal JSON null triggers that.
	signer := newFakeSigner("key-v1")
	r, err := Append("ev_1", "tn_1", "brand_1", 1,
		"Invoice", "inv_1", "billing-invoice", "evt_1",
		time.Now().UTC(), "US-CA", "us-west", "cor_1", "cau_1", "policy_v1",
		map[string]any{}, GenesisHash, signer, "tester")
	if err != nil {
		t.Fatalf("Append with empty map payload: unexpected error: %v", err)
	}
	if string(r.PayloadJSON) != "{}" {
		t.Errorf("PayloadJSON = %q, want {}", string(r.PayloadJSON))
	}
}

func TestAppend_TypedNilPayload_RejectedAsJSONNull(t *testing.T) {
	// A typed nil pointer is a non-nil interface{} (so the `payload == nil` guard
	// does not catch it) but marshals to the JSON literal "null", which the
	// second guard must still reject as ErrMissingPayload.
	type payloadStruct struct{ Foo string }
	var typedNil *payloadStruct

	signer := newFakeSigner("key-v1")
	_, err := Append("ev_1", "tn_1", "brand_1", 1,
		"Invoice", "inv_1", "billing-invoice", "evt_1",
		time.Now().UTC(), "US-CA", "us-west", "cor_1", "cau_1", "policy_v1",
		typedNil, GenesisHash, signer, "tester")
	if !errors.Is(err, ErrMissingPayload) {
		t.Fatalf("Append() error = %v, want ErrMissingPayload", err)
	}
}

func TestAppend_UnserialisablePayload_ReturnsError(t *testing.T) {
	// Go channels cannot be marshalled to JSON — json.Marshal must fail and the
	// error must be surfaced (not swallowed / not signed anyway).
	signer := newFakeSigner("key-v1")
	badPayload := make(chan int)

	_, err := Append("ev_1", "tn_1", "brand_1", 1,
		"Invoice", "inv_1", "billing-invoice", "evt_1",
		time.Now().UTC(), "US-CA", "us-west", "cor_1", "cau_1", "policy_v1",
		badPayload, GenesisHash, signer, "tester")
	if err == nil {
		t.Fatal("want serialisation error for unmarshallable payload, got nil")
	}
}

func TestAppend_SignerFailure_PropagatesError(t *testing.T) {
	signer := &fakeSigner{keyID: "key-v1", failSign: errors.New("kms unreachable")}
	_, err := Append("ev_1", "tn_1", "brand_1", 1,
		"Invoice", "inv_1", "billing-invoice", "evt_1",
		time.Now().UTC(), "US-CA", "us-west", "cor_1", "cau_1", "policy_v1",
		map[string]any{"a": 1}, GenesisHash, signer, "tester")
	if err == nil {
		t.Fatal("want error when KMS signing fails, got nil")
	}
}

// ─── Verify: single-record integrity ────────────────────────────────────────

func TestRecord_Verify_HappyPath(t *testing.T) {
	signer := newFakeSigner("key-v1")
	r := mustAppend(t, signer, GenesisHash, 1, map[string]any{"amount": 100})

	if err := r.Verify(signer); err != nil {
		t.Errorf("Verify() = %v, want nil", err)
	}
}

func TestRecord_Verify_TamperDetection(t *testing.T) {
	signer := newFakeSigner("key-v1")
	r := mustAppend(t, signer, GenesisHash, 1, map[string]any{"amount": 100})

	// Tamper with the payload after signing — this is exactly the class of
	// attack the hash chain exists to catch (e.g. someone directly editing a row).
	r.PayloadJSON = []byte(`{"amount":999999}`)

	err := r.Verify(signer)
	if !errors.Is(err, ErrPayloadTampered) {
		t.Fatalf("Verify() after payload tamper = %v, want ErrPayloadTampered", err)
	}
}

func TestRecord_Verify_TamperedPayloadHashField(t *testing.T) {
	// Tampering the stored PayloadHash field itself (instead of PayloadJSON)
	// must also be caught, since Verify recomputes the hash from PayloadJSON
	// and compares against the stored PayloadHash.
	signer := newFakeSigner("key-v1")
	r := mustAppend(t, signer, GenesisHash, 1, map[string]any{"amount": 100})

	r.PayloadHash = "deadbeef00000000000000000000000000000000000000000000000000000000"

	err := r.Verify(signer)
	if !errors.Is(err, ErrPayloadTampered) {
		t.Fatalf("Verify() after payload_hash tamper = %v, want ErrPayloadTampered", err)
	}
}

func TestRecord_Verify_SignatureInvalid_WhenSignatureBitsFlip(t *testing.T) {
	signer := newFakeSigner("key-v1")
	r := mustAppend(t, signer, GenesisHash, 1, map[string]any{"amount": 100})

	// Corrupt only the signature, leaving payload/hash consistent — hash check
	// passes but signature verification must fail.
	r.Signature = base64.StdEncoding.EncodeToString([]byte("not-the-real-signature"))

	err := r.Verify(signer)
	if !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("Verify() after signature corruption = %v, want ErrSignatureInvalid", err)
	}
}

func TestRecord_Verify_WrongSigningKeyID(t *testing.T) {
	// Simulate verifying against a signer that no longer trusts the key_id
	// stored on the record (e.g. the keyID was mutated/mis-recorded, or the
	// record claims a key that was never registered).
	signer := &fakeSigner{keyID: "key-v1", trusted: map[string]bool{"key-v1": true}}
	r := mustAppend(t, signer, GenesisHash, 1, map[string]any{"amount": 100})

	r.SigningKeyID = "key-unknown"

	err := r.Verify(signer)
	if !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("Verify() with untrusted key_id = %v, want ErrSignatureInvalid", err)
	}
}

func TestRecord_Verify_ChainFieldsAreSigningInputs(t *testing.T) {
	// PreviousHash and ChainSequence are part of the signing input, so mutating
	// either without re-signing must invalidate the signature — this is what
	// prevents an attacker from re-splicing a record into a different chain
	// position undetected.
	signer := newFakeSigner("key-v1")

	t.Run("mutated previous_hash", func(t *testing.T) {
		r := mustAppend(t, signer, GenesisHash, 1, map[string]any{"amount": 100})
		r.PreviousHash = "1111111111111111111111111111111111111111111111111111111111111111"
		if err := r.Verify(signer); !errors.Is(err, ErrSignatureInvalid) {
			t.Fatalf("Verify() after previous_hash splice = %v, want ErrSignatureInvalid", err)
		}
	})

	t.Run("mutated chain_sequence", func(t *testing.T) {
		r := mustAppend(t, signer, GenesisHash, 1, map[string]any{"amount": 100})
		r.ChainSequence = 42
		if err := r.Verify(signer); !errors.Is(err, ErrSignatureInvalid) {
			t.Fatalf("Verify() after chain_sequence splice = %v, want ErrSignatureInvalid", err)
		}
	})
}

// ─── Signing key rotation ────────────────────────────────────────────────────

// rotatingSigner simulates a Signer whose current signing key changes over
// time but which retains trust in prior keys for verification — exactly the
// contract rsaSigner implements via its `trusted` map.
type rotatingSigner struct {
	current *fakeSigner
	history map[string]*fakeSigner // keyID -> signer that can verify that keyID
}

func newRotatingSigner(keyID string) *rotatingSigner {
	s := newFakeSigner(keyID)
	return &rotatingSigner{current: s, history: map[string]*fakeSigner{keyID: s}}
}

func (rs *rotatingSigner) rotate(newKeyID string) {
	s := newFakeSigner(newKeyID)
	rs.current = s
	rs.history[newKeyID] = s
}

func (rs *rotatingSigner) Sign(input []byte) (signature, keyID, algorithm string, err error) {
	return rs.current.Sign(input)
}

func (rs *rotatingSigner) Verify(input []byte, signature, keyID string) error {
	s, ok := rs.history[keyID]
	if !ok {
		return errors.New("rotatingSigner: unknown key_id (not retained after rotation)")
	}
	return s.Verify(input, signature, keyID)
}

func TestKeyRotation_HistoricalRecordsStillVerify(t *testing.T) {
	rs := newRotatingSigner("key-v1")

	old := mustAppend(t, rs, GenesisHash, 1, map[string]any{"amount": 100})

	// Rotate to a new signing key — subsequent records use it.
	rs.rotate("key-v2")
	newer := mustAppend(t, rs, old.PayloadHash, 2, map[string]any{"amount": 200})

	if old.SigningKeyID == newer.SigningKeyID {
		t.Fatal("test setup error: expected different signing keys before/after rotation")
	}

	// Both must still verify against the (now-rotated) signer, because it
	// retains trust in the old key — this is the P0-6 requirement.
	if err := old.Verify(rs); err != nil {
		t.Errorf("Verify() of pre-rotation record after rotation: %v", err)
	}
	if err := newer.Verify(rs); err != nil {
		t.Errorf("Verify() of post-rotation record: %v", err)
	}
}

func TestKeyRotation_UnretainedKeyFailsVerification(t *testing.T) {
	// If a key is rotated out AND dropped from the trust store entirely
	// (operator error / key destroyed without registering it as trusted),
	// verification of records signed under that key must fail loudly rather
	// than silently succeed or silently skip verification.
	rs := newRotatingSigner("key-v1")
	old := mustAppend(t, rs, GenesisHash, 1, map[string]any{"amount": 100})

	// Simulate the old key being dropped from history entirely.
	delete(rs.history, "key-v1")
	rs.rotate("key-v2")

	err := old.Verify(rs)
	if err == nil {
		t.Fatal("Verify() with dropped historical key: want error, got nil")
	}
	if !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("Verify() with dropped historical key = %v, want wrapped ErrSignatureInvalid", err)
	}
}

// ─── VerifyChain: continuity, gaps, tamper, ordering ────────────────────────

func TestVerifyChain_HappyPath(t *testing.T) {
	signer := newFakeSigner("key-v1")
	r1 := mustAppend(t, signer, GenesisHash, 1, map[string]any{"seq": 1})
	r2 := mustAppend(t, signer, r1.PayloadHash, 2, map[string]any{"seq": 2})
	r3 := mustAppend(t, signer, r2.PayloadHash, 3, map[string]any{"seq": 3})

	if err := VerifyChain([]*Record{r1, r2, r3}); err != nil {
		t.Errorf("VerifyChain() = %v, want nil", err)
	}
}

func TestVerifyChain_EmptySlice(t *testing.T) {
	if err := VerifyChain(nil); err != nil {
		t.Errorf("VerifyChain(nil) = %v, want nil", err)
	}
	if err := VerifyChain([]*Record{}); err != nil {
		t.Errorf("VerifyChain([]) = %v, want nil", err)
	}
}

func TestVerifyChain_SingleGenesisRecord(t *testing.T) {
	signer := newFakeSigner("key-v1")
	r1 := mustAppend(t, signer, GenesisHash, 1, map[string]any{"seq": 1})

	if err := VerifyChain([]*Record{r1}); err != nil {
		t.Errorf("VerifyChain() single genesis record = %v, want nil", err)
	}
}

func TestVerifyChain_FirstRecordMustHaveGenesisHash(t *testing.T) {
	signer := newFakeSigner("key-v1")
	// seq=1 but previous_hash is NOT genesis — this is a chain break even
	// though there's nothing before it in the slice.
	r1 := mustAppend(t, signer, "not-the-genesis-hash", 1, map[string]any{"seq": 1})

	err := VerifyChain([]*Record{r1})
	if !errors.Is(err, ErrChainBreak) {
		t.Fatalf("VerifyChain() = %v, want ErrChainBreak", err)
	}
}

func TestVerifyChain_SequenceGapDetected(t *testing.T) {
	signer := newFakeSigner("key-v1")
	r1 := mustAppend(t, signer, GenesisHash, 1, map[string]any{"seq": 1})
	// Skip seq=2 entirely — simulates a deleted record.
	r3 := mustAppend(t, signer, r1.PayloadHash, 3, map[string]any{"seq": 3})

	err := VerifyChain([]*Record{r1, r3})
	if !errors.Is(err, ErrChainBreak) {
		t.Fatalf("VerifyChain() with sequence gap = %v, want ErrChainBreak", err)
	}
}

func TestVerifyChain_PreviousHashMismatch_TamperDetection(t *testing.T) {
	// Simulates single-record tampering: r2's payload was changed after the
	// fact, so r3.PreviousHash (captured at append time) no longer matches
	// the recomputed/stored PayloadHash of r2.
	signer := newFakeSigner("key-v1")
	r1 := mustAppend(t, signer, GenesisHash, 1, map[string]any{"seq": 1})
	r2 := mustAppend(t, signer, r1.PayloadHash, 2, map[string]any{"seq": 2})
	r3 := mustAppend(t, signer, r2.PayloadHash, 3, map[string]any{"seq": 3})

	// Tamper r2's PayloadHash (as if its payload/PayloadJSON were rewritten
	// and the hash recomputed) without cascading the change to r3.
	r2.PayloadHash = "tampered0000000000000000000000000000000000000000000000000000000"

	err := VerifyChain([]*Record{r1, r2, r3})
	if !errors.Is(err, ErrChainBreak) {
		t.Fatalf("VerifyChain() after mid-chain tamper = %v, want ErrChainBreak", err)
	}
}

func TestVerifyChain_OutOfOrderRecords_DetectedAsBreak(t *testing.T) {
	// VerifyChain requires ascending ChainSequence order as a precondition.
	// Feeding it out-of-order records must not silently "pass" — the sequence
	// gap/mismatch check must trip.
	signer := newFakeSigner("key-v1")
	r1 := mustAppend(t, signer, GenesisHash, 1, map[string]any{"seq": 1})
	r2 := mustAppend(t, signer, r1.PayloadHash, 2, map[string]any{"seq": 2})
	r3 := mustAppend(t, signer, r2.PayloadHash, 3, map[string]any{"seq": 3})

	err := VerifyChain([]*Record{r1, r3, r2}) // swapped r2/r3
	if !errors.Is(err, ErrChainBreak) {
		t.Fatalf("VerifyChain() with out-of-order records = %v, want ErrChainBreak", err)
	}
}

func TestVerifyChain_DuplicateSequence(t *testing.T) {
	signer := newFakeSigner("key-v1")
	r1 := mustAppend(t, signer, GenesisHash, 1, map[string]any{"seq": 1})
	r1dup := mustAppend(t, signer, GenesisHash, 1, map[string]any{"seq": 1, "dup": true})

	err := VerifyChain([]*Record{r1, r1dup})
	if !errors.Is(err, ErrChainBreak) {
		t.Fatalf("VerifyChain() with duplicate sequence = %v, want ErrChainBreak", err)
	}
}

// ─── Helpers ─────────────────────────────────────────────────────────────

// mustAppend builds a valid Record via the domain Append constructor, failing
// the test immediately on error. Used by tests that only care about the
// resulting Record's behaviour (Verify / VerifyChain), not Append's own
// validation, so it must not itself introduce hidden invariants.
func mustAppend(t *testing.T, signer Signer, previousHash string, chainSeq int64, payload interface{}) *Record {
	t.Helper()
	r, err := Append(
		"ev_"+time.Now().Format("150405.000000000")+"_"+string(rune('a'+int(chainSeq)%26)),
		"tn_1", "brand_1", chainSeq,
		"Invoice", "inv_1", "billing-invoice", "evt_1",
		time.Now().UTC(),
		"US-CA", "us-west", "cor_1", "cau_1", "policy_v1",
		payload, previousHash, signer, "tester",
	)
	if err != nil {
		t.Fatalf("mustAppend: Append failed: %v", err)
	}
	return r
}
