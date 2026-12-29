package piivault

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Fields a subject can be found by.
const (
	SearchName  = "name"
	SearchEmail = "email"
	SearchPhone = "phone"
)

// MaxMatches is the most tokens one search answers.
const MaxMatches = 200

// Term is one thing the index holds a digest of.
type Term struct{ Field, Value string }

// Input is what is digested. The field is part of it, so a name and an email
// that read the same have different digests.
func (t Term) Input() string { return t.Field + "\x00" + t.Value }

// Terms are what stored details can be found by.
func Terms(f Fields) []Term {
	var out []Term
	add := func(field, value string) {
		if t := (Term{field, value}); value != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	for _, name := range names {
		for _, w := range words(f[name]) {
			add(SearchName, w)
		}
	}
	add(SearchEmail, strings.ToLower(f["email"]))
	add(SearchPhone, digits(f["phone"]))
	return out
}

// Wanted are the terms to look for, and how many of them a record must have:
// every word of a name, or either way of writing a phone number.
func Wanted(field, value string) (terms []Term, need int, err error) {
	value = strings.TrimSpace(value)
	switch field {
	case SearchName:
		terms = Terms(Fields{"legal_name": value})
		need = len(terms)
	case SearchEmail:
		if strings.Contains(value, "@") {
			terms, need = Terms(Fields{"email": value}), 1
		}
	case SearchPhone:
		d := digits(value)
		if len(d) >= 7 && len(d) <= 15 {
			terms, need = []Term{{SearchPhone, d}}, 1
		}
		if len(d) == 10 { // a US number without its country code
			terms = append(terms, Term{SearchPhone, "1" + d})
		}
	}
	if len(terms) == 0 || len(value) > maxFieldLength {
		return nil, 0, fmt.Errorf("%w: search by a name, a full email address or a full phone number", ErrInvalid)
	}
	return terms, need, nil
}

// words splits a name into lower-case words without accents.
func words(s string) []string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) || r == '\'' || r == '\u2019' {
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFKD.String(s))
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
}
