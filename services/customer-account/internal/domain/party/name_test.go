package party

import "testing"

func TestMasked(t *testing.T) {
	for want, n := range map[string]Name{"T*** P***": {First: " Testname", Last: "Person"}, "É***": {Legal: "École"}, "": {}} {
		if got := n.Masked(); got != want {
			t.Errorf("%+v: %q, want %q", n, got, want)
		}
	}
}
