package invocation

import "testing"

func TestMaskIdentifiersHidesSubscriberNumbers(t *testing.T) {
	got := maskIdentifiers("GENS-0013 Invalid MSISDN 2065550100 for ICCID 8901240180144139000")
	want := "GENS-0013 Invalid MSISDN ••••••0100 for ICCID •••••••••••••••9000"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if maskIdentifiers("GENS-0403 retry in 300 seconds") != "GENS-0403 retry in 300 seconds" {
		t.Fatal("short numbers and codes must be left alone")
	}
}
