package onboarding

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// ED-2026-08 §16 gate 10 requires a negative test proving a maker cannot
// self-approve. These are those tests.

func TestAssertChecker_MakerCannotCheck(t *testing.T) {
	act := &Activation{MakerIdentity: "engineer@zoiko.com"}

	if err := act.AssertChecker("engineer@zoiko.com"); !errors.Is(err, ErrMakerCannotCheck) {
		t.Fatalf("the maker was allowed to check its own activation: %v", err)
	}
	// Identities arrive from JWT claims, where casing is not guaranteed stable, so
	// a case difference must not defeat the control.
	if err := act.AssertChecker("Engineer@Zoiko.com"); !errors.Is(err, ErrMakerCannotCheck) {
		t.Fatalf("a case variation defeated the maker/checker rule: %v", err)
	}
	if err := act.AssertChecker("release@zoiko.com"); err != nil {
		t.Fatalf("a different identity should be permitted to check: %v", err)
	}
	// An empty identity is not a valid checker.
	if err := act.AssertChecker(""); !errors.Is(err, ErrMakerCannotCheck) {
		t.Fatal("an empty checker identity was accepted")
	}
}

// A single person moving a connection through approval and then activation is the
// same self-approval the control exists to prevent.
func TestAssertChecker_ApproverCannotAlsoCheck(t *testing.T) {
	act := &Activation{
		MakerIdentity: "engineer@zoiko.com",
		Approvals: []Approval{
			{ApprovalRole: ApprovalSecurity, ApproverIdentity: "sec@zoiko.com", Decision: "APPROVED"},
		},
	}
	if err := act.AssertChecker("sec@zoiko.com"); !errors.Is(err, ErrMakerCannotCheck) {
		t.Fatalf("an approver was allowed to also be the checker: %v", err)
	}
	if err := act.AssertChecker("release@zoiko.com"); err != nil {
		t.Fatalf("an uninvolved checker should be permitted: %v", err)
	}
}

// §10 stage 2: qualification is mandatory before activation.
func TestCanActivate_RequiresQualification(t *testing.T) {
	act := &Activation{
		State:               ActDraft,
		QualificationStatus: QualPending,
	}
	if err := act.CanActivate(nil); !errors.Is(err, ErrQualificationNeeded) {
		t.Fatalf("expected ErrQualificationNeeded, got %v", err)
	}

	act.QualificationStatus = QualFailed
	if err := act.CanActivate(nil); !errors.Is(err, ErrQualificationNeeded) {
		t.Fatalf("a FAILED qualification must block activation, got %v", err)
	}

	act.QualificationStatus = QualPassed
	if err := act.CanActivate(nil); err != nil {
		t.Fatalf("expected activation to be permitted with no required approvals: %v", err)
	}
}

func TestCanActivate_RequiresEveryMandatoryApproval(t *testing.T) {
	act := &Activation{
		State:               ActQualified,
		QualificationStatus: QualPassed,
		Approvals: []Approval{
			{ApprovalRole: ApprovalOperational, ApproverIdentity: "sre@zoiko.com", Decision: "APPROVED"},
		},
	}
	required := []string{ApprovalOperational, ApprovalBusiness, ApprovalFinance}

	err := act.CanActivate(required)
	if !errors.Is(err, ErrApprovalsIncomplete) {
		t.Fatalf("expected ErrApprovalsIncomplete, got %v", err)
	}
	// The message names what is outstanding, so a UI can show it.
	if !strings.Contains(err.Error(), ApprovalBusiness) || !strings.Contains(err.Error(), ApprovalFinance) {
		t.Errorf("the error should name the missing approvers, got: %v", err)
	}

	act.Approvals = append(act.Approvals,
		Approval{ApprovalRole: ApprovalBusiness, ApproverIdentity: "po@zoiko.com", Decision: "APPROVED"},
		Approval{ApprovalRole: ApprovalFinance, ApproverIdentity: "fin@zoiko.com", Decision: "APPROVED"})
	if err := act.CanActivate(required); err != nil {
		t.Fatalf("expected activation once every approval is present: %v", err)
	}
}

// One rejection blocks activation even if every other role approved.
func TestCanActivate_AnyRejectionBlocks(t *testing.T) {
	act := &Activation{
		State:               ActQualified,
		QualificationStatus: QualPassed,
		Approvals: []Approval{
			{ApprovalRole: ApprovalOperational, ApproverIdentity: "sre@zoiko.com", Decision: "APPROVED"},
			{ApprovalRole: ApprovalBusiness, ApproverIdentity: "po@zoiko.com", Decision: "APPROVED"},
			{ApprovalRole: ApprovalLegal, ApproverIdentity: "legal@zoiko.com", Decision: "REJECTED", Note: "funds flow unclassified"},
		},
	}
	err := act.CanActivate([]string{ApprovalOperational, ApprovalBusiness})
	if !errors.Is(err, ErrApprovalsIncomplete) {
		t.Fatalf("a rejection by any role must block activation, got %v", err)
	}
	if !strings.Contains(err.Error(), "funds flow unclassified") {
		t.Errorf("the rejection reason should surface, got: %v", err)
	}
}

func TestCanActivate_RefusesAlreadyActioned(t *testing.T) {
	for _, state := range []string{ActActivated, ActRejected, ActWithdrawn} {
		act := &Activation{State: state, QualificationStatus: QualPassed}
		if err := act.CanActivate(nil); !errors.Is(err, ErrAlreadyActivated) {
			t.Errorf("state %s: expected ErrAlreadyActivated, got %v", state, err)
		}
	}
}

// §10 stage 5 approvers are conditional, and the conditions are computed from the
// §4.1 topology rather than configured — so a connection cannot be onboarded past
// a domain approver by leaving a checkbox unticked.
func TestRequiredApprovals_ConditionalDomainApprovers(t *testing.T) {
	contains := func(list []string, want string) bool {
		for _, v := range list {
			if v == want {
				return true
			}
		}
		return false
	}

	t.Run("analytics needs only the always-required pair plus privacy", func(t *testing.T) {
		got := RequiredApprovals("ANALYTICS", "ZOIKO_MANAGED", "no funds", "N-A", true)
		for _, role := range []string{ApprovalOperational, ApprovalBusiness, ApprovalPrivacy} {
			if !contains(got, role) {
				t.Errorf("expected %s to be required, got %v", role, got)
			}
		}
	})

	t.Run("payment gateway pulls in security, compliance, legal and finance", func(t *testing.T) {
		got := RequiredApprovals("PAYMENT_GATEWAY", "TENANT_MANAGED", "direct-to-tenant", "N-A", false)
		for _, role := range []string{
			ApprovalOperational, ApprovalBusiness,
			ApprovalSecurity, ApprovalCompliance, ApprovalLegal, ApprovalFinance,
		} {
			if !contains(got, role) {
				t.Errorf("expected %s to be required for a payment connector, got %v", role, got)
			}
		}
	})

	t.Run("KYC vendor pulls in privacy", func(t *testing.T) {
		got := RequiredApprovals("KYC_VENDOR", "PROVIDER_SUBACCOUNT", "no funds", "N-A", false)
		if !contains(got, ApprovalPrivacy) {
			t.Errorf("KYC must require Privacy, got %v", got)
		}
		if !contains(got, ApprovalCompliance) {
			t.Errorf("KYC must require Compliance, got %v", got)
		}
	})

	t.Run("ZOIKO_MANAGED resale pulls in finance and legal", func(t *testing.T) {
		// §4.3: Zoiko contracting and reselling requires a principal-agent
		// determination before production enablement.
		got := RequiredApprovals("TAX_PROVIDER", "ZOIKO_MANAGED", "no funds", "GROSS", false)
		if !contains(got, ApprovalFinance) {
			t.Errorf("ZOIKO_MANAGED must require Finance, got %v", got)
		}
		if !contains(got, ApprovalLegal) {
			t.Errorf("ZOIKO_MANAGED must require Legal, got %v", got)
		}
	})

	t.Run("UNDER_REVIEW presentation always pulls in finance", func(t *testing.T) {
		got := RequiredApprovals("TAX_PROVIDER", "TENANT_MANAGED", "no funds", "UNDER_REVIEW", false)
		if !contains(got, ApprovalFinance) {
			t.Errorf("UNDER_REVIEW is fail-closed and must require Finance, got %v", got)
		}
	})

	t.Run("a funds-flow topology alone pulls in the regulated set", func(t *testing.T) {
		// Not a payment connector type, but money moves — the regulated approvers
		// must still be required, or a funds flow could slip through on a
		// mislabelled connector type.
		got := RequiredApprovals("ERP", "TENANT_MANAGED", "provider-subaccount settlement", "N-A", false)
		for _, role := range []string{ApprovalSecurity, ApprovalCompliance, ApprovalLegal, ApprovalFinance} {
			if !contains(got, role) {
				t.Errorf("a funds-flow connection must require %s, got %v", role, got)
			}
		}
	})

	t.Run("no duplicates", func(t *testing.T) {
		got := RequiredApprovals("PAYMENT_GATEWAY", "ZOIKO_MANAGED", "direct-to-tenant", "UNDER_REVIEW", true)
		seen := map[string]bool{}
		for _, role := range got {
			if seen[role] {
				t.Errorf("role %s appears twice in %v", role, got)
			}
			seen[role] = true
		}
	})
}

func TestValidateEnvironment(t *testing.T) {
	// Defaulting to PRODUCTION is the safe direction: a caller who omits it gets
	// the stricter path, not the sandbox.
	if env, err := ValidateEnvironment(""); err != nil || env != EnvProduction {
		t.Errorf("empty should default to PRODUCTION, got %q / %v", env, err)
	}
	if env, err := ValidateEnvironment("sandbox"); err != nil || env != EnvSandbox {
		t.Errorf("lowercase sandbox should normalise, got %q / %v", env, err)
	}
	if _, err := ValidateEnvironment("staging"); !errors.Is(err, ErrInvalidEnvironment) {
		t.Errorf("expected ErrInvalidEnvironment, got %v", err)
	}
}

func TestValidateApprovalRole(t *testing.T) {
	for _, role := range []string{
		ApprovalOperational, ApprovalBusiness, ApprovalSecurity,
		ApprovalPrivacy, ApprovalFinance, ApprovalLegal, ApprovalCompliance,
	} {
		if err := ValidateApprovalRole(role); err != nil {
			t.Errorf("role %s should be valid: %v", role, err)
		}
	}
	if err := ValidateApprovalRole("CEO"); !errors.Is(err, ErrInvalidApprovalRole) {
		t.Errorf("expected ErrInvalidApprovalRole, got %v", err)
	}
}

// §4.4: only metadata is ever exposed. The full digest is a stable identifier for
// the secret, so even that is truncated on the way out.
func TestPublicFingerprint_IsTruncated(t *testing.T) {
	c := &Credential{Fingerprint: strings.Repeat("a", 64)}
	got := c.PublicFingerprint()
	if len(got) != 16 {
		t.Fatalf("expected a 16-char public fingerprint, got %d", len(got))
	}
	if got == c.Fingerprint {
		t.Fatal("the full digest was returned")
	}

	short := &Credential{Fingerprint: "abc"}
	if short.PublicFingerprint() != "abc" {
		t.Error("a short fingerprint should pass through unchanged")
	}
}

func TestCredential_CompromiseIsDistinctFromRevocation(t *testing.T) {
	// §13.3 treats credible suspicion as compromise, which opens an incident. The
	// two states must not collapse into one, or the incident is never tracked.
	if CredRevoked == CredCompromised {
		t.Fatal("REVOKED and COMPROMISED must be distinct states")
	}
	now := time.Now()
	c := &Credential{Status: CredCompromised, CompromisedAt: &now, CompromiseNote: "shared with a dev workstation"}
	if c.CompromisedAt == nil || c.CompromiseNote == "" {
		t.Error("a compromise must carry its timestamp and note as evidence")
	}
}
