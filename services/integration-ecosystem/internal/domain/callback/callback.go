// Package callback receives a provider's asynchronous notifications
// (ZN-INT-IDD-001 §7, Appendix A).
//
// MVNOC Nexus signs nothing, sends no auth header and puts no event id on its
// notifications. So an endpoint is addressed by a URL embedding a random secret
// (only its hash is stored), its source addresses are an allowlist held as data,
// and redeliveries are recognised by a digest of the body.
package callback

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/netip"
	"strings"
	"time"
)

var (
	ErrEndpointNotFound = errors.New("callback endpoint not found or inactive")
	ErrBadToken         = errors.New("callback token does not match")
	ErrSourceNotAllowed = errors.New("callback source address is not on the endpoint's allowlist")
	ErrInvalidCIDR      = errors.New("allowed_source_cidrs must be valid CIDR blocks")
	// ErrNeverApprove guards the fallback answer: a port-out we could not
	// validate is never answered 7A (MDN_OK).
	ErrNeverApprove       = errors.New("port_out_unavailable_code cannot be 7A: an unvalidated port-out is never approved")
	ErrUnknownPortOutCode = errors.New("port_out_unavailable_code is not a port-out response code the provider lists")
	ErrRedeliveryWindow   = errors.New("redelivery_window_seconds must be between 1 and 604800")
	// ErrEndpointExists refuses an accidental rotation: creating an endpoint
	// while one is active retires the URL the provider holds.
	ErrEndpointExists = errors.New("the connector already has an active callback endpoint; pass rotate to replace it")
)

// PortOutApproved is the port-out validation answer that releases a number.
const PortOutApproved = "7A"

// Safe defaults for a new endpoint. Both are editable per endpoint.
const (
	// DefaultPortOutUnavailableCode is "system outages": a delay — the gaining
	// carrier retries — rather than a refusal or an approval.
	DefaultPortOutUnavailableCode = "6H"
	// DefaultRedeliveryWindow bounds how long an identical notification without
	// a transaction or batch id counts as a redelivery.
	DefaultRedeliveryWindow = 15 * time.Minute
	maxRedeliveryWindow     = 7 * 24 * time.Hour
)

// Endpoint is one connector's callback endpoint.
type Endpoint struct {
	CallbackEndpointID     string        `json:"callback_endpoint_id"`
	TenantID               string        `json:"-"`
	ConnectorID            string        `json:"connector_id"`
	AllowedSourceCIDRs     []string      `json:"allowed_source_cidrs"`
	EnforceSourceAllowlist bool          `json:"enforce_source_allowlist"`
	PortOutUnavailableCode string        `json:"port_out_unavailable_code"`
	RedeliveryWindow       time.Duration `json:"-"`
	CreatedAt              time.Time     `json:"created_at"`
	CreatedBy              string        `json:"created_by"`
	UpdatedAt              time.Time     `json:"updated_at"`
	tokenHash              string
}

// WithTokenHash sets the stored hash (repository use).
func (e *Endpoint) WithTokenHash(h string) { e.tokenHash = h }

// TokenHash returns the stored hash (repository use).
func (e Endpoint) TokenHash() string { return e.tokenHash }

// Settings are the operator-editable parts of an endpoint.
type Settings struct {
	AllowedSourceCIDRs     []string
	EnforceSourceAllowlist bool
	PortOutUnavailableCode string
	RedeliveryWindow       time.Duration
}

// DefaultSettings are a new endpoint's settings: every source refused until
// the provider's addresses are listed.
func DefaultSettings() Settings {
	return Settings{EnforceSourceAllowlist: true, PortOutUnavailableCode: DefaultPortOutUnavailableCode,
		RedeliveryWindow: DefaultRedeliveryWindow}
}

// Settings returns the endpoint's current settings.
func (e Endpoint) Settings() Settings {
	return Settings{AllowedSourceCIDRs: e.AllowedSourceCIDRs, EnforceSourceAllowlist: e.EnforceSourceAllowlist,
		PortOutUnavailableCode: e.PortOutUnavailableCode, RedeliveryWindow: e.RedeliveryWindow}
}

// SettingsPatch changes some settings; a nil field keeps the current value, so
// a client that does not send a field cannot reset it by omission.
type SettingsPatch struct {
	AllowedSourceCIDRs     *[]string
	EnforceSourceAllowlist *bool
	PortOutUnavailableCode *string
	RedeliveryWindow       *time.Duration
}

// Apply returns base with the patch applied.
func (p SettingsPatch) Apply(base Settings) Settings {
	if p.AllowedSourceCIDRs != nil {
		base.AllowedSourceCIDRs = *p.AllowedSourceCIDRs
	}
	if p.EnforceSourceAllowlist != nil {
		base.EnforceSourceAllowlist = *p.EnforceSourceAllowlist
	}
	if p.PortOutUnavailableCode != nil {
		base.PortOutUnavailableCode = *p.PortOutUnavailableCode
	}
	if p.RedeliveryWindow != nil {
		base.RedeliveryWindow = *p.RedeliveryWindow
	}
	return base
}

// Validate normalises and checks endpoint settings. validCode is the
// provider's list of port-out response codes.
func (s *Settings) Validate(validCode func(string) bool) error {
	s.PortOutUnavailableCode = strings.ToUpper(strings.TrimSpace(s.PortOutUnavailableCode))
	if s.PortOutUnavailableCode == PortOutApproved {
		return ErrNeverApprove
	}
	if validCode == nil || !validCode(s.PortOutUnavailableCode) {
		return ErrUnknownPortOutCode
	}
	if s.RedeliveryWindow < time.Second || s.RedeliveryWindow > maxRedeliveryWindow {
		return ErrRedeliveryWindow
	}
	out := make([]string, 0, len(s.AllowedSourceCIDRs))
	for _, c := range s.AllowedSourceCIDRs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if !strings.Contains(c, "/") {
			if addr, err := netip.ParseAddr(c); err == nil {
				c = netip.PrefixFrom(addr, addr.BitLen()).String()
			}
		}
		p, err := netip.ParsePrefix(c)
		if err != nil {
			return ErrInvalidCIDR
		}
		out = append(out, p.Masked().String())
	}
	s.AllowedSourceCIDRs = out
	return nil
}

// NewToken returns a fresh URL secret and its hash.
func NewToken() (token, hash string, err error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(b[:])
	return token, HashToken(token), nil
}

// HashToken is how a token is stored and compared.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Authenticate checks a presented token and source address against the
// endpoint. The token comparison is constant-time.
func (e Endpoint) Authenticate(token string, source netip.Addr) error {
	if subtle.ConstantTimeCompare([]byte(HashToken(token)), []byte(e.tokenHash)) != 1 {
		return ErrBadToken
	}
	if !e.EnforceSourceAllowlist {
		return nil
	}
	for _, c := range e.AllowedSourceCIDRs {
		if p, err := netip.ParsePrefix(c); err == nil && p.Contains(source.Unmap()) {
			return nil
		}
	}
	return ErrSourceNotAllowed
}

// Status is what became of a received notification.
const (
	StatusApplied   = "APPLIED"   // completed the invocation it answers
	StatusUnmatched = "UNMATCHED" // no invocation with its transaction id, yet; one written later picks it up
	// StatusSuperseded matched an invocation that already had a final outcome.
	StatusSuperseded  = "SUPERSEDED"
	StatusRecorded    = "RECORDED"     // informational; nothing to match
	StatusUnknownType = "UNKNOWN_TYPE" // a requestType this integration does not know
	StatusAnswered    = "ANSWERED"     // a synchronous request (port-out validation) we answered
)

// Received is one stored notification.
type Received struct {
	CallbackID            string    `json:"callback_id"`
	TenantID              string    `json:"-"`
	ConnectorID           string    `json:"connector_id"`
	CallbackEndpointID    string    `json:"-"`
	RequestType           string    `json:"request_type"`
	ProviderTransactionID string    `json:"provider_transaction_id,omitempty"`
	BatchID               string    `json:"batch_id,omitempty"`
	PayloadDigest         string    `json:"-"`
	PayloadJSON           []byte    `json:"-"`
	ResultCode            string    `json:"result_code,omitempty"`
	ResultClass           string    `json:"result_class,omitempty"`
	Outcome               string    `json:"outcome,omitempty"`
	OutcomeFinal          bool      `json:"outcome_final"`
	MatchedInvocationID   string    `json:"matched_invocation_id,omitempty"`
	Status                string    `json:"status"`
	AnsweredCode          string    `json:"answered_code,omitempty"`
	SourceIP              string    `json:"-"`
	ReceivedAt            time.Time `json:"received_at"`
	DeliveryCount         int       `json:"delivery_count"`
	BrandID               string    `json:"-"`
	DataResidencyRegion   string    `json:"-"`
}

// Dedup says when a delivery is a redelivery of one already stored.
type Dedup struct {
	// Never stores every delivery.
	Never bool
	// Within is how far back an identical body counts; zero means ever.
	Within time.Duration
}

// DedupFor is the redelivery rule for a notification. One that answers a
// request of ours (transaction or batch id) is the same notification whenever
// it arrives again. One that does not — a device swapped back, a second "YES"
// to the same short code — can legitimately repeat byte for byte, so it is a
// redelivery only within the endpoint's window. A synchronous request
// (port-out validation) is never one: each was asked and answered.
func DedupFor(r *Received, synchronous bool, window time.Duration) Dedup {
	switch {
	case synchronous:
		return Dedup{Never: true}
	case r.ProviderTransactionID != "" || r.BatchID != "":
		return Dedup{}
	default:
		return Dedup{Within: window}
	}
}

// Digest is the de-duplication key for a notification body.
func Digest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// Completion is what a notification says about the invocation it answers.
type Completion struct {
	ConnectorID           string
	ProviderTransactionID string
	Outcome               string
	ResultCode            string
	// Final is false for a hold the same request can still move on from.
	Final      bool
	CallbackID string
}

// Completed is what Complete found.
type Completed struct {
	// InvocationID is the invocation with the transaction id; "" if none.
	InvocationID string
	// Applied is false when that invocation already had a final outcome.
	Applied bool
}

// RefusalSourceNotAllowed is the one refusal that is recorded: the sender
// presented the endpoint's secret from an address not on its allowlist.
const RefusalSourceNotAllowed = "SOURCE_NOT_ALLOWED"

// Refusal is one source address refused at an endpoint, counted.
type Refusal struct {
	RefusalID          string    `json:"refusal_id"`
	ConnectorID        string    `json:"connector_id"`
	CallbackEndpointID string    `json:"callback_endpoint_id"`
	SourceAddress      string    `json:"source_address"`
	Reason             string    `json:"reason"`
	Count              int64     `json:"refusal_count"`
	FirstSeenAt        time.Time `json:"first_seen_at"`
	LastSeenAt         time.Time `json:"last_seen_at"`
}

// Repository stores endpoints and notifications.
type Repository interface {
	// EndpointByID loads an active endpoint without tenant context: the caller is
	// the provider, and the endpoint is what establishes the tenant.
	EndpointByID(ctx context.Context, endpointID string) (*Endpoint, error)
	// CreateEndpoint creates the connector's endpoint; with rotate it retires
	// the active one, without it an active one is ErrEndpointExists.
	CreateEndpoint(ctx context.Context, connectorID, actor, tokenHash string, s Settings, rotate bool) (*Endpoint, error)
	UpdateEndpoint(ctx context.Context, connectorID, endpointID, actor string, s Settings) (*Endpoint, error)
	ActiveEndpoint(ctx context.Context, connectorID string) (*Endpoint, error)
	// Record stores a notification, unless the rule says it is a redelivery of
	// one already stored: then that one's delivery count is raised and it is
	// returned. Must run in a transaction.
	Record(ctx context.Context, r *Received, d Dedup) (redelivered *Received, err error)
	// LockTransaction serialises everything that matches notifications to the
	// invocation with this transaction id, until the transaction ends.
	LockTransaction(ctx context.Context, connectorID, providerTransactionID string) error
	// Complete records a notification's outcome on the invocation that sent the
	// transaction id, unless that invocation already has a final outcome.
	Complete(ctx context.Context, c Completion) (Completed, error)
	// Unmatched lists the notifications still waiting for the invocation with
	// this transaction id, oldest first.
	Unmatched(ctx context.Context, connectorID, providerTransactionID string) ([]Received, error)
	// Resolve records what became of a stored notification.
	Resolve(ctx context.Context, callbackID, status, matchedInvocationID string) error
	ListReceived(ctx context.Context, connectorID string, limit int) ([]Received, error)
	// RecordRefusal counts one refused delivery against the endpoint and source
	// address. It runs without tenant context: the endpoint establishes it.
	RecordRefusal(ctx context.Context, ep Endpoint, sourceAddress, reason string) error
	// ListRefusals lists the connector's refused sources, most recent first.
	ListRefusals(ctx context.Context, connectorID string) ([]Refusal, error)
}

// PortOutRequest is a port-out validation as the validator sees it. The PIN
// travels no further than the validator.
type PortOutRequest struct {
	TenantID      string
	ConnectorID   string
	MSISDN        string
	ICCID         string
	Name          string
	AccountNumber string
	Password      string
	ZIP           string
}

// PortOutValidator decides a port-out validation. It belongs to the domain that
// holds customer accounts; integration-ecosystem only carries the question and
// the answer. It returns a response code (7A to release the number).
type PortOutValidator interface {
	ValidatePortOut(ctx context.Context, req PortOutRequest) (code string, err error)
}
