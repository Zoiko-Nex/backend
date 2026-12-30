package brandsetup

import "time"

// Terms is what a customer can agree to on a day: who sells, and each document
// that applies then.
type Terms struct {
	Seller    string              `json:"seller"`
	Documents map[string]Document `json:"documents"`
}

// TermsOn takes the versions once approved, newest first. A document that is
// approved but applies from a later day leaves the one before it in use.
func TermsOn(approved []Setup, day time.Time) Terms {
	t := Terms{Documents: map[string]Document{}}
	if len(approved) == 0 {
		return t
	}
	t.Seller = approved[0].Content.Companies["SELLER"].LegalName
	today := day.UTC().Format(time.DateOnly)
	for _, kind := range DocumentKinds {
		for _, s := range approved {
			d, ok := s.Content.Documents[kind]
			if !ok {
				break // that version took the document away
			}
			if d.EffectiveFrom <= today {
				t.Documents[kind] = d
				break
			}
		}
	}
	return t
}
