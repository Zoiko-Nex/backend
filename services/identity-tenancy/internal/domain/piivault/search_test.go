package piivault

import (
	"fmt"
	"testing"
)

func TestTerms(t *testing.T) {
	got := Terms(Fields{"first_name": "Ana Mar\u00eda", "last_name": "O'Neil-Pe\u00f1a", "email": "A.B@Example.test", "phone": "+16465550100", "city": "Nowhere"})
	want := []Term{{"name", "ana"}, {"name", "maria"}, {"name", "oneil"}, {"name", "pena"}, {"email", "a.b@example.test"}, {"phone", "16465550100"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestWanted(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"name", " PENA ana "}:          "[{name pena} {name ana}] 2",
		{"email", "A.B@example.test"}:   "[{email a.b@example.test}] 1",
		{"phone", "(646) 555-0100"}:     "[{phone 6465550100} {phone 16465550100}] 1",
		{"phone", "+44 20 7946 0000"}:   "[{phone 442079460000}] 1",
		{"email", "example.test"}:       "refused",
		{"phone", "0100"}:               "refused",
		{"name", "--"}:                  "refused",
		{"date_of_birth", "1990-01-01"}: "refused",
	} {
		terms, need, err := Wanted(in[0], in[1])
		got := fmt.Sprint(terms, need)
		if err != nil {
			got = "refused"
		}
		if got != want {
			t.Errorf("%v: %s, want %s", in, got, want)
		}
	}
}
