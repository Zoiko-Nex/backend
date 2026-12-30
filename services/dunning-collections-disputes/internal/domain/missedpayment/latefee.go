package missedpayment

import "time"

// LateFee is what billing last answered about a late fee on the bill. Whether
// there is one, and how much, is billing's to decide from the tenant's rules.
type LateFee struct {
	AskedOn *time.Time
	Reason  string // why there is none
	ID      string // set once there is one; a bill has at most one
	Amount  int64
}

// LateFeeDue reports whether billing is to be asked today: once a day, until
// there is a fee, and only after a day on which the customer was already warned.
func (c *Case) LateFeeDue(today time.Time) bool {
	return c.LateFee.ID == "" && c.Warning.On != nil && c.Warning.On.Before(today) &&
		(c.LateFee.AskedOn == nil || c.LateFee.AskedOn.Before(today))
}
