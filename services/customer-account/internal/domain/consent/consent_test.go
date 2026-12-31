package consent

import (
	"errors"
	"testing"
)

func TestInputIsRefusedWithoutWhatTheLawNeeds(t *testing.T) {
	terms := Choice{Topic: "TERMS", Action: Agreed, Version: "1"}
	for name, c := range map[string]struct {
		in Input
		ok bool
	}{
		"terms in person":          {Input{How: "IN_PERSON", Choices: []Choice{terms}}, true},
		"terms by phone, no proof": {Input{How: "PHONE", Choices: []Choice{terms}}, false},
		"terms by phone":           {Input{How: "PHONE", Proof: "Recording 12", Choices: []Choice{terms}}, true},
		"no version":               {Input{How: "IN_PERSON", Choices: []Choice{{Topic: "TERMS", Action: Agreed}}}, false},
		"notice agreed":            {Input{How: "IN_PERSON", Choices: []Choice{{Topic: PrivacyNotice, Action: Agreed, Version: "1"}}}, false},
		"notice given by phone":    {Input{How: "PHONE", Choices: []Choice{{Topic: PrivacyNotice, Action: Given, Version: "1"}}}, true},
		"terms refused":            {Input{How: "IN_PERSON", Choices: []Choice{{Topic: "TERMS", Action: Refused, Version: "1"}}}, false},
		"texts, nothing written":   {Input{How: "IN_PERSON", Choices: []Choice{{Topic: "MARKETING_TEXT", Action: Agreed}}}, false},
		"texts, written":           {Input{How: "IN_PERSON", Proof: "Form 7", Choices: []Choice{{Topic: "MARKETING_TEXT", Action: Agreed}}}, true},
		"no more texts, by phone":  {Input{How: "PHONE", Choices: []Choice{{Topic: "MARKETING_TEXT", Action: Refused}}}, true},
		"twice":                    {Input{How: "IN_PERSON", Choices: []Choice{terms, terms}}, false},
		"nothing":                  {Input{How: "IN_PERSON"}, false},
		"unknown":                  {Input{How: "IN_PERSON", Choices: []Choice{{Topic: "OTHER", Action: Agreed}}}, false},
		"unknown way":              {Input{How: "SOMEHOW", Choices: []Choice{terms}}, false},
	} {
		if _, _, err := c.in.Clean(); (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrInvalid)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
