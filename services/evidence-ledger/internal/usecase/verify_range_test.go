package usecase

import (
	"context"
	"encoding/base64"
	"testing"
)

// appendN appends n records for tenant tn_1 and returns the use cases.
func appendN(t *testing.T, n int) (*fakeRepository, *VerifyUseCase) {
	t.Helper()
	repo := newFakeRepository()
	signer := &fakeSigner{keyID: "key-v1"}
	uc := NewAppendUseCase(repo, signer, &fakeTxManager{})
	for i := 0; i < n; i++ {
		if _, err := uc.Execute(context.Background(), validAppendInput()); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	return repo, NewVerifyUseCase(repo, signer)
}

func TestVerifyChainRange_IntactRangeIsValid(t *testing.T) {
	_, verify := appendN(t, 3)
	out, err := verify.VerifyChainRange(context.Background(), "tn_1", 1, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Valid || !out.ChainValid || !out.HashValid || !out.SignatureValid {
		t.Fatalf("intact range = %+v, want all valid", out)
	}
	if out.ChainSequence != 3 {
		t.Errorf("ChainSequence = %d, want the last record (3)", out.ChainSequence)
	}
}

// The defect this guards: a record whose payload was changed after it was
// written must make the range invalid. It used to be reported Valid because
// HashValid was never cleared.
func TestVerifyChainRange_TamperedPayloadIsInvalid(t *testing.T) {
	repo, verify := appendN(t, 3)
	repo.records[1].PayloadJSON = []byte(`{"amount_minor_units":999999}`)

	out, err := verify.VerifyChainRange(context.Background(), "tn_1", 1, 3)
	if err != nil {
		t.Fatal(err)
	}
	if out.Valid || out.HashValid || out.SignatureValid {
		t.Fatalf("tampered range = %+v, want Valid, HashValid and SignatureValid false", out)
	}
	if out.ChainSequence != repo.records[1].ChainSequence || out.FailureReason == "" {
		t.Fatalf("failure must name the tampered record: %+v", out)
	}
}

// A forged signature must make the range invalid too; it used to be reported
// Valid for the same reason.
func TestVerifyChainRange_ForgedSignatureIsInvalid(t *testing.T) {
	repo, verify := appendN(t, 3)
	repo.records[2].Signature = base64.StdEncoding.EncodeToString([]byte("forged"))

	out, err := verify.VerifyChainRange(context.Background(), "tn_1", 1, 3)
	if err != nil {
		t.Fatal(err)
	}
	if out.Valid || out.SignatureValid {
		t.Fatalf("forged signature range = %+v, want Valid and SignatureValid false", out)
	}
	if !out.HashValid {
		t.Errorf("payload is untouched, HashValid should stay true: %+v", out)
	}
}
