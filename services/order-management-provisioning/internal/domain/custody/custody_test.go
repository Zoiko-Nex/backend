package custody

import "testing"

// ICCIDKey matches migration 000011's identity: spaces (any kind) and dashes
// removed, upper-cased. Synthetic ICCIDs only.
func TestICCIDKey(t *testing.T) {
	for in, want := range map[string]string{
		"8901240197000000001":        "8901240197000000001",
		"8901 2401 9700 0000 001":    "8901240197000000001",
		"8901-2401-9700-0000-001":    "8901240197000000001",
		" 8901 2401-9700\t0000-001 ": "8901240197000000001",
		"890124019700000000f":        "890124019700000000F",
		"":                           "",
	} {
		if got := ICCIDKey(in); got != want {
			t.Errorf("ICCIDKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidBrand(t *testing.T) {
	for id, want := range map[string]bool{
		"22222222-2222-4222-8222-222222222222": true,
		"":                                     false,
		"00000000-0000-0000-0000-000000000000": false,
		"brand-a":                              false,
	} {
		if got := ValidBrand(id); got != want {
			t.Errorf("ValidBrand(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestCustodyMoves(t *testing.T) {
	cases := []struct {
		from, to, simType, status string
		want                      error
	}{
		{Unrecorded, InStock, "PHYSICAL", "INVENTORY", nil},
		{InStock, Dispatched, "PHYSICAL", "ASSIGNED", nil},
		{Dispatched, WithCustomer, "PHYSICAL", "ACTIVATED", nil},
		{WithCustomer, Returned, "PHYSICAL", "TERMINATED", nil},
		{Returned, InStock, "PHYSICAL", "INVENTORY", ErrNotAllowed}, // must be inspected first
		{Returned, Quarantined, "PHYSICAL", "INVENTORY", nil},
		{Quarantined, InStock, "PHYSICAL", "INVENTORY", nil},
		{Quarantined, InStock, "PHYSICAL", "ACTIVATED", ErrNotStock},
		{Lost, InStock, "PHYSICAL", "INVENTORY", ErrNotAllowed}, // found SIMs are inspected
		{Lost, Quarantined, "PHYSICAL", "INVENTORY", nil},
		{Retired, InStock, "PHYSICAL", "INVENTORY", ErrNotAllowed},
		{InStock, Unrecorded, "PHYSICAL", "INVENTORY", ErrUnknownState},
		{InStock, "SOLD", "PHYSICAL", "INVENTORY", ErrUnknownState},
		{Unrecorded, Dispatched, "ESIM", "INVENTORY", ErrESIMNoCustody},
		{Unrecorded, Quarantined, "ESIM", "INVENTORY", nil},
		{Unrecorded, Retired, "ESIM", "INVENTORY", nil},
	}
	for _, c := range cases {
		if got := Check(c.from, c.to, c.simType, c.status); got != c.want {
			t.Errorf("%s -> %s (%s, %s): got %v, want %v", c.from, c.to, c.simType, c.status, got, c.want)
		}
	}
}
