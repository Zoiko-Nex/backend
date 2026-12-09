// Package capability is the Partner Capability Matrix: the allow-list of
// operations each connector exposes.
//
// The design rule that matters here: a caller names an OPERATION, never a URL
// and never an HTTP verb. Everything needed to build the real provider request
// lives in this table, registered ahead of time by an operator. Without a
// matching row there is nothing to invoke, which is what keeps the invocation
// endpoint from degrading into a credentialled open proxy (SSRF) or a way to
// reach provider paths nobody reviewed.
package capability

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	ErrOperationNameRequired = errors.New("operation_name is required")
	ErrInvalidHTTPMethod     = errors.New("http_method must be one of GET, POST, PUT, PATCH, DELETE")
	ErrInvalidPathTemplate   = errors.New("path_template must start with '/' and must not contain '..', '//' or a scheme")
	ErrUnknownPlaceholder    = errors.New("path_template placeholder has no matching path parameter")
	ErrInvalidPathParam      = errors.New("path parameter contains characters that are not allowed in a URL path segment")
	ErrNotCertified          = errors.New("operation is not certified for production invocation")
	ErrOperationRevoked      = errors.New("operation certification has been revoked")
	ErrInvalidDeadline       = errors.New("completion_deadline_seconds must be a positive number of seconds, or null to clear it")
)

// Certification states. v2.2 §11 requires a sandbox gate before an integration
// reaches production; CertifiedStatus is the only state that satisfies it.
const (
	CertUncertified   = "UNCERTIFIED"
	CertSandboxPassed = "SANDBOX_PASSED"
	CertCertified     = "CERTIFIED"
	CertRevoked       = "REVOKED"
)

var validMethods = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true,
}

// placeholderRe matches {name} segments in a path template.
var placeholderRe = regexp.MustCompile(`\{([a-zA-Z0-9_]+)\}`)

// pathParamRe is what a substituted value may contain. Deliberately strict:
// no slashes (would let a caller climb to a different provider path), no dots
// pairs, no percent signs (double-encoding tricks), no query or fragment
// characters.
var pathParamRe = regexp.MustCompile(`^[a-zA-Z0-9._~\-]{1,128}$`)

// Operation is one callable provider capability.
type Operation struct {
	OperationID   string            `json:"operation_id"`
	ConnectorID   string            `json:"connector_id"`
	TenantID      string            `json:"tenant_id"`
	OperationName string            `json:"operation_name"`
	HTTPMethod    string            `json:"http_method"`
	PathTemplate  string            `json:"path_template"`
	StaticHeaders map[string]string `json:"static_headers,omitempty"`
	TimeoutMs     int               `json:"timeout_ms,omitempty"`
	IsRetryable   bool              `json:"is_retryable"`
	// CompletionDeadlineSeconds is how long a PENDING invocation of this
	// operation (accepted, outcome to follow by callback) may stay incomplete
	// before reconciliation reports it. The provider's figure, recorded by an
	// operator; nil means the provider has not stated one, and nothing is
	// reported — a guessed deadline would either page on every slow port or
	// miss every lost activation.
	CompletionDeadlineSeconds *int       `json:"completion_deadline_seconds,omitempty"`
	CertificationStatus       string     `json:"certification_status"`
	CertifiedAt               *time.Time `json:"certified_at,omitempty"`
	CertifiedBy               string     `json:"certified_by,omitempty"`
	Description               string     `json:"description,omitempty"`
	CorrelationID             string     `json:"correlation_id,omitempty"`
	CreatedAt                 time.Time  `json:"created_at"`
	UpdatedAt                 time.Time  `json:"updated_at"`
	Version                   int        `json:"version"`
}

// Validate enforces the structural invariants before persistence.
func (o *Operation) Validate() error {
	if strings.TrimSpace(o.OperationName) == "" {
		return ErrOperationNameRequired
	}
	o.HTTPMethod = strings.ToUpper(strings.TrimSpace(o.HTTPMethod))
	if !validMethods[o.HTTPMethod] {
		return ErrInvalidHTTPMethod
	}
	if err := ValidatePathTemplate(o.PathTemplate); err != nil {
		return err
	}
	// Reject any attempt to smuggle credentials in as a static header: the whole
	// point of the vault path on the connector is that secrets are resolved at
	// call time, not stored in a row an operator can read.
	for k := range o.StaticHeaders {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "authorization", "proxy-authorization", "cookie":
			return fmt.Errorf("static header %q is not allowed — credentials are resolved from the connector vault path", k)
		}
	}
	return nil
}

// SetCompletionDeadline records or clears (nil) the completion deadline.
func (o *Operation) SetCompletionDeadline(seconds *int) error {
	if seconds != nil && *seconds <= 0 {
		return ErrInvalidDeadline
	}
	o.CompletionDeadlineSeconds = seconds
	o.UpdatedAt = time.Now().UTC()
	return nil
}

// ValidatePathTemplate rejects anything that could redirect the call away from
// the connector's registered base_url.
func ValidatePathTemplate(tpl string) error {
	if tpl == "" || !strings.HasPrefix(tpl, "/") {
		return ErrInvalidPathTemplate
	}
	// "//host" is protocol-relative and would change the target host once joined.
	if strings.HasPrefix(tpl, "//") {
		return ErrInvalidPathTemplate
	}
	if strings.Contains(tpl, "..") || strings.Contains(tpl, "://") {
		return ErrInvalidPathTemplate
	}
	// A backslash is normalised to a forward slash by some servers and proxies,
	// so it is another way to spell "//".
	if strings.ContainsAny(tpl, "\\") {
		return ErrInvalidPathTemplate
	}
	return nil
}

// IsInvocable reports whether this operation may be called against production
// credentials. SANDBOX_PASSED is intentionally not enough — v2.2 §11.1 puts
// production readiness approval after sandbox signoff.
func (o *Operation) IsInvocable(requireCertification bool) error {
	if o.CertificationStatus == CertRevoked {
		return ErrOperationRevoked
	}
	if requireCertification && o.CertificationStatus != CertCertified {
		return ErrNotCertified
	}
	return nil
}

// Certify advances the certification state. Transitions are one-way apart from
// revocation, which may happen from any state.
func (o *Operation) Certify(status, actor string) error {
	switch status {
	case CertSandboxPassed:
		if o.CertificationStatus != CertUncertified && o.CertificationStatus != CertSandboxPassed {
			return fmt.Errorf("cannot move from %s to %s", o.CertificationStatus, status)
		}
	case CertCertified:
		if o.CertificationStatus != CertSandboxPassed {
			return fmt.Errorf("cannot certify from %s — sandbox signoff is required first (v2.2 §11.1)", o.CertificationStatus)
		}
	case CertRevoked:
		// Always permitted: revocation is a safety valve.
	default:
		return fmt.Errorf("unknown certification status %q", status)
	}

	o.CertificationStatus = status
	o.CertifiedBy = actor
	now := time.Now().UTC()
	o.UpdatedAt = now
	if status == CertCertified {
		o.CertifiedAt = &now
	}
	return nil
}

// ResolvePath substitutes {placeholders} in the template from params and returns
// the path to append to the connector base URL. Every placeholder must be
// supplied, and every supplied value must be a safe single path segment.
func (o *Operation) ResolvePath(params map[string]string) (string, error) {
	var badParam error
	resolved := placeholderRe.ReplaceAllStringFunc(o.PathTemplate, func(match string) string {
		name := match[1 : len(match)-1]
		val, ok := params[name]
		if !ok {
			if badParam == nil {
				badParam = fmt.Errorf("%w: %s", ErrUnknownPlaceholder, name)
			}
			return match
		}
		if !pathParamRe.MatchString(val) {
			if badParam == nil {
				badParam = fmt.Errorf("%w: %s", ErrInvalidPathParam, name)
			}
			return match
		}
		return url.PathEscape(val)
	})
	if badParam != nil {
		return "", badParam
	}
	// Re-check after substitution: a validated template plus validated params
	// cannot produce a traversal, but assert it rather than assume it.
	if err := ValidatePathTemplate(resolved); err != nil {
		return "", err
	}
	return resolved, nil
}
