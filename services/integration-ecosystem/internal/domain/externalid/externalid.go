// Package externalid implements §9: an external provider identifier is a
// reference, never a ZoikoNex primary identifier.
//
// The registry answers two questions and refuses a third. It answers "what does
// this partner's id mean here" and "what does this partner call our resource".
// It refuses to answer "which of these two canonical resources did they mean",
// because INT-MAP-004 makes that a hard conflict rather than a lookup.
package externalid

import (
	"context"
	"errors"
	"strings"
	"time"
)

// State is the lifecycle of a mapping.
type State string

const (
	// StateActive is the one state a lookup resolves.
	StateActive State = "ACTIVE"
	// StateSuperseded is a mapping replaced by a later one, kept for lineage.
	StateSuperseded State = "SUPERSEDED"
	// StateTombstoned is a mapping retired with its partner (INT-LCM-007). It is
	// not a delete: INT-LCM-008 keeps the evidence of what it once pointed at.
	StateTombstoned State = "TOMBSTONED"
)

var (
	// ErrConflict is INT-MAP-004: the same external id already resolves to a
	// different canonical resource in this active partner scope. It is never
	// resolved by overwriting.
	ErrConflict = errors.New("external identifier already maps to a different canonical resource in this partner scope (INT-MAP-004)")
	// ErrNotFound means no active mapping resolves the given reference.
	ErrNotFound = errors.New("no active mapping for this external identifier")
	// ErrIncomplete is returned for a mapping missing a field INT-MAP-003 requires.
	ErrIncomplete = errors.New("a mapping requires partner, external resource type, external id, canonical resource type and canonical id")
	// ErrNoLineage is INT-MAP-006: a mapping with no recorded provenance.
	ErrNoLineage = errors.New("a mapping requires a source reference and mapping version (INT-MAP-006)")
)

// Mapping is one external identifier bound to exactly one canonical resource.
type Mapping struct {
	MappingID string `json:"mapping_id"`
	TenantID  string `json:"-"`
	PartnerID string `json:"partner_id"`

	ExternalResourceType string `json:"external_resource_type"`
	ExternalID           string `json:"external_id"`

	// CanonicalResourceType is not restricted to the commercial chain.
	// INT-MAP-001 allows any tenant-owned resource: Order, Invoice, Payment,
	// Product, KYC Case, Settlement.
	CanonicalResourceType string `json:"canonical_resource_type"`
	CanonicalID           string `json:"canonical_id"`

	// Lineage — INT-MAP-006.
	ConnectionID    string `json:"connection_id,omitempty"`
	InterfaceID     string `json:"interface_id,omitempty"`
	SourceReference string `json:"source_reference,omitempty"`
	MappingVersion  string `json:"mapping_version,omitempty"`
	CorrelationID   string `json:"-"`

	State         State      `json:"state"`
	EffectiveFrom time.Time  `json:"effective_from"`
	EffectiveTo   *time.Time `json:"effective_to,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

// Repository persists the registry.
type Repository interface {
	// Register records a new active mapping. It returns ErrConflict when the
	// external id already resolves to a different canonical resource in the same
	// active partner scope, and returns the existing mapping unchanged when it
	// resolves to the same one — re-registering an identical mapping is what an
	// at-least-once feed does, and is not an error.
	Register(ctx context.Context, m Mapping) (*Mapping, error)
	// ResolveExternal answers "what does this partner id mean here".
	ResolveExternal(ctx context.Context, partnerID, externalResourceType, externalID string) (*Mapping, error)
	// ResolveCanonical answers "what does this partner call our resource".
	ResolveCanonical(ctx context.Context, canonicalResourceType, canonicalID string) ([]Mapping, error)
	// Tombstone retires a mapping (INT-LCM-007).
	Tombstone(ctx context.Context, mappingID, reason string) (*Mapping, error)
	// ListForPartner returns a partner's mappings, newest first.
	ListForPartner(ctx context.Context, partnerID string, limit int) ([]Mapping, error)
}

// Validate checks what INT-MAP-003 and INT-MAP-006 require of a mapping before
// it is registered.
//
// Lineage is mandatory rather than best-effort. A mapping whose provenance is
// unknown cannot be audited later, and the point of the registry is to make an
// external identifier explicable months afterwards.
func (m Mapping) Validate() error {
	blank := func(s string) bool { return strings.TrimSpace(s) == "" }

	if blank(m.PartnerID) || blank(m.ExternalResourceType) || blank(m.ExternalID) ||
		blank(m.CanonicalResourceType) || blank(m.CanonicalID) {
		return ErrIncomplete
	}
	if blank(m.SourceReference) || blank(m.MappingVersion) {
		return ErrNoLineage
	}
	return nil
}

// SameTargetAs reports whether two mappings resolve to the same canonical
// resource. This is what separates an idempotent re-registration from the
// INT-MAP-004 conflict.
func (m Mapping) SameTargetAs(other Mapping) bool {
	return m.CanonicalResourceType == other.CanonicalResourceType &&
		m.CanonicalID == other.CanonicalID
}
