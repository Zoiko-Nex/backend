package policy

import "time"

// JurisdictionPolicy holds country-specific dunning timing and compliance rules.
// These are resolved at runtime by jurisdiction_code so that dunning flows are
// consumer-protection-compliant per local law without cross-service calls.
type JurisdictionPolicy struct {
	Code                    string `json:"code"`
	GracePeriodDays         int    `json:"grace_period_days"`
	WarningPeriodDays       int    `json:"warning_period_days"`
	FinalNoticePeriodDays   int    `json:"final_notice_period_days"`
	RestrictionDays         int    `json:"restriction_days"`
	SuspensionDays          int    `json:"suspension_days"`
	MaxPaymentRetries       int    `json:"max_payment_retries"`
	RequiresCourtOrder      bool   `json:"requires_court_order"`
	ConsumerProtectionLevel string `json:"consumer_protection_level"`
	CurrencyScale           int    `json:"currency_scale,omitempty"`
}

// defaultPolicy applies when no jurisdiction-specific rule is found.
var defaultPolicy = JurisdictionPolicy{
	Code:                    "DEFAULT",
	GracePeriodDays:         14,
	WarningPeriodDays:       7,
	FinalNoticePeriodDays:   7,
	RestrictionDays:         7,
	SuspensionDays:          14,
	MaxPaymentRetries:       3,
	RequiresCourtOrder:      false,
	ConsumerProtectionLevel: "STANDARD",
}

// jurisdictionPolicies is the embedded policy table.
// Extend this as new jurisdictions are onboarded.
var jurisdictionPolicies = map[string]JurisdictionPolicy{
	// ── United States ──────────────────────────────────────────────────────────
	"US": {
		Code: "US", GracePeriodDays: 30, WarningPeriodDays: 14, FinalNoticePeriodDays: 7,
		RestrictionDays: 7, SuspensionDays: 14, MaxPaymentRetries: 3,
		RequiresCourtOrder: false, ConsumerProtectionLevel: "STANDARD",
	},
	"US-CA": { // California — stronger consumer protection
		Code: "US-CA", GracePeriodDays: 30, WarningPeriodDays: 14, FinalNoticePeriodDays: 10,
		RestrictionDays: 10, SuspensionDays: 20, MaxPaymentRetries: 3,
		RequiresCourtOrder: false, ConsumerProtectionLevel: "HIGH",
	},

	// ── United Kingdom ─────────────────────────────────────────────────────────
	// Late Payment of Commercial Debts Act 1998
	"GB": {
		Code: "GB", GracePeriodDays: 30, WarningPeriodDays: 14, FinalNoticePeriodDays: 7,
		RestrictionDays: 7, SuspensionDays: 14, MaxPaymentRetries: 3,
		RequiresCourtOrder: false, ConsumerProtectionLevel: "HIGH",
	},

	// ── European Union (baseline directive 2011/7/EU) ──────────────────────────
	"EU": {
		Code: "EU", GracePeriodDays: 30, WarningPeriodDays: 14, FinalNoticePeriodDays: 14,
		RestrictionDays: 14, SuspensionDays: 21, MaxPaymentRetries: 3,
		RequiresCourtOrder: false, ConsumerProtectionLevel: "HIGH",
	},

	// ── Germany ────────────────────────────────────────────────────────────────
	// BGB §286 — mora debitoris (debtor's default)
	"DE": {
		Code: "DE", GracePeriodDays: 30, WarningPeriodDays: 14, FinalNoticePeriodDays: 14,
		RestrictionDays: 14, SuspensionDays: 21, MaxPaymentRetries: 3,
		RequiresCourtOrder: false, ConsumerProtectionLevel: "HIGH",
	},

	// ── France ─────────────────────────────────────────────────────────────────
	// Code Civil art. 1231-1 — enforcement requires judicial process
	"FR": {
		Code: "FR", GracePeriodDays: 45, WarningPeriodDays: 14, FinalNoticePeriodDays: 14,
		RestrictionDays: 14, SuspensionDays: 21, MaxPaymentRetries: 3,
		RequiresCourtOrder: true, ConsumerProtectionLevel: "VERY_HIGH",
	},

	// ── Australia ──────────────────────────────────────────────────────────────
	// Australian Consumer Law + NCCP Act
	"AU": {
		Code: "AU", GracePeriodDays: 20, WarningPeriodDays: 14, FinalNoticePeriodDays: 7,
		RestrictionDays: 7, SuspensionDays: 14, MaxPaymentRetries: 3,
		RequiresCourtOrder: false, ConsumerProtectionLevel: "HIGH",
	},

	// ── Singapore ──────────────────────────────────────────────────────────────
	"SG": {
		Code: "SG", GracePeriodDays: 30, WarningPeriodDays: 14, FinalNoticePeriodDays: 7,
		RestrictionDays: 7, SuspensionDays: 14, MaxPaymentRetries: 3,
		RequiresCourtOrder: false, ConsumerProtectionLevel: "STANDARD",
	},

	// ── India ──────────────────────────────────────────────────────────────────
	"IN": {
		Code: "IN", GracePeriodDays: 30, WarningPeriodDays: 14, FinalNoticePeriodDays: 7,
		RestrictionDays: 7, SuspensionDays: 14, MaxPaymentRetries: 3,
		RequiresCourtOrder: false, ConsumerProtectionLevel: "STANDARD",
	},
}

// Resolve returns the policy for the given jurisdiction code.
// Falls back to the default policy if the code is not registered.
// Lookup returns the policy for a jurisdiction and whether one exists. A new
// dunning case needs one: legal timings are never guessed for a jurisdiction
// without a policy (backend #114).
func Lookup(jurisdictionCode string) (JurisdictionPolicy, bool) {
	p, ok := jurisdictionPolicies[jurisdictionCode]
	return p, ok
}

// Resolve returns the policy for a stored case. A case already stored under a
// jurisdiction without a policy keeps loading with the default; new cases are
// refused for such jurisdictions (see Lookup).
func Resolve(jurisdictionCode string) JurisdictionPolicy {
	if p, ok := jurisdictionPolicies[jurisdictionCode]; ok {
		return p
	}
	p := defaultPolicy
	p.Code = jurisdictionCode
	return p
}

// GracePeriodEnd computes when the grace period ends from a start time.
func (p JurisdictionPolicy) GracePeriodEnd(from time.Time) time.Time {
	return from.AddDate(0, 0, p.GracePeriodDays)
}

// WarningDeadline computes the warning response deadline.
func (p JurisdictionPolicy) WarningDeadline(from time.Time) time.Time {
	return from.AddDate(0, 0, p.WarningPeriodDays)
}

// FinalNoticeDeadline computes the final-notice response deadline.
func (p JurisdictionPolicy) FinalNoticeDeadline(from time.Time) time.Time {
	return from.AddDate(0, 0, p.FinalNoticePeriodDays)
}
