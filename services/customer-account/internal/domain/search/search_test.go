package search

import (
	"errors"
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	const sim = "8901240100000000001"
	for _, c := range []struct {
		by, value string
		ok        bool
	}{
		{ByName, " Testname ", true}, {ByName, "T", false}, {ByName, "12", false},
		{ByEmail, "a@example.test", true}, {ByEmail, "example", false},
		{ByPhone, "(646) 555-0100", true}, {ByPhone, "0100", false},
		{BySIM, sim, true}, {BySIM, "0001", false},
		{ByAccount, "ACC-1", true}, {ByBill, "INV-1", true}, {ByOrder, "web-1", true}, {ByCustomer, " ", false},
		{"", "x", false}, {"name", "Testname", false}, {ByBill, strings.Repeat("x", 300), false},
	} {
		_, err := Query{By: c.by, Value: c.value}.Clean()
		if (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrInvalid)) {
			t.Errorf("%s %q: %v", c.by, c.value, err)
		}
	}
}
