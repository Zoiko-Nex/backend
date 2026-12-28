// Package contact adds, replaces, verifies and erases a customer's contact
// details and addresses (backend #223, CL05-34).
package contact

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
	"github.com/zoiko/zoikonex/packages/platform/mailer"
	"golang.org/x/crypto/bcrypt"

	dom "zoikonex/customer-account/internal/domain/contact"
	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/repository/piivault"
	"zoikonex/customer-account/internal/repository/postgres"
)

const producer = "customer-account"

var (
	ErrEvidenceUnavailable = errors.New("the evidence ledger could not record this change")
	ErrVaultUnavailable    = piivault.ErrUnavailable
	ErrEmailNotSent        = errors.New("the code could not be emailed")
)

// Vault is the personal data vault. piivault.Client implements it.
type Vault interface {
	Store(ctx context.Context, tenantID, brandID, subjectID string, fields map[string]string) (string, error)
	Read(ctx context.Context, tenantID, token, purpose string) (map[string]string, error)
	Erase(ctx context.Context, tenantID, token, evidenceID string) error
}

type Usecase struct {
	repo     dom.Repository
	vault    Vault                 // nil: nothing can be stored, verified or erased
	evidence evidenceclient.Client // nil: every write is refused
	mail     mailer.Mailer         // nil: no code can be sent
	outbox   outbox.OutboxRepository
	tx       postgres.TxManager
	now      func() time.Time
}

func New(repo dom.Repository, vault Vault, ev evidenceclient.Client, mail mailer.Mailer, ob outbox.OutboxRepository, tx postgres.TxManager) *Usecase {
	return &Usecase{repo: repo, vault: vault, evidence: ev, mail: mail, outbox: ob, tx: tx, now: time.Now}
}

// Who names the customer and the person acting.
type Who struct{ TenantID, CustomerID, Actor string }

// inTx runs fn with the customer locked.
func (u *Usecase) inTx(ctx context.Context, who Who, fn func(ctx context.Context, h *dom.Holder) error) error {
	if uuid.Validate(who.CustomerID) != nil {
		return dom.ErrNotFound
	}
	return u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		h, err := u.repo.Lock(ctx, who.TenantID, who.CustomerID)
		if err != nil {
			return err
		}
		return fn(ctx, h)
	})
}

// record appends the fact to the Evidence Ledger and queues its event. The
// payload never carries the detail itself, not even masked.
func (u *Usecase) record(ctx context.Context, h *dom.Holder, aggregate, id, event, actor string, more map[string]any) (string, error) {
	payload := map[string]any{"event_type": event, "customer_id": h.CustomerID, "party_id": h.PartyID,
		"tenant_id": h.TenantID, "brand_id": h.BrandID, "actor": actor, "occurred_at": u.now().UTC().Format(time.RFC3339Nano)}
	for k, v := range more {
		payload[k] = v
	}
	evidenceID, err := evidenceclient.Record(ctx, u.evidence, &evidenceclient.AppendRequest{
		AggregateType: aggregate, AggregateID: id, ProducerService: producer, OccurredAt: u.now().UTC(), Payload: payload,
		CorrelationID: postgres.GetCorrelationID(ctx), TenantID: h.TenantID, BrandID: h.BrandID})
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrEvidenceUnavailable, err)
	}
	payload["evidence_id"] = evidenceID
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return evidenceID, u.outbox.Create(ctx, &outbox.Outbox{AggregateType: aggregate, AggregateID: id, EventType: event,
		PayloadJSON: string(body), Status: "PENDING"})
}

func (u *Usecase) store(ctx context.Context, h *dom.Holder, fields map[string]string) (string, error) {
	if u.vault == nil {
		return "", ErrVaultUnavailable
	}
	token, err := u.vault.Store(ctx, h.TenantID, h.BrandID, h.PartyID, fields)
	if errors.Is(err, piivault.ErrErased) {
		return "", dom.ErrErased
	}
	return token, err
}

// Replaced names the row a new detail replaces. The zero value adds.
type Replaced struct {
	ID      string
	Version int
}

// SaveMethod adds a contact, or replaces the one named. A replaced email must
// be verified again.
func (u *Usecase) SaveMethod(ctx context.Context, who Who, kind, value string, old Replaced) (*dom.Method, error) {
	value, field, masked, err := dom.CleanMethod(kind, value)
	if err != nil {
		return nil, err
	}
	m := &dom.Method{ID: uuid.NewString(), Type: kind, Masked: masked}
	err = u.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) error {
		if err := h.MayChange(); err != nil {
			return err
		}
		all, err := u.repo.ListMethods(ctx, h)
		if err != nil {
			return err
		}
		event, more := "ContactAdded", map[string]any{"contact_type": kind}
		current := ""
		for _, x := range all {
			if x.Status == dom.StatusActive && x.Type == kind {
				current = x.ID
			}
		}
		if old.ID == "" && current != "" {
			return dom.ErrExists
		}
		if old.ID != "" {
			if old.ID != current {
				return dom.ErrNotFound
			}
			if err := u.repo.EndMethod(ctx, h, old.ID, old.Version, who.Actor); err != nil {
				return err
			}
			event, more["replaces"] = "ContactReplaced", old.ID
		}
		if m.Token, err = u.store(ctx, h, map[string]string{field: value}); err != nil {
			return err
		}
		if m.EvidenceID, err = u.record(ctx, h, "ContactMethod", m.ID, event, who.Actor, more); err != nil {
			return err
		}
		return u.repo.AddMethod(ctx, h, m, who.Actor)
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

// SaveAddress adds an address, or replaces the one named.
func (u *Usecase) SaveAddress(ctx context.Context, who Who, in dom.AddressInput, old Replaced) (*dom.Address, error) {
	a, fields, err := in.Clean()
	if err != nil {
		return nil, err
	}
	a.ID = uuid.NewString()
	err = u.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) error {
		if err := h.MayChange(); err != nil {
			return err
		}
		all, err := u.repo.ListAddresses(ctx, h)
		if err != nil {
			return err
		}
		event, more := "AddressAdded", map[string]any{"address_type": a.Type}
		current := ""
		for _, x := range all {
			if x.Status == dom.StatusActive && x.Type == a.Type {
				current = x.ID
			}
		}
		if old.ID == "" && current != "" {
			return dom.ErrExists
		}
		if old.ID != "" {
			if old.ID != current {
				return dom.ErrNotFound
			}
			if err := u.repo.EndAddress(ctx, h, old.ID, old.Version, who.Actor); err != nil {
				return err
			}
			event, more["replaces"] = "AddressUpdated", old.ID
		}
		if a.Token, err = u.store(ctx, h, fields); err != nil {
			return err
		}
		if a.EvidenceID, err = u.record(ctx, h, "Address", a.ID, event, who.Actor, more); err != nil {
			return err
		}
		return u.repo.AddAddress(ctx, h, a, who.Actor)
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

// Details are a customer's contacts and addresses, earlier ones included.
type Details struct {
	Methods   []dom.Method  `json:"contact_methods"`
	Addresses []dom.Address `json:"addresses"`
}

func (u *Usecase) List(ctx context.Context, who Who) (d Details, err error) {
	err = u.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) (err error) {
		if d.Methods, err = u.repo.ListMethods(ctx, h); err != nil {
			return err
		}
		d.Addresses, err = u.repo.ListAddresses(ctx, h)
		return err
	})
	return d, err
}

// SendCode emails a new code to an unverified email address.
func (u *Usecase) SendCode(ctx context.Context, who Who, id string) error {
	if u.vault == nil {
		return ErrVaultUnavailable
	}
	if u.mail == nil {
		return fmt.Errorf("%w: no mail server is set", ErrEmailNotSent)
	}
	n, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		return err
	}
	code := fmt.Sprintf("%08d", n)
	hash, err := bcrypt.GenerateFromPassword([]byte(code), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	var email string
	err = u.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) error {
		if h.Erased {
			return dom.ErrErased
		}
		all, err := u.repo.ListMethods(ctx, h)
		if err != nil {
			return err
		}
		for _, m := range all {
			if m.ID != id || m.Type != dom.TypeEmail || m.Status != dom.StatusActive {
				continue
			}
			if m.Verified {
				return dom.ErrVerified
			}
			if m.CodeSentAt != nil && u.now().Sub(*m.CodeSentAt) < dom.CodeInterval {
				return dom.ErrTooSoon
			}
			f, err := u.vault.Read(ctx, h.TenantID, m.Token, piivault.PurposeSecurityAlert)
			if err != nil {
				return err
			}
			email = f["email"]
			return u.repo.SaveCode(ctx, h, id, string(hash), u.now().UTC(), who.Actor)
		}
		return dom.ErrNotFound
	})
	if err != nil {
		return err
	}
	text := "Your code to confirm this email address is " + code + ". It works for 15 minutes. If you did not ask for it, ignore this email."
	if err := u.mail.Send(ctx, email, "Your confirmation code", "<p>"+text+"</p>", text); err != nil {
		return fmt.Errorf("%w: %v", ErrEmailNotSent, err)
	}
	return nil
}

// Verify checks the code. A wrong try is counted even though it fails.
func (u *Usecase) Verify(ctx context.Context, who Who, id, code string) error {
	if uuid.Validate(id) != nil {
		return dom.ErrNotFound
	}
	var hash string
	err := u.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) (err error) {
		hash, err = u.repo.UseAttempt(ctx, h, id, u.now())
		return err
	})
	if err != nil {
		return err
	}
	if hash == "" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(code)) != nil {
		return dom.ErrWrongCode
	}
	return u.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) error {
		evidenceID, err := u.record(ctx, h, "ContactMethod", id, "ContactVerified", who.Actor, map[string]any{"contact_type": dom.TypeEmail})
		if err != nil {
			return err
		}
		return u.repo.MarkVerified(ctx, h, id, hash, evidenceID, who.Actor, u.now().UTC())
	})
}

// Erase destroys the customer's details in the vault and blanks what is
// readable here. It runs in the caller's transaction, which marks the customer
// erased. If that transaction fails afterwards the details are gone already, and
// asking again completes it.
func (u *Usecase) Erase(ctx context.Context, who Who, reference string) (evidenceID string, err error) {
	if u.vault == nil {
		return "", ErrVaultUnavailable
	}
	err = u.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) error {
		shared, err := u.repo.Shared(ctx, h)
		if err != nil {
			return err
		}
		if shared {
			return dom.ErrSharedParty
		}
		tokens, err := u.repo.Tokens(ctx, h)
		if err != nil {
			return err
		}
		if evidenceID, err = u.record(ctx, h, "Customer", h.CustomerID, "CustomerDetailsErased", who.Actor,
			map[string]any{"vault_records": len(tokens), "reference": reference}); err != nil {
			return err
		}
		for _, t := range tokens {
			if err := u.vault.Erase(ctx, h.TenantID, t, evidenceID); err != nil && !errors.Is(err, piivault.ErrErased) {
				return err
			}
		}
		return u.repo.Clear(ctx, h, who.Actor)
	})
	return evidenceID, err
}
