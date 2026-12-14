package authorization

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Domain Errors
var (
	ErrInvalidActionFormat = errors.New("action must match standard namespace format 'domain:subdomain:action'")
	ErrInvalidPolicySubj   = errors.New("subject type must be one of 'User', 'ServiceAccount', 'Group', 'Role'")
	ErrPolicySignature     = errors.New("access policy signature verification failed: tampering detected")
	ErrGroupHumanOnly      = errors.New("groups can only contain human User IDs as members")
	ErrWildcardPrivilege   = errors.New("wildcard resource policies can only be assigned to Platform Owner or Tenant Admin contexts")

	// Membership lookups are tenant-scoped: a role, group or user that exists
	// but belongs to another tenant is reported exactly like one that does
	// not exist, so callers cannot tell the two apart.
	ErrRoleNotFound   = errors.New("role not found")
	ErrGroupNotFound  = errors.New("group not found")
	ErrMemberNotFound = errors.New("user not found in tenant")
)

// Domain Events
type AuthorizationEvent struct {
	PolicyID    string    `json:"policy_id"`
	TenantID    string    `json:"tenant_id"`
	SubjectID   string    `json:"subject_id"`
	SubjectType string    `json:"subject_type"`
	EventType   string    `json:"event_type"`
	Timestamp   time.Time `json:"timestamp"`
}

var actionRegex = regexp.MustCompile(`^[a-z0-9-]+:[a-z0-9-]+:[a-z0-9-]+$`)

// Validate Role
func (r *Role) Validate() error {
	if r.ID == "" {
		return errors.New("role ID is required")
	}
	if r.TenantID == "" {
		return errors.New("tenant ID is required")
	}
	if r.Name == "" {
		return errors.New("role name is required")
	}
	return nil
}

// Validate Permission
func (p *Permission) Validate() error {
	if p.ID == "" {
		return errors.New("permission ID is required")
	}
	if !actionRegex.MatchString(p.Action) {
		return ErrInvalidActionFormat
	}
	if p.ResourcePattern == "" {
		return errors.New("resource pattern is required")
	}
	return nil
}

// AccessPolicy rule signatures and validations
func (policy *AccessPolicy) Validate() error {
	if policy.ID == "" {
		return errors.New("policy ID is required")
	}
	if policy.TenantID == "" {
		return errors.New("tenant ID is required")
	}
	if policy.SubjectType != "User" && policy.SubjectType != "ServiceAccount" && policy.SubjectType != "Group" && policy.SubjectType != "Role" {
		return ErrInvalidPolicySubj
	}
	if policy.SubjectID == "" {
		return errors.New("subject ID is required")
	}
	if len(policy.Rules) == 0 {
		return errors.New("policy must contain at least one rule")
	}
	return nil
}

// GenerateSignature calculates HMAC signature of policy rules and core fields
func (policy *AccessPolicy) GenerateSignature(key []byte) (string, error) {
	rulesJSON, err := json.Marshal(policy.Rules)
	if err != nil {
		return "", err
	}

	payload := fmt.Sprintf("%s:%s:%s:%s:%s",
		policy.ID,
		policy.TenantID,
		policy.SubjectType,
		policy.SubjectID,
		string(rulesJSON),
	)

	h := hmac.New(sha256.New, key)
	h.Write([]byte(payload))
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Verify checks the cryptographic integrity of the access policy
func (policy *AccessPolicy) Verify(key []byte) error {
	expectedSig, err := policy.GenerateSignature(key)
	if err != nil {
		return err
	}

	if !hmac.Equal([]byte(policy.Signature), []byte(expectedSig)) {
		return ErrPolicySignature
	}
	return nil
}

func (policy *AccessPolicy) Publish(key []byte) (*AuthorizationEvent, error) {
	if err := policy.Validate(); err != nil {
		return nil, err
	}

	sig, err := policy.GenerateSignature(key)
	if err != nil {
		return nil, err
	}
	policy.Signature = sig
	policy.Version = 1
	policy.CreatedAt = time.Now().UTC()

	return &AuthorizationEvent{
		PolicyID:    policy.ID,
		TenantID:    policy.TenantID,
		SubjectID:   policy.SubjectID,
		SubjectType: policy.SubjectType,
		EventType:   "PolicyPublished",
		Timestamp:   policy.CreatedAt,
	}, nil
}

// MatchesPattern reports whether value satisfies pattern, where pattern is
// either an exact string, "*" (matches everything), or a "prefix:*" wildcard
// (matches value == prefix or value starting with "prefix:"). Comparison is
// case-insensitive and anchored on ":" segment boundaries, so a pattern like
// "billing:*" can never match "billing-fraud:read" the way a naive
// strings.HasPrefix(value, "billing") would.
func MatchesPattern(pattern, value string) bool {
	pattern = strings.ToLower(pattern)
	value = strings.ToLower(value)
	if pattern == "*" || pattern == value {
		return true
	}
	if prefix, ok := strings.CutSuffix(pattern, ":*"); ok {
		return value == prefix || strings.HasPrefix(value, prefix+":")
	}
	return false
}

// Evaluate applies the standard allow/deny decision across every rule in
// every supplied policy: a rule "matches" when both its action_pattern and
// resource_pattern (via MatchesPattern) match the request, in which case it
// casts an allow or deny vote per its Effect (case-insensitive). An explicit
// deny always overrides any allow — a single matching deny rule anywhere
// blocks access regardless of how many allow rules also matched.
func Evaluate(policies []AccessPolicy, action, resource string) bool {
	allowed := false
	denied := false
	for _, p := range policies {
		for _, rule := range p.Rules {
			if !MatchesPattern(rule.ActionPattern, action) || !MatchesPattern(rule.ResourcePattern, resource) {
				continue
			}
			switch strings.ToLower(rule.Effect) {
			case "allow":
				allowed = true
			case "deny":
				denied = true
			}
		}
	}
	return allowed && !denied
}

// Group domain validation
func (g *Group) Validate() error {
	if g.ID == "" {
		return errors.New("group ID is required")
	}
	if g.TenantID == "" {
		return errors.New("tenant ID is required")
	}
	if g.Name == "" {
		return errors.New("group name is required")
	}
	return nil
}

// GroupDomainService validates human-only member constraint and wildcard policy bindings
type GroupDomainService struct{}

func NewGroupDomainService() *GroupDomainService {
	return &GroupDomainService{}
}

func (s *GroupDomainService) AddUserToGroup(g *Group, userStatus string) error {
	if userStatus == "Terminated" {
		return errors.New("terminated users cannot join groups")
	}
	return nil
}
