package notification

import (
	"slices"
	"testing"
)

func TestCheck(t *testing.T) {
	id := "525b678e-4930-46aa-ad31-fbb0863402a6"
	for _, ok := range []string{"incident:" + id, "ticket:" + id + ":late", "service:billing:2026-12-30"} {
		if Check([]string{ok}) != nil {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "ticket", "ticket:" + id + ":late:x", "ticket:Pat Staff", "Ticket:1", "ticket:a@b.test"} {
		if Check([]string{bad}) == nil {
			t.Errorf("%q taken", bad)
		}
	}
	if Check(nil) == nil || Check(slices.Repeat([]string{"ticket:1"}, MaxKeys+1)) == nil {
		t.Error("the number of keys is not checked")
	}
}
