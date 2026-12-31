// Package stepup is the contract for confirming one kind of sensitive action
// with a second factor. identity-tenancy issues a short-lived signed token after
// a correct code; the service doing the action accepts only a token for that
// kind, issued to the person asking. The token carries no subject, tenant or
// role, and its own audience, so it cannot be used to sign in anywhere.
package stepup

import "time"

const (
	// Header carries the token, beside the normal Authorization header.
	Header = "X-Step-Up-Token"
	// TTL is how long a confirmation lasts.
	TTL = 5 * time.Minute
	// WriteOff covers asking for, approving and correcting a bill write-off.
	WriteOff = "billing.write-off"
	// StaffSecondFactor covers turning off a second factor a staff member lost.
	StaffSecondFactor = "identity.staff-second-factor"
)

// Known tells whether a confirmation for purpose can be issued.
func Known(purpose string) bool { return purpose == WriteOff || purpose == StaffSecondFactor }

// Audience is the token audience for purpose.
func Audience(purpose string) string { return "step-up:" + purpose }
