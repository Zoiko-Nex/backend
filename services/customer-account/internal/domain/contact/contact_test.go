package contact

import (
	"errors"
	"strings"
	"testing"
)

func TestCleanMethod(t *testing.T) {
	for _, c := range []struct{ kind, in, field, masked string }{
		{"EMAIL", " jo@example.test ", "email", "j***@example.test"},
		{"MOBILE", "+16465550123", "phone", "***0123"},
	} {
		_, field, masked, err := CleanMethod(c.kind, c.in)
		if err != nil || field != c.field || masked != c.masked {
			t.Errorf("%s: %q %q %v", c.in, field, masked, err)
		}
	}
	for _, c := range [][2]string{{"EMAIL", "Jo <jo@example.test>"}, {"EMAIL", "a@b\r\nBcc: x@y"}, {"EMAIL", ""}, {"PHONE", "6465550123"}, {"FAX", "+16465550123"}} {
		if _, _, _, err := CleanMethod(c[0], c[1]); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q accepted: %v", c, err)
		}
	}
}

func TestAddressClean(t *testing.T) {
	in := AddressInput{Type: "BILLING", Line1: "1 Test St", City: "Testville", State: "ny", PostalCode: "10010-1234", CountryCode: "us"}
	a, f, err := in.Clean()
	if err != nil || a.State != "NY" || a.CountryCode != "US" || f["address_line_1"] != "1 Test St" {
		t.Fatalf("%+v %v %v", a, f, err)
	}
	for name, change := range map[string]func(*AddressInput){
		"no street": func(a *AddressInput) { a.Line1 = "" }, "bad ZIP": func(a *AddressInput) { a.PostalCode = "1001" },
		"state name": func(a *AddressInput) { a.State = "New York" }, "country": func(a *AddressInput) { a.CountryCode = "USA" },
		"type": func(a *AddressInput) { a.Type = "HOME" }, "long": func(a *AddressInput) { a.PostalCode = strings.Repeat("1", 21) },
	} {
		bad := in
		change(&bad)
		if _, _, err := bad.Clean(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
}

func TestServiceStartedNeedsTheNotice(t *testing.T) {
	for status, want := range map[string]error{"DRAFT": nil, "PENDING_KYC": nil, "ACTIVE": ErrNoticeRequired, "SUSPENDED": ErrNoticeRequired, "TERMINATED": nil} {
		if err := (Holder{LifecycleStatus: status}).MayChange(); !errors.Is(err, want) {
			t.Errorf("%s: %v", status, err)
		}
	}
}
