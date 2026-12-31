// Package consent records what a customer agreed to, with the exact version of
// the brand's terms, and shows it.
package consent

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	dom "zoikonex/customer-account/internal/domain/consent"
	"zoikonex/customer-account/internal/domain/contact"
	"zoikonex/customer-account/internal/domain/message"
	"zoikonex/customer-account/internal/repository/postgres"
	contactUC "zoikonex/customer-account/internal/usecase/contact"
	"zoikonex/customer-account/internal/usecase/facts"
)

// Terms reads the brand's published terms. brandterms.Client implements it.
type Terms interface {
	Terms(ctx context.Context, tenantID, brandID string) (dom.Terms, error)
}

// Customers finds and locks the customer. The contact repository implements it.
type Customers interface {
	Lock(ctx context.Context, tenantID, customerID string) (*contact.Holder, error)
}

type Usecase struct {
	repo      dom.Repository
	customers Customers
	terms     Terms // nil: no document can be recorded
	facts     facts.Recorder
	tx        postgres.TxManager
}

func New(repo dom.Repository, customers Customers, terms Terms, f facts.Recorder, tx postgres.TxManager) *Usecase {
	return &Usecase{repo: repo, customers: customers, terms: terms, facts: f, tx: tx}
}

// Terms answers what a new customer of the brand can agree to today.
func (u *Usecase) Terms(ctx context.Context, tenantID, brandID string) (dom.Terms, error) {
	if u.terms == nil {
		return dom.Terms{}, dom.ErrTermsUnavailable
	}
	return u.terms.Terms(ctx, tenantID, brandID)
}

// View is a customer's consent. Terms is null when they could not be read; what
// is outstanding is then not known.
type View struct {
	Terms       *dom.Terms   `json:"terms"`
	Outstanding []string     `json:"outstanding"`
	Records     []dom.Record `json:"records"`
	// Language is what the customer asked to be written to in; "" is the brand's.
	Language string `json:"language"`
}

func (u *Usecase) holder(ctx context.Context, who contactUC.Who) (h *contact.Holder, err error) {
	if uuid.Validate(who.CustomerID) != nil {
		return nil, contact.ErrNotFound
	}
	err = u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		h, err = u.customers.Lock(ctx, who.TenantID, who.CustomerID)
		return err
	})
	return h, err
}

func (u *Usecase) View(ctx context.Context, who contactUC.Who) (*View, error) {
	h, err := u.holder(ctx, who)
	if err != nil {
		return nil, err
	}
	v := &View{Outstanding: []string{}}
	if v.Records, err = u.repo.List(ctx, who.TenantID, who.CustomerID); err != nil {
		return nil, err
	}
	if v.Language, err = u.repo.Language(ctx, who.TenantID, who.CustomerID); err != nil {
		return nil, err
	}
	if t, err := u.Terms(ctx, who.TenantID, h.BrandID); err == nil {
		v.Terms, v.Outstanding = &t, dom.Outstanding(t, v.Records)
	}
	return v, nil
}

// SetLanguage keeps the language the customer asked to be written to in; "" goes
// back to the brand's own.
func (u *Usecase) SetLanguage(ctx context.Context, who contactUC.Who, locale string) error {
	if locale != "" && message.Locale(locale) != nil {
		return fmt.Errorf("%w: the language must look like es-US", dom.ErrInvalid)
	}
	if uuid.Validate(who.CustomerID) != nil {
		return contact.ErrNotFound
	}
	return u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		h, err := u.customers.Lock(ctx, who.TenantID, who.CustomerID)
		if err != nil {
			return err
		}
		if h.Erased {
			return contact.ErrErased
		}
		if _, err := u.facts.Record(ctx, "Customer", h.CustomerID, "CustomerLanguageChosen", h.TenantID, h.BrandID,
			map[string]any{"customer_id": h.CustomerID, "actor": who.Actor, "language": locale}); err != nil {
			return err
		}
		return u.repo.SetLanguage(ctx, h.TenantID, h.CustomerID, locale, who.Actor)
	})
}

// Record keeps what the customer said. A document counts only in the version in
// use now, which is what the person recording it must have shown.
func (u *Usecase) Record(ctx context.Context, who contactUC.Who, in dom.Input) ([]dom.Record, error) {
	in, aboutTerms, err := in.Clean()
	if err != nil {
		return nil, err
	}
	h, err := u.holder(ctx, who)
	if err != nil {
		return nil, err
	}
	var terms dom.Terms
	if aboutTerms {
		if terms, err = u.Terms(ctx, who.TenantID, h.BrandID); err != nil {
			return nil, err
		}
	}
	now := u.facts.Now().UTC().Truncate(time.Microsecond)
	records := make([]dom.Record, 0, len(in.Choices))
	said := make([]map[string]string, 0, len(in.Choices))
	for _, c := range in.Choices {
		r := dom.Record{ID: uuid.NewString(), Topic: c.Topic, Action: c.Action, How: in.How, Proof: in.Proof, RecordedBy: who.Actor, RecordedAt: now}
		if c.Version != "" {
			d, ok := terms.Documents[c.Topic]
			if !ok || d.Version != c.Version {
				return nil, dom.ErrTermsChanged
			}
			r.Version, r.URL, r.EffectiveFrom, r.Seller = d.Version, d.URL, d.EffectiveFrom, terms.Seller
		}
		records = append(records, r)
		said = append(said, map[string]string{"consent_id": r.ID, "topic": r.Topic, "action": r.Action, "document_version": r.Version,
			"document_url": r.URL, "document_effective_from": r.EffectiveFrom, "seller": r.Seller})
	}
	err = u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		h, err := u.customers.Lock(ctx, who.TenantID, who.CustomerID)
		if err != nil {
			return err
		}
		if h.Erased {
			return contact.ErrErased
		}
		// The proof is typed by hand, so it stays out of the ledger and the event.
		evidenceID, err := u.facts.Record(ctx, "Customer", h.CustomerID, "CustomerConsentRecorded", h.TenantID, h.BrandID,
			map[string]any{"customer_id": h.CustomerID, "actor": who.Actor, "how": in.How, "proof_given": in.Proof != "", "consents": said})
		if err != nil {
			return err
		}
		for i := range records {
			records[i].EvidenceID = evidenceID
		}
		return u.repo.Add(ctx, h.TenantID, h.BrandID, h.CustomerID, records)
	})
	if err != nil {
		return nil, err
	}
	return records, nil
}
