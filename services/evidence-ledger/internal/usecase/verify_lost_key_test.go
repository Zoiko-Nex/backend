package usecase

import (
	"context"
	"testing"

	"zoikonex/evidence-ledger/internal/domain/evidence"
)

// Issue #148: after a restart with an ephemeral key, records signed before the
// restart were reported as tampered. They cannot be checked, which is not the
// same thing: report SIGNING_KEY_UNAVAILABLE.
func TestVerify_RecordSignedByALostKeyIsNotReportedAsTampered(t *testing.T) {
	before, err := evidence.NewRSASigner("", "", true)
	if err != nil {
		t.Fatal(err)
	}
	repo := newFakeRepository()
	in := validAppendInput()
	rec, err := NewAppendUseCase(repo, before, &fakeTxManager{}).Execute(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}

	// Restart: a new ephemeral key, the old one is gone.
	after, err := evidence.NewRSASigner("", "", true)
	if err != nil {
		t.Fatal(err)
	}
	verify := NewVerifyUseCase(repo, after)

	out, err := verify.VerifySingle(context.Background(), in.TenantID, rec.EvidenceID)
	if err != nil {
		t.Fatal(err)
	}
	if out.Valid || !out.HashValid || out.Result != ResultSigningKeyUnavailable {
		t.Fatalf("single = %+v, want not valid, hash valid, result %s", out, ResultSigningKeyUnavailable)
	}
	if got := repo.verificationLogs[len(repo.verificationLogs)-1].Result; got != "SIGNATURE_INVALID" {
		t.Fatalf("logged %s, want SIGNATURE_INVALID (the log's allowed values)", got)
	}

	rng, err := verify.VerifyChainRange(context.Background(), in.TenantID, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if rng.Valid || !rng.HashValid || rng.Result != ResultSigningKeyUnavailable {
		t.Fatalf("range = %+v, want result %s", rng, ResultSigningKeyUnavailable)
	}

	// A record that was really changed is still TAMPERED, with either key.
	repo.records[0].PayloadJSON = []byte(`{"amount_minor_units":1}`)
	out, err = verify.VerifySingle(context.Background(), in.TenantID, rec.EvidenceID)
	if err != nil {
		t.Fatal(err)
	}
	if out.Result != "TAMPERED" {
		t.Fatalf("changed record = %s, want TAMPERED", out.Result)
	}
}

func TestVerify_ValidRecordReportsValid(t *testing.T) {
	repo := newFakeRepository()
	s := &fakeSigner{keyID: "key-v1"}
	in := validAppendInput()
	rec, err := NewAppendUseCase(repo, s, &fakeTxManager{}).Execute(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := NewVerifyUseCase(repo, s).VerifySingle(context.Background(), in.TenantID, rec.EvidenceID)
	if err != nil || out.Result != "VALID" {
		t.Fatalf("result %+v, %v; want VALID", out, err)
	}
}
