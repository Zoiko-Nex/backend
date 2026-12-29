package party

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"zoikonex/customer-account/internal/domain/party"
	"zoikonex/customer-account/internal/repository/piivault"
)

type fakeVault struct {
	fields  map[string]string
	subject string
	err     error
}

func (v *fakeVault) Store(_ context.Context, _, _, subject string, f map[string]string) (string, error) {
	v.subject, v.fields = subject, f
	return "vault_tok", v.err
}

func TestNameGoesToTheVaultOnly(t *testing.T) {
	ctx, repo, ob, vault := context.Background(), newFakePartyRepo(), &fakeOutboxRepo{}, &fakeVault{}
	uc := NewPartyUsecase(repo, ob, &fakeTxManager{}, WithVault(vault))
	in := validCreateInput()
	in.PIIToken, in.Name = "", &party.Name{First: " Testname ", Last: "Person"}
	p, err := uc.CreateParty(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if p.PIIToken != "vault_tok" || vault.subject != in.ID || vault.fields["first_name"] != "Testname" || len(vault.fields) != 2 {
		t.Fatalf("party %+v, vault %+v", p, vault)
	}
	if _, err := uc.Rename(ctx, in.TenantID, in.ID, party.Name{First: "Testname", Last: "Newname"}, "", "u"); err != nil || vault.fields["last_name"] != "Newname" {
		t.Fatalf("rename: %v, %v", err, vault.fields)
	}
	for _, kept := range []any{p, ob.messages, repo.parties} {
		if b, _ := json.Marshal(kept); strings.Contains(string(b), "Testname") {
			t.Errorf("the name is outside the vault: %s", b)
		}
	}
	if _, err := uc.Rename(ctx, "another tenant", in.ID, *in.Name, "", "u"); !errors.Is(err, party.ErrNotFound) {
		t.Errorf("another tenant: %v", err)
	}
}

func TestPartyNeedsAName(t *testing.T) {
	ctx, repo := context.Background(), newFakePartyRepo()
	for name, c := range map[string]struct {
		kind  string
		name  party.Name
		vault Vault
		want  error
	}{
		"person without a last name": {party.TypeIndividual, party.Name{First: "A"}, &fakeVault{}, party.ErrInvalidName},
		"blank":                      {party.TypeIndividual, party.Name{First: " ", Last: " "}, &fakeVault{}, party.ErrInvalidName},
		"company with a person name": {party.TypeBusiness, party.Name{First: "A", Last: "B"}, &fakeVault{}, party.ErrInvalidName},
		"too long":                   {party.TypeBusiness, party.Name{Legal: strings.Repeat("x", 201)}, &fakeVault{}, party.ErrInvalidName},
		"unknown kind":               {"ORGANISATION", party.Name{Legal: "A"}, &fakeVault{}, party.ErrInvalidPartyType},
		"no vault":                   {party.TypeBusiness, party.Name{Legal: "A"}, nil, piivault.ErrUnavailable},
		"vault down":                 {party.TypeBusiness, party.Name{Legal: "A"}, &fakeVault{err: piivault.ErrUnavailable}, piivault.ErrUnavailable},
	} {
		in := validCreateInput()
		in.PIIToken, in.PartyType, in.Name = "", c.kind, &c.name
		if _, err := NewPartyUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{}, WithVault(c.vault)).CreateParty(ctx, in); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(repo.parties) != 0 {
		t.Error("a party was saved")
	}
}
