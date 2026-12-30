// Package piivault stores, reads and erases personal data (ZN-ADR-013).
package piivault

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"

	"zoikonex/identity-tenancy/internal/domain/audit"
	dom "zoikonex/identity-tenancy/internal/domain/piivault"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

// AuditLog appends to the tenant's hash-chained audit trail.
type AuditLog interface {
	CreateAuditTrail(ctx context.Context, id, tenantID, eventType, actorID, actorType, ip, ua, payload string) (*audit.AuditTrail, error)
}

// Caller is the service asking.
type Caller struct {
	ID        string
	IP        string
	UserAgent string
}

type Usecase struct {
	repo   dom.Repository
	keys   dom.KeyService
	outbox audit.OutboxRepository
	audit  AuditLog
	tx     postgres.TxManager
	logger *slog.Logger
}

func New(repo dom.Repository, keys dom.KeyService, outbox audit.OutboxRepository, auditLog AuditLog, tx postgres.TxManager, logger *slog.Logger) *Usecase {
	return &Usecase{repo: repo, keys: keys, outbox: outbox, audit: auditLog, tx: tx, logger: logger}
}

// StoreInput is one set of details for a subject.
type StoreInput struct {
	TenantID, BrandID, SubjectID string
	Fields                       dom.Fields
	Caller                       Caller
}

// Store encrypts the details and returns a new token. Storing again for the
// same subject gives another token; earlier tokens keep their details.
func (u *Usecase) Store(ctx context.Context, in StoreInput) (string, error) {
	fields, err := dom.Clean(in.Fields)
	if err != nil {
		return "", err
	}
	for _, id := range []string{in.TenantID, in.BrandID, in.SubjectID} {
		if uuid.Validate(id) != nil || uuid.MustParse(id) == uuid.Nil {
			return "", fmt.Errorf("%w: tenant, brand_id and subject_id must be UUIDs", dom.ErrInvalid)
		}
	}
	rec := &dom.Record{Token: uuid.NewString()}
	err = u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := u.repo.LockSubject(ctx, in.TenantID, in.BrandID, in.SubjectID, in.Caller.ID)
		if err != nil {
			return err
		}
		if s.Status == dom.StatusShredded {
			return dom.ErrShredded
		}
		dek, err := u.dataKey(ctx, s, in.Caller.ID)
		if err != nil {
			return err
		}
		defer clear(dek)
		if rec.Fields, err = seal(dek, rec.Token, fields); err != nil {
			return err
		}
		rec.Subject = *s
		if err := u.repo.Create(ctx, rec, in.Caller.ID); err != nil {
			return err
		}
		terms := dom.Terms(fields)
		if len(terms) == 0 {
			return nil
		}
		digests, err := u.digests(ctx, in.TenantID, terms)
		if err != nil {
			return err
		}
		return u.repo.Index(ctx, rec, terms, digests)
	})
	if err != nil {
		return "", err
	}
	u.note(ctx, in.TenantID, "PII_STORED", in.Caller, map[string]any{"pii_token": rec.Token, "fields": sortedNames(fields)})
	return rec.Token, nil
}

// dataKey returns the subject's data key, made on its first use.
func (u *Usecase) dataKey(ctx context.Context, s *dom.Subject, actor string) ([]byte, error) {
	if s.WrappedDEK != "" {
		return u.keys.Unwrap(ctx, s.KeyName(), s.WrappedDEK)
	}
	dek := make([]byte, 32)
	if _, err := rand.Read(dek); err != nil {
		return nil, err
	}
	if err := u.keys.CreateKey(ctx, s.KeyName()); err != nil {
		return nil, err
	}
	wrapped, err := u.keys.Wrap(ctx, s.KeyName(), dek)
	if err != nil {
		return nil, err
	}
	s.WrappedDEK = wrapped
	return dek, u.repo.SetWrappedDEK(ctx, s, actor)
}

// Read returns the fields the purpose may see. The read is written to the audit
// trail first; without that entry nothing is returned.
func (u *Usecase) Read(ctx context.Context, tenantID, token, purpose string, by Caller) (dom.Fields, error) {
	readable, err := dom.Readable(purpose)
	if err != nil {
		return nil, err
	}
	rec, err := u.get(ctx, tenantID, token)
	if err != nil {
		return nil, err
	}
	if rec.Subject.Status == dom.StatusShredded {
		return nil, dom.ErrShredded
	}
	dek, err := u.keys.Unwrap(ctx, rec.Subject.KeyName(), rec.Subject.WrappedDEK)
	if err != nil {
		return nil, err
	}
	defer clear(dek)
	out := dom.Fields{}
	for name, sealed := range rec.Fields {
		if !slices.Contains(readable, name) {
			continue
		}
		if out[name], err = open(dek, rec.Token, name, sealed); err != nil {
			return nil, err
		}
	}
	if err := u.record(ctx, tenantID, "PII_READ", by, map[string]any{
		"pii_token": rec.Token, "purpose": purpose, "fields": sortedNames(out)}); err != nil {
		return nil, fmt.Errorf("the read could not be recorded: %w", err)
	}
	return out, nil
}

func (u *Usecase) digests(ctx context.Context, tenantID string, terms []dom.Term) ([]string, error) {
	inputs := make([]string, len(terms))
	for i, t := range terms {
		inputs[i] = t.Input()
	}
	name := dom.IndexKeyName(tenantID)
	if err := u.keys.CreateKey(ctx, name); err != nil { // does nothing when it exists
		return nil, err
	}
	return u.keys.Digests(ctx, name, inputs)
}

// Search returns the tokens of the records with this name, email or phone
// number. It reads no detail. The search is written to the audit trail, without
// what was searched for; without that entry nothing is returned.
func (u *Usecase) Search(ctx context.Context, tenantID, field, value, requestedBy string, by Caller) ([]string, error) {
	terms, need, err := dom.Wanted(field, value)
	if err != nil {
		return nil, err
	}
	digests, err := u.digests(ctx, tenantID, terms)
	if err != nil {
		return nil, err
	}
	tokens, err := u.repo.Find(ctx, tenantID, field, digests, need)
	if err != nil {
		return nil, err
	}
	if err := u.record(ctx, tenantID, "PII_SEARCHED", by, map[string]any{
		"field": field, "matches": len(tokens), "requested_by": requestedBy}); err != nil {
		return nil, fmt.Errorf("the search could not be recorded: %w", err)
	}
	return tokens, nil
}

// Status answers ACTIVE or SHREDDED without reading any detail.
func (u *Usecase) Status(ctx context.Context, tenantID, token string) (string, error) {
	rec, err := u.get(ctx, tenantID, token)
	if err != nil {
		return "", err
	}
	return rec.Subject.Status, nil
}

// Shred erases every detail of the token's subject, for all its tokens. It
// cannot be undone. Repeating it is safe.
func (u *Usecase) Shred(ctx context.Context, tenantID, token, reason, evidenceID string, by Caller) error {
	if !dom.ValidReason(reason) {
		return fmt.Errorf("%w: reason must be a code such as ERASURE_REQUEST", dom.ErrInvalid)
	}
	rec, err := u.get(ctx, tenantID, token)
	if err != nil {
		return err
	}
	done := false
	err = u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := u.repo.LockSubject(ctx, tenantID, rec.Subject.BrandID, rec.Subject.SubjectID, by.ID)
		if err != nil || s.Status == dom.StatusShredded {
			return err
		}
		if err := u.repo.Shred(ctx, s, reason, evidenceID, by.ID); err != nil {
			return err
		}
		payload, err := json.Marshal(map[string]any{"subject_id": s.SubjectID, "reason": reason, "evidence_id": evidenceID,
			"erased_at": time.Now().UTC().Format(time.RFC3339)})
		if err != nil {
			return err
		}
		if err := u.outbox.Create(ctx, &audit.Outbox{AggregateType: "Subject", AggregateID: s.SubjectID,
			EventType: "SubjectErased", PayloadJSON: string(payload)}); err != nil {
			return err
		}
		done = true
		// Last: a failure here undoes the rows and the caller asks again. If
		// the commit then fails, asking again finds the key already gone.
		return u.keys.DestroyKey(ctx, s.KeyName())
	})
	if err != nil {
		return err
	}
	if done {
		u.note(ctx, tenantID, "PII_SHREDDED", by, map[string]any{"pii_token": rec.Token, "reason": reason, "evidence_id": evidenceID})
	}
	return nil
}

func (u *Usecase) get(ctx context.Context, tenantID, token string) (*dom.Record, error) {
	if uuid.Validate(token) != nil {
		return nil, dom.ErrNotFound
	}
	rec, err := u.repo.Get(ctx, tenantID, token)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, dom.ErrNotFound
	}
	return rec, nil
}

func (u *Usecase) record(ctx context.Context, tenantID, event string, by Caller, payload map[string]any) error {
	payload["correlation_id"] = postgres.GetCorrelationID(ctx)
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = u.audit.CreateAuditTrail(ctx, uuid.NewString(), tenantID, event, by.ID, "Machine", by.IP, by.UserAgent, string(b))
	return err
}

// note records something already committed: the row itself says who did it, so a
// failure is reported and does not undo it.
func (u *Usecase) note(ctx context.Context, tenantID, event string, by Caller, payload map[string]any) {
	if err := u.record(ctx, tenantID, event, by, payload); err != nil {
		u.logger.ErrorContext(ctx, "pii vault: audit entry not written", slog.String("event", event), slog.String("error", err.Error()))
	}
}

func sortedNames(f dom.Fields) []string {
	out := make([]string, 0, len(f))
	for k := range f {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func gcm(dek []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// place ties a ciphertext to its token and field, so a value moved to another
// row or field does not decrypt.
func place(token, field string) []byte { return []byte(token + "/" + field) }

func seal(dek []byte, token string, fields dom.Fields) (map[string]string, error) {
	aead, err := gcm(dek)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(fields))
	for name, value := range fields {
		nonce := make([]byte, aead.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return nil, err
		}
		out[name] = base64.StdEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(value), place(token, name)))
	}
	return out, nil
}

var errUnreadable = errors.New("a stored detail does not decrypt")

func open(dek []byte, token, field, sealed string) (string, error) {
	aead, err := gcm(dek)
	if err != nil {
		return "", err
	}
	b, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(b) < aead.NonceSize() {
		return "", errUnreadable
	}
	plain, err := aead.Open(nil, b[:aead.NonceSize()], b[aead.NonceSize():], place(token, field))
	if err != nil {
		return "", errUnreadable
	}
	return string(plain), nil
}
