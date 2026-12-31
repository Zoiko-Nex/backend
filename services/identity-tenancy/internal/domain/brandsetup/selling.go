package brandsetup

import "time"

// SellingRule is the brand's choice to stop new sales until its setup is
// complete. The zero value means it was never made: selling does not wait.
type SellingRule struct {
	SetupRequired bool      `json:"setup_required"`
	Reason        string    `json:"reason,omitempty"`
	UpdatedBy     string    `json:"updated_by,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// NotReady lists what stops a customer from being sold to on a day: what the
// setup in force lacks, and documents that only apply from a later day. It
// takes the versions once approved, newest first.
func NotReady(approved []Setup, day time.Time) []string {
	if len(approved) == 0 {
		return Content{}.Missing()
	}
	now := approved[0].Content
	out, terms := now.Missing(), TermsOn(approved, day)
	for _, kind := range DocumentKinds {
		_, filled := now.Documents[kind]
		if _, applies := terms.Documents[kind]; filled && !applies {
			out = append(out, "document:"+kind)
		}
	}
	return out
}
