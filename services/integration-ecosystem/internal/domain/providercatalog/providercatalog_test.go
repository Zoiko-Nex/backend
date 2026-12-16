package providercatalog

import (
	"errors"
	"testing"
)

func TestLookup(t *testing.T) {
	for _, name := range []string{"nexus", " Transatel "} {
		if _, ok := Lookup(name); !ok {
			t.Errorf("%q not found", name)
		}
	}
	if _, ok := Lookup("stripe"); ok {
		t.Error("an unlisted provider must not be found")
	}
}

func TestApplyFillsEmptySettings(t *testing.T) {
	p, _ := Lookup("transatel")
	s := Settings{}
	if err := p.Apply(&s); err != nil {
		t.Fatal(err)
	}
	if s.BaseURL != "https://api.transatel.com" || s.AuthType != "OAUTH2_CLIENT_CREDENTIALS" ||
		s.ConnectorType != "MVNE_PLATFORM" || s.UATMode != "PRODUCTION_TEST_SUBSCRIBERS" ||
		s.TimeoutMs != 30000 || s.APIVersion != "1.43" {
		t.Errorf("got %+v", s)
	}
}

func TestApplyKeepsMatchingAndAdjustableSettings(t *testing.T) {
	p, _ := Lookup("nexus")
	s := Settings{BaseURL: "https://staging.nexus.example", AuthType: "jwt_password_grant", TimeoutMs: 45000, UATMode: "PROVIDER_SANDBOX"}
	if err := p.Apply(&s); err != nil {
		t.Fatal(err)
	}
	// Another host is allowed (a provider can issue a staging one); the auth
	// type is normalised to the catalogue's spelling.
	if s.BaseURL != "https://staging.nexus.example" || s.AuthType != "JWT_PASSWORD_GRANT" || s.TimeoutMs != 45000 || s.UATMode != "PROVIDER_SANDBOX" {
		t.Errorf("got %+v", s)
	}
}

func TestApplyRefusesContradictions(t *testing.T) {
	p, _ := Lookup("transatel")
	for name, s := range map[string]Settings{
		"wrong auth": {AuthType: "API_KEY"},
		"wrong type": {ConnectorType: "PAYMENT"},
	} {
		if err := p.Apply(&s); !errors.Is(err, ErrSettingsMismatch) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}
