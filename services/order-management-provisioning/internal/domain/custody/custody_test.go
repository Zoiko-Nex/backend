package custody

import "testing"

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
