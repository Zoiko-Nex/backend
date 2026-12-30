package party

import (
	"errors"
	"fmt"
	"strings"
)

var ErrInvalidName = errors.New("invalid name")

// Name is what a person or organisation is called. It goes to the personal data
// vault only (ZN-ADR-013) and is never part of a Party.
type Name struct {
	First  string `json:"first_name"`
	Middle string `json:"middle_name"`
	Last   string `json:"last_name"`
	Legal  string `json:"legal_name"`
}

// Masked is the first letter of each name, for telling customers apart on a
// screen. It is all that is kept outside the vault.
func (n Name) Masked() string {
	var out []string
	for _, v := range []string{n.First, n.Last, n.Legal} {
		for _, r := range strings.TrimSpace(v) {
			out = append(out, string(r)+"***")
			break
		}
	}
	return strings.Join(out, " ")
}

// maxName keeps a name inside what the vault takes for one field.
const maxName = 200

// Fields checks the name for the kind of party and returns it as the vault keeps it.
func (n Name) Fields(partyType string) (map[string]string, error) {
	if !validPartyTypes[partyType] {
		return nil, ErrInvalidPartyType
	}
	out := map[string]string{}
	for field, v := range map[string]string{"first_name": n.First, "middle_name": n.Middle, "last_name": n.Last, "legal_name": n.Legal} {
		v = strings.TrimSpace(v)
		if len(v) > maxName {
			return nil, fmt.Errorf("%w: %s is too long", ErrInvalidName, field)
		}
		if v != "" {
			out[field] = v
		}
	}
	if partyType == TypeIndividual {
		if out["first_name"] == "" || out["last_name"] == "" {
			return nil, fmt.Errorf("%w: a person needs first_name and last_name", ErrInvalidName)
		}
	} else if out["legal_name"] == "" {
		return nil, fmt.Errorf("%w: an organisation needs legal_name", ErrInvalidName)
	}
	return out, nil
}
