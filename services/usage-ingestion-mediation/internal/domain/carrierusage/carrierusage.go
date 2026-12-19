// Package carrierusage holds what a carrier reports about a line's allowances:
// for each bucket, what it holds, what is used and what remains (MVNO-C
// business flows, section 6). Each read is kept as an immutable snapshot.
package carrierusage

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
)

var (
	ErrInvalidMSISDN = errors.New("msisdn must be a 10-digit US number (a leading 1 is accepted)")
	ErrInvalidICCID  = errors.New("iccid must be 18 to 22 digits")
	ErrNotFound      = errors.New("no usage has been recorded for this line")
)

// Quantity is an exact decimal amount in the carrier's unit.
type Quantity struct {
	Amount string `json:"amount"`
	Unit   string `json:"unit"`
}

// Bucket is one allowance in canonical terms (integration-ecosystem's
// provisioning.subscriber.usage).
type Bucket struct {
	Category          string     `json:"category"`
	Scope             string     `json:"scope"`
	Limit             Quantity   `json:"limit"`
	Used              Quantity   `json:"used"`
	Remaining         Quantity   `json:"remaining"`
	Blocked           bool       `json:"blocked"`
	AutoRenew         bool       `json:"auto_renew"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
	ProviderReference string     `json:"provider_reference,omitempty"`
}

// Reading is one answer from the carrier, through the provider gateway.
type Reading struct {
	Buckets         []Bucket
	ReadAt          time.Time
	Provider        string
	ContractVersion string
	InvocationID    string
}

// Snapshot is a stored reading for one line.
type Snapshot struct {
	SnapshotID      string    `json:"snapshot_id"`
	TenantID        string    `json:"-"`
	BrandID         string    `json:"brand_id,omitempty"`
	MSISDN          string    `json:"msisdn"`
	ICCIDLast4      string    `json:"iccid_last4"`
	Provider        string    `json:"provider"`
	ContractVersion string    `json:"contract_version,omitempty"`
	InvocationID    string    `json:"provider_invocation_id,omitempty"`
	ReadAt          time.Time `json:"read_at"`
	Buckets         []Bucket  `json:"buckets"`
	CreatedAt       time.Time `json:"created_at"`
	CreatedBy       string    `json:"created_by,omitempty"`
}

// Repository stores snapshots. They are appended, never changed.
type Repository interface {
	Create(ctx context.Context, s *Snapshot) error
	// Latest returns the newest snapshot of a line, or nil.
	Latest(ctx context.Context, tenantID, msisdn string) (*Snapshot, error)
}

// Gateway reads a line's usage from the carrier.
type Gateway interface {
	ReadUsage(ctx context.Context, msisdn, iccid string) (*Reading, error)
}

// NormalizeMSISDN reduces a US number to its 10 digits.
func NormalizeMSISDN(raw string) (string, error) {
	d, ok := digits(raw, " +-().")
	if len(d) == 11 && d[0] == '1' {
		d = d[1:]
	}
	if !ok || len(d) != 10 {
		return "", ErrInvalidMSISDN
	}
	return d, nil
}

// NormalizeICCID keeps the digits of an ICCID.
func NormalizeICCID(raw string) (string, error) {
	d, ok := digits(raw, " -")
	if !ok || len(d) < 18 || len(d) > 22 {
		return "", ErrInvalidICCID
	}
	return d, nil
}

func digits(raw, allowed string) (string, bool) {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case unicode.IsDigit(r):
			b.WriteRune(r)
		case strings.ContainsRune(allowed, r):
		default:
			return "", false
		}
	}
	return b.String(), true
}
