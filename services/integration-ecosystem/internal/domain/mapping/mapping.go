// Package mapping implements INT-ARC-012: a mapping between canonical ZoikoNex
// values and a provider's own is a registered, versioned MappingDefinition, and
// "unregistered mappings embedded only in code are a certification failure".
//
// integration_mapping_versions has held a mapping's identity since migration
// 000010 — name, version, schemas, spec URL and an is_registered flag. What it
// never held was the mappings themselves, so every translation in this service
// was either absent or embedded in code: the exact thing that flag forbids.
package mapping

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Kind is what a mapping translates. Explicit rather than inferred from the
// mapping's name, because a plan and a feature are different translation domains
// and the same provider string can legitimately appear in both.
type Kind string

const (
	KindPlan        Kind = "PLAN"
	KindFeature     Kind = "FEATURE"
	KindBillingCode Kind = "BILLING_CODE"
	KindStatus      Kind = "STATUS"
	KindResultCode  Kind = "RESULT_CODE"
)

var validKinds = map[Kind]bool{
	KindPlan: true, KindFeature: true, KindBillingCode: true,
	KindStatus: true, KindResultCode: true,
}

var (
	// ErrNotRegistered is INT-ARC-012. An unregistered mapping does not resolve —
	// it is not a draft that happens to work, it is a certification failure
	// waiting to be found.
	ErrNotRegistered = errors.New("mapping is not registered, so it does not resolve (INT-ARC-012)")
	// ErrNoMapping means no entry translates the requested value. Deliberately an
	// error rather than an empty string in the forward direction: an unmapped
	// product must not fall through to a provider default.
	ErrNoMapping = errors.New("no registered mapping for this value")
	// ErrAmbiguous means two active entries claim the same value. The unique
	// indexes make it unreachable; it exists so the code never picks one.
	ErrAmbiguous = errors.New("two active entries map this value, so it cannot be resolved")
	// ErrInvalidKind is an unrecognised mapping kind.
	ErrInvalidKind = errors.New("unrecognised mapping kind")
	// ErrIncomplete is a mapping or entry missing a required field.
	ErrIncomplete = errors.New("a mapping entry requires a kind, a canonical value and a provider value")
	// ErrBlockedInternalSKU: DXT0001 and DXT0002 are internal SKUs (DriverX
	// Voice Boost add-ons, issue #226) and are never translated to or from a
	// provider value.
	ErrBlockedInternalSKU = errors.New("DXT0001 and DXT0002 are internal SKUs and are never a canonical or provider value")
	// ErrSelfRegistration is INT-MON-006 applied to mappings: a plan mapping
	// decides what a subscriber is billed for, so the person who wrote it is not
	// the person who attests it is fit for production.
	ErrSelfRegistration = errors.New("the author of a mapping cannot register it (INT-MON-006)")
	// ErrAlreadyRegistered means the mapping has already been attested. Registering
	// again would replace one attribution with another and lose the first.
	ErrAlreadyRegistered = errors.New("mapping is already registered")
	// ErrEmptyMapping refuses registration of a mapping with no entries, which
	// would resolve nothing while claiming to be production-ready.
	ErrEmptyMapping = errors.New("a mapping with no entries cannot be registered")
	// ErrConnectorNotFound means the connector a mapping names does not belong
	// to the caller's tenant. A connector of another tenant and one that does
	// not exist give the same answer, so a caller cannot learn which ids exist.
	ErrConnectorNotFound = errors.New("connector not found")
	// ErrVersionExists means the tenant already has a mapping with this name
	// and version. Versions are unique per tenant, so another tenant's
	// mappings never collide with, or reveal themselves to, this one.
	ErrVersionExists = errors.New("a mapping with this name and version already exists")
)

// Definition is a versioned mapping's identity.
type Definition struct {
	MappingID   string `json:"mapping_id"`
	TenantID    string `json:"-"`
	ConnectorID string `json:"connector_id,omitempty"`
	Name        string `json:"mapping_name"`
	Version     string `json:"version"`

	SpecURL  string `json:"mapping_spec_url,omitempty"`
	SpecHash string `json:"mapping_spec_hash,omitempty"`

	IsRegistered bool       `json:"is_registered"`
	IsActive     bool       `json:"is_active"`
	CreatedBy    string     `json:"created_by,omitempty"`
	RegisteredBy string     `json:"registered_by,omitempty"`
	RegisteredAt *time.Time `json:"registered_at,omitempty"`
	// RegistrationOverrideReason is set when a super-admin registered their own
	// mapping. It keeps a solo registration distinguishable from an independent one.
	RegistrationOverrideReason string    `json:"registration_override_reason,omitempty"`
	CreatedAt                  time.Time `json:"created_at"`

	// EntryCount is populated on reads so a caller can see whether a mapping
	// resolves anything without fetching every entry.
	EntryCount int `json:"entry_count"`
}

// Entry is one translation pair.
type Entry struct {
	EntryID        string    `json:"entry_id"`
	MappingID      string    `json:"mapping_id"`
	TenantID       string    `json:"-"`
	Kind           Kind      `json:"entry_kind"`
	CanonicalValue string    `json:"canonical_value"`
	ProviderValue  string    `json:"provider_value"`
	Notes          string    `json:"notes,omitempty"`
	IsActive       bool      `json:"is_active"`
	CreatedBy      string    `json:"created_by,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// Validate checks an entry before persistence.
func (e Entry) Validate() error {
	if !validKinds[e.Kind] {
		return ErrInvalidKind
	}
	if strings.TrimSpace(e.CanonicalValue) == "" || strings.TrimSpace(e.ProviderValue) == "" {
		return ErrIncomplete
	}
	if blockedInternalSKUs[strings.ToUpper(strings.TrimSpace(e.CanonicalValue))] ||
		blockedInternalSKUs[strings.ToUpper(strings.TrimSpace(e.ProviderValue))] {
		return ErrBlockedInternalSKU
	}
	return nil
}

// blockedInternalSKUs (issue #226). Kept here rather than imported so the
// domain packages stay independent; providercontract holds the same list.
var blockedInternalSKUs = map[string]bool{"DXT0001": true, "DXT0002": true}

// Repository persists mapping definitions and their entries.
type Repository interface {
	CreateDefinition(ctx context.Context, d Definition) (*Definition, error)
	GetDefinition(ctx context.Context, mappingID string) (*Definition, error)
	ListDefinitions(ctx context.Context, connectorID string) ([]Definition, error)
	// Register attests that a mapping is fit for production. It refuses a
	// mapping with no entries, and a self-registration unless overrideReason
	// is given (a super-admin acting alone; the caller checks the role).
	Register(ctx context.Context, mappingID, registrar, overrideReason string) (*Definition, error)
	AddEntries(ctx context.Context, mappingID, actor string, entries []Entry) ([]Entry, error)
	ListEntries(ctx context.Context, mappingID string, kind Kind) ([]Entry, error)
	// Deactivate retires an entry. Entries are never deleted: a mapping that was
	// once in force is what explains a historical translation.
	Deactivate(ctx context.Context, entryID, actor string) error

	// ResolveForward translates a canonical value to a provider value. Only a
	// registered, active mapping resolves.
	ResolveForward(ctx context.Context, connectorID string, kind Kind, canonicalValue string) (string, error)
	// ResolveReverse translates a provider value back.
	ResolveReverse(ctx context.Context, connectorID string, kind Kind, providerValue string) (string, error)
}

// CanRegister enforces the two conditions on attesting a mapping.
//
// Kept in the domain rather than the repository so the reasons are stated once
// and the repository is left to persistence.
//
// overrideReason lifts the self-registration rule only: a super-admin may attest
// their own mapping, as they may run an activation alone (migration 000032). The
// reason is stored with the registration. The caller checks the role.
func CanRegister(d Definition, registrar, overrideReason string) error {
	if d.IsRegistered {
		return ErrAlreadyRegistered
	}
	if strings.TrimSpace(registrar) == "" || registrar == "unknown" {
		return errors.New("registration must be attributable to an identity")
	}
	// INT-MON-006. A plan mapping decides what a subscriber is billed for, so the
	// author does not get to attest their own work. Enforced here and not only by
	// convention, because the alternative is one person doing both and nobody
	// noticing until a wrong plan reaches an invoice.
	if d.CreatedBy != "" && strings.EqualFold(strings.TrimSpace(d.CreatedBy), strings.TrimSpace(registrar)) &&
		strings.TrimSpace(overrideReason) == "" {
		return ErrSelfRegistration
	}
	if d.EntryCount == 0 {
		return ErrEmptyMapping
	}
	return nil
}
