package piivault

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestCleanNamesTheFieldNeverTheValue(t *testing.T) {
	got, err := Clean(Fields{"email": "  a@example.test ", "phone": " "})
	if err != nil || len(got) != 1 || got["email"] != "a@example.test" {
		t.Fatalf("%v, %v", got, err)
	}
	for name, in := range map[string]Fields{
		"unknown": {"card_number": "4111111111111111"},
		"long":    {"email": strings.Repeat("x", 501)},
		"empty":   {"email": ""},
	} {
		_, err := Clean(in)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
		if strings.Contains(err.Error(), "4111") || strings.Contains(err.Error(), "xxx") {
			t.Errorf("%s: the message repeats the value: %v", name, err)
		}
	}
}

func TestEachPurposeSeesOnlyWhatItNeeds(t *testing.T) {
	for purpose, never := range map[string][]string{
		"billing":         {"email", "phone", "date_of_birth", "national_id"},
		"security_alert":  {"first_name", "address_line_1", "date_of_birth"},
		"service_message": {"first_name", "address_line_1", "date_of_birth"},
		"customer_care":   {"date_of_birth", "tax_id", "national_id"},
		"dispute":         {"date_of_birth", "national_id"},
	} {
		f, err := Readable(purpose)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range never {
			if slices.Contains(f, n) {
				t.Errorf("%s may read %s", purpose, n)
			}
		}
	}
	for _, p := range []string{"", "marketing"} {
		if _, err := Readable(p); !errors.Is(err, ErrPurpose) {
			t.Errorf("purpose %q: %v", p, err)
		}
	}
}

func TestReasonIsACode(t *testing.T) {
	if !ValidReason("ERASURE_REQUEST") || ValidReason("") || ValidReason("asked by Jane") {
		t.Fatal("reason must be a code, never free text")
	}
}
