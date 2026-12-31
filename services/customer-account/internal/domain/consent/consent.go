// Package consent holds what a customer agreed to, and how (closure item 13).
package consent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	Agreed  = "AGREED"
	Given   = "GIVEN" // the privacy notice is given, not agreed to
	Refused = "REFUSED"

	PrivacyNotice = "PRIVACY_NOTICE"
	maxProof      = 200
)

var (
	Documents = []string{"TERMS", PrivacyNotice, "REFUND_POLICY", "ACCEPTABLE_USE"}
	Marketing = []string{"MARKETING_EMAIL", "MARKETING_TEXT", "MARKETING_CALL"}
	ways      = []string{"IN_PERSON", "PHONE", "PAPER", "EMAIL"}

	ErrInvalid          = errors.New("invalid consent")
	ErrTermsChanged     = errors.New("the brand's terms are not the ones shown: read the current ones to the customer")
	ErrTermsUnavailable = errors.New("the brand's terms cannot be read right now")
)

// Document is one published document of the brand.
type Document struct {
	Version       string `json:"version"`
	URL           string `json:"url"`
	EffectiveFrom string `json:"effective_from"`
}

// Terms is what a customer of the brand can agree to today.
type Terms struct {
	Seller    string              `json:"seller"`
	Documents map[string]Document `json:"documents"`
}

// Choice is one thing the customer said. Version is the document's, as shown.
type Choice struct {
	Topic   string `json:"topic"`
	Action  string `json:"action"`
	Version string `json:"version"`
}

// Input is what the customer said in one conversation.
type Input struct {
	How     string   `json:"how"`
	Proof   string   `json:"proof"`
	Choices []Choice `json:"choices"`
}

func bad(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Clean checks the input. aboutTerms: a document is among the choices.
func (in Input) Clean() (_ Input, aboutTerms bool, err error) {
	in.Proof = strings.TrimSpace(in.Proof)
	if !slices.Contains(ways, in.How) {
		return in, false, bad("how must be one of %s", strings.Join(ways, ", "))
	}
	if utf8.RuneCountInString(in.Proof) > maxProof {
		return in, false, bad("the proof is longer than %d characters", maxProof)
	}
	if len(in.Choices) == 0 {
		return in, false, bad("there is nothing to record")
	}
	seen := map[string]bool{}
	agreed := false
	for _, c := range in.Choices {
		if seen[c.Topic] {
			return in, false, bad("%s is there twice", c.Topic)
		}
		seen[c.Topic] = true
		switch {
		case slices.Contains(Marketing, c.Topic):
			if c.Action != Agreed && c.Action != Refused {
				return in, false, bad("%s must be AGREED or REFUSED", c.Topic)
			}
			// 47 CFR 64.1200(f)(9): marketing calls and texts need written agreement.
			if c.Action == Agreed && c.Topic != "MARKETING_EMAIL" && in.Proof == "" {
				return in, false, bad("marketing texts and calls need written agreement: say where it is kept")
			}
		case slices.Contains(Documents, c.Topic):
			want := Agreed
			if c.Topic == PrivacyNotice {
				want = Given
			}
			if c.Action != want || c.Version == "" {
				return in, false, bad("%s must be %s, with the version shown", c.Topic, want)
			}
			aboutTerms = true
		default:
			return in, false, bad("unknown topic")
		}
		agreed = agreed || c.Action == Agreed
	}
	if agreed && in.How != "IN_PERSON" && in.Proof == "" {
		return in, false, bad("say where the proof is kept, such as the form or recording number")
	}
	return in, aboutTerms, nil
}

// Record is one kept answer. It is never changed.
type Record struct {
	ID            string    `json:"consent_id"`
	Topic         string    `json:"topic"`
	Action        string    `json:"action"`
	Version       string    `json:"document_version,omitempty"`
	URL           string    `json:"document_url,omitempty"`
	EffectiveFrom string    `json:"document_effective_from,omitempty"`
	Seller        string    `json:"seller,omitempty"`
	How           string    `json:"how"`
	Proof         string    `json:"proof,omitempty"`
	EvidenceID    string    `json:"evidence_id"`
	RecordedBy    string    `json:"recorded_by"`
	RecordedAt    time.Time `json:"recorded_at"`
}

// Outstanding lists the documents in use whose version the customer has no
// record of. records are newest first.
func Outstanding(t Terms, records []Record) []string {
	out := []string{}
	for _, topic := range Documents {
		d, inUse := t.Documents[topic]
		i := slices.IndexFunc(records, func(r Record) bool { return r.Topic == topic })
		if inUse && (i < 0 || records[i].Version != d.Version) {
			out = append(out, topic)
		}
	}
	return out
}

type Repository interface {
	Add(ctx context.Context, tenantID, brandID, customerID string, records []Record) error
	// List answers the customer's records, newest first.
	List(ctx context.Context, tenantID, customerID string) ([]Record, error)
	// Language is the language the customer asked for, or "".
	Language(ctx context.Context, tenantID, customerID string) (string, error)
	SetLanguage(ctx context.Context, tenantID, customerID, locale, actor string) error
}
