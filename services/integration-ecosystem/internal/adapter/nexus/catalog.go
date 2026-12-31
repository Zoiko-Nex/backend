package nexus

import (
	"fmt"
	"sort"
	"strings"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// The Nexus capability matrix (ZN-INT-IDD-001 §6).
//
// Registering an operation is what authorises the platform to call a provider
// path with real credentials, and certifying it is what allows that against
// production (INT-LCM-004). An operation absent from this catalogue cannot be
// invoked at all, which is the point: the matrix is an allowlist, not
// documentation.
//
// The catalogue lives here, beside the adapter, because paths and methods are
// provider vocabulary. It is data rather than a migration because the rows are
// per-connector — a seed with a hardcoded connector_id would only ever fit one
// deployment.
//
// On the count: the source document says "~46 endpoints". Enumerating it gives
// 50, of which POST /auth/login is excluded below, leaving 49 business
// operations. MVNOC's swagger of 2026-12-12 adds 8 (batch deactivate,
// reactivate and plan change with their status reads; query IMEI; IMEI
// blacklist) and removes none: 58 operations, 57 without login. The discrepancy is not important in itself, but it is the kind of
// thing worth stating rather than restating someone's estimate as a fact.

// Effect is what invoking an operation does. It drives two decisions:
// retryability, and the order operations are certified in.
//
// It is catalogue metadata rather than a database column. The database records
// is_retryable, which is the consequence; this records the reason, so a later
// reader can tell whether a false was considered or merely copied.
type Effect string

const (
	// EffectRead has no side effect. Safe to retry, and safe to certify first
	// against a real credential.
	EffectRead Effect = "READ"
	// EffectReversible changes service state in a way another call can undo.
	EffectReversible Effect = "MUTATE_REVERSIBLE"
	// EffectIrreversible cannot be undone by a second call. A completed port-out
	// is the clearest case.
	EffectIrreversible Effect = "MUTATE_IRREVERSIBLE"
	// EffectCommercial creates a charge, a plan change or a billing effect.
	EffectCommercial Effect = "COMMERCIAL"
	// EffectNotify reaches the customer directly. A duplicate is visible to them.
	EffectNotify Effect = "NOTIFY"
	// EffectConfig changes configuration rather than service state.
	EffectConfig Effect = "CONFIG"
	// EffectBatchSubmit enqueues work for many subscribers at once. The blast
	// radius of a duplicate is the batch, not one subscriber.
	EffectBatchSubmit Effect = "BATCH_SUBMIT"
)

// Retryable reports whether an effect class may be retried automatically.
//
// Only reads. Everything else is false, and deliberately so even where the
// provider might tolerate a repeat: ZN-INT-IDD-001 §6 records it as unconfirmed
// whether Nexus deduplicates on partnerTransactionId, so INT-API-015 — retry a
// state-changing call only where idempotency is proven — permits nothing else
// yet. Confirming it deduplicates can relax this; it cannot make it stricter.
func (e Effect) Retryable() bool { return e == EffectRead }

// CatalogEntry is one registrable provider operation.
type CatalogEntry struct {
	// Name is the capability-matrix operation_name. Prefixed nexus_ because it
	// names a provider path, not a canonical action — the canonical name is
	// CanonicalOp where one exists.
	Name        string
	Method      string
	Path        string
	Effect      Effect
	Description string
	// CanonicalOp is set where the canonical provisioning contract covers this
	// operation. Empty means the path is registered and callable, but only
	// through a raw invocation — no canonical contract exists for it yet.
	CanonicalOp pc.Operation
	// ChangesSIM marks an operation that changes the SIM of an existing line.
	// Such a call is sent only after the line's SIM-change lock is checked
	// (D08, backend #196).
	ChangesSIM bool
	// CancelsLine marks an operation that cancels one or more existing lines, or
	// gives up their numbers.
	// Such a call is sent only after each line's account lock is checked (47
	// CFR 64.6402(k)).
	CancelsLine bool
	// PathUnverified marks a path taken from the source document that has not
	// been confirmed against the live spec. See subscriberSIMBatchStatus.
	PathUnverified bool
	// IMEIKeyed marks an operation whose subject is a device (an IMEI), not a
	// subscriber. The UAT test-subscriber allowlist holds MSISDNs and ICCIDs and
	// cannot confine it, so UAT refuses it (decision Q7, Interpreter.UATUnverifiable).
	IMEIKeyed bool
	// CatalogueLevel marks a write that changes only the partner's catalogue
	// (a plan definition) and names no subscriber. It reaches a line only when
	// a later subscriber call places someone on it, and that call stays confined
	// to registered test SIMs, so UAT lets this write through without one.
	CatalogueLevel bool
}

// Mutates reports whether the operation changes provider state.
func (e CatalogEntry) Mutates() bool { return e.Effect != EffectRead }

// catalog is every Nexus operation, grouped as the provider groups them.
//
// Certification order is by effect, not by category: reads first, because they
// can be exercised against a live credential without touching a subscriber.
var catalog = []CatalogEntry{
	// ── Reads. Certified first (§6). ────────────────────────────────────────
	{
		Name: opSubscriberInformation, Method: "POST", Path: "/subscriber/information",
		Effect: EffectRead, CanonicalOp: pc.OpSubscriberGet,
		Description: "Full subscriber information. The first smoke test for a new connection.",
	},
	{
		Name: opDeviceInfo, Method: "POST", Path: "/device/device_info",
		Effect: EffectRead, CanonicalOp: pc.OpDeviceGet,
		Description: "Device capability and network compatibility by IMEI or TAC.",
	},
	{
		Name: "nexus_device_sim", Method: "POST", Path: "/device/sim",
		Effect:      EffectRead,
		Description: "SIM provisioning status. Provisioning state, not network state — the two differ and the distinction matters when diagnosing a subscriber with no service.",
	},
	{
		Name: "nexus_subscriber_hlr", Method: "POST", Path: "/subscriber/hlr",
		Effect:      EffectRead,
		Description: "HLR query: network registration state.",
	},
	{
		Name: opSubscriberUsage, Method: "POST", Path: "/subscriber/usage",
		Effect: EffectRead, CanonicalOp: pc.OpSubscriberUsage,
		Description: "Voice, SMS and data usage with current SOC behaviour. Feeds usage-ingestion-mediation.",
	},
	{
		Name: "nexus_esim_profile_summary", Method: "POST", Path: "/esim/profile/summary",
		Effect:      EffectRead,
		Description: "eSIM profile state: AVAILABLE, RELEASED, DOWNLOADED, INSTALLED, ERROR.",
	},
	{
		Name: "nexus_esim_qr", Method: "POST", Path: "/esim/qr",
		Effect: EffectRead, CanonicalOp: pc.OpESIMCode,
		Description: "QR code for an ICCID. Read-only, but the response is HIGHLY_RESTRICTED: " +
			"a QR encodes activation material (INT-TEL-009), so it is never logged.",
	},
	{
		Name: "nexus_port_eligibility", Method: "POST", Path: "/port/eligibility",
		Effect:      EffectRead,
		Description: "Port-in eligibility check, before an order is taken.",
	},
	{
		Name: "nexus_port_status", Method: "POST", Path: "/port/status",
		Effect:      EffectRead,
		Description: "Port-in status. The polling endpoint if Nexus proves to have no async callback (§7).",
	},
	{
		Name: "nexus_network_coverage", Method: "POST", Path: "/network/coverage_information",
		Effect:      EffectRead,
		Description: "Coverage for an address or lat/long.",
	},
	{
		Name: "nexus_network_activation_footprint", Method: "POST", Path: "/network/activation_footprint",
		Effect:      EffectRead,
		Description: "Activation footprint by ZIP.",
	},
	{
		Name: "nexus_network_activation_footprint_zip", Method: "GET", Path: "/network/activation_footprint/zip/{zip}",
		Effect:      EffectRead,
		Description: "Activation footprint by ZIP, path-parameter form. Same answer as the POST; both registered because the provider exposes both.",
	},
	{
		Name: "nexus_result_codes", Method: "GET", Path: "/result_code/all_result_code_examples",
		Effect: EffectRead,
		Description: "The provider's full result-code taxonomy. Certifying this one first is worth doing " +
			"out of order: its response is what closes the §8 classification gap that blocks G1.",
	},

	{
		Name: "nexus_device_query_imei", Method: "POST", Path: "/device/query_imei",
		Effect: EffectRead, IMEIKeyed: true,
		Description: "Query an IMEI (msisdn, imei). Added in the 2026-12-12 swagger. Keyed by device, so refused in UAT.",
	},

	// ── Batch status reads ───────────────────────────────────────────────────
	{
		Name: "nexus_subscriber_deactivate_batch_status", Method: "GET", Path: "/subscriber/deactivate/batch/id/{id}",
		Effect: EffectRead, Description: "Deactivate batch status. Added in the 2026-12-12 swagger.",
	},
	{
		Name: "nexus_subscriber_reactivate_batch_status", Method: "GET", Path: "/subscriber/reactivate/batch/id/{id}",
		Effect: EffectRead, Description: "Reactivate batch status. Added in the 2026-12-12 swagger.",
	},
	{
		Name: "nexus_subscriber_plan_change_batch_status", Method: "GET", Path: "/subscriber/plan_change/batch/id/{id}",
		Effect: EffectRead, Description: "Plan-change batch status. Added in the 2026-12-12 swagger.",
	},
	{
		Name: "nexus_billing_code_batch_status", Method: "GET", Path: "/billing/billing_code/batch/id/{batch_id}",
		Effect: EffectRead, Description: "Billing-code batch status.",
	},
	{
		Name: "nexus_subscriber_suspend_batch_status", Method: "GET", Path: "/subscriber/suspend/batch/id/{id}",
		Effect: EffectRead, Description: "Suspend batch status.",
	},
	{
		Name: "nexus_subscriber_restore_batch_status", Method: "GET", Path: "/subscriber/restore/batch/id/{id}",
		Effect: EffectRead, Description: "Restore batch status.",
	},
	{
		Name: "nexus_subscriber_sim_batch_status", Method: "GET", Path: "/subscriber/subscriber/sim/batch/id/{id}",
		Effect: EffectRead,
		Description: "Activation batch status. The doubled 'subscriber' segment is correct: MVNOC " +
			"confirmed on 2026-10-21 that this is the real path and not a documentation error.",
	},

	// ── Reversible service state ─────────────────────────────────────────────
	{
		Name: "nexus_device_imei_blacklist", Method: "PUT", Path: "/device/imei_blacklist",
		Effect: EffectReversible, IMEIKeyed: true,
		Description: "Add an IMEI to, or remove it from, the T-Mobile blacklist (action ADD/REMOVE; reason 3 lost, " +
			"4 stolen, 5 fraud, 99 remove all). Added in the 2026-12-12 swagger. Refused in UAT: naming a test SIM " +
			"does not make the IMEI a test device.",
	},
	{
		Name: opSubscriberSuspend, Method: "PUT", Path: "/subscriber/suspend",
		Effect: EffectReversible, CanonicalOp: pc.OpSubscriberSuspend,
		Description: "Suspend a subscriber. Reversible by restore.",
	},
	{
		Name: opSubscriberRestore, Method: "PUT", Path: "/subscriber/restore",
		Effect: EffectReversible, CanonicalOp: pc.OpSubscriberRestore,
		Description: "Restore a suspended subscriber to active.",
	},
	{
		Name: "nexus_network_cancel_device_location", Method: "PUT", Path: "/network/cancel_device_location",
		Effect:      EffectReversible,
		Description: "Cancel the device's current network location. A troubleshooting action: the device re-registers.",
	},

	// ── Irreversible or customer-visible state ───────────────────────────────
	{
		Name: opSubscriberSIM, Method: "PUT", Path: "/subscriber/sim",
		Effect: EffectIrreversible, CanonicalOp: pc.OpSIMActivate,
		Description: "Activate a SIM, physical or eSIM. A duplicate can allocate a second number.",
	},
	{
		Name: opSubscriberDeactivate, Method: "PUT", Path: "/subscriber/deactivate",
		Effect: EffectIrreversible, CanonicalOp: pc.OpSubscriberTerminate,
		CancelsLine: true,
		Description: "Deactivate a subscriber. Reactivation is a different operation on a new plan, not an undo.",
	},
	{
		Name: "nexus_subscriber_reactivate", Method: "PUT", Path: "/subscriber/reactivate",
		Effect:      EffectIrreversible,
		Description: "Reactivate a deactivated subscriber onto a plan. Commercially material: it starts billing.",
	},
	{
		Name: opSubscriberMSISDNChange, Method: "PUT", Path: "/subscriber/msisdn_change",
		Effect: EffectIrreversible, CanonicalOp: pc.OpSubscriberChangeNumber,
		// The old number is given up, so the line's account lock is asked for.
		CancelsLine: true,
		Description: "Change a subscriber's MSISDN by ZIP. The old number is not recoverable, and an external identifier mapping must be re-registered (§7).",
	},
	{
		Name: opSubscriberSIMChange, Method: "PUT", Path: "/subscriber/sim_change",
		Effect: EffectIrreversible, CanonicalOp: pc.OpSubscriberChangeSIM,
		ChangesSIM:  true,
		Description: "Swap the current SIM for a new one. The previous ICCID stops working immediately.",
	},
	{
		Name: "nexus_port_activate", Method: "PUT", Path: "/port/activate",
		Effect:      EffectIrreversible,
		Description: "Submit a port-in. A duplicate submission against the same number is a support incident with the losing carrier.",
	},
	{
		Name: "nexus_port_cancel", Method: "DELETE", Path: "/port/cancel",
		Effect:      EffectIrreversible,
		Description: "Cancel an in-flight port-in. Cannot be undone; the port must be resubmitted.",
	},
	{
		Name: "nexus_port_update", Method: "PUT", Path: "/port/update",
		Effect:      EffectIrreversible,
		Description: "Update an in-flight port-in.",
	},
	{
		Name: "nexus_port_change_msisdn", Method: "PUT", Path: "/port/change_msisdn",
		Effect:      EffectIrreversible,
		Description: "Port in using a temporary MSISDN.",
	},
	{
		Name: "nexus_esim_download_order", Method: "PUT", Path: "/esim/download_order",
		Effect:      EffectIrreversible,
		Description: "Begin an eSIM profile download. Consumes a profile from the pool (INT-TEL-008).",
	},
	{
		Name: "nexus_esim_confirm_order", Method: "PUT", Path: "/esim/confirm_order",
		Effect:      EffectIrreversible,
		Description: "Confirm a requested eSIM download order.",
	},
	{
		Name: "nexus_esim_cancel_order", Method: "PUT", Path: "/esim/cancel_order",
		Effect:      EffectIrreversible,
		Description: "Cancel a pending eSIM download order. Refused once the profile is already downloaded, so the outcome depends on timing rather than on the request.",
	},

	// ── Commercial effect ────────────────────────────────────────────────────
	{
		Name: "nexus_subscriber_plan_purchase", Method: "POST", Path: "/subscriber/plan_purchase",
		Effect:      EffectCommercial,
		Description: "Purchase a top-up or add-on. A duplicate charges the customer twice.",
	},
	{
		Name: opSubscriberPlanChange, Method: "PUT", Path: "/subscriber/plan_change",
		Effect: EffectCommercial, CanonicalOp: pc.OpSubscriberChangePlan,
		Description: "Change the main plan. Requires a registered plan mapping (INT-ARC-012).",
	},
	{
		Name: "nexus_subscriber_modify_soc", Method: "PUT", Path: "/subscriber/modify_soc",
		Effect:      EffectCommercial,
		Description: "Modify voice, SMS and data SOC limits and thresholds. Provider vocabulary; maps to canonical product features in the adapter.",
	},
	{
		Name: "nexus_subscriber_plan_expiration", Method: "PUT", Path: "/subscriber/plan_expiration",
		Effect:      EffectCommercial,
		Description: "Modify a plan expiration date. Moves when service stops and when the customer is next billed.",
	},
	{
		Name: "nexus_plan_create", Method: "PUT", Path: "/plan/plan_code/{plan_code}",
		Effect:         EffectCommercial,
		CatalogueLevel: true,
		Description:    "Create a main or top-up plan with SOC and threshold configuration. Catalogue-level: affects every subscriber later placed on it.",
	},
	{
		Name: "nexus_billing_code_change", Method: "PUT", Path: "/billing/billing_code",
		Effect:      EffectCommercial,
		Description: "Change a subscriber's billing code.",
	},

	// ── Features and configuration ───────────────────────────────────────────
	{
		Name: "nexus_subscriber_feature_add", Method: "PUT", Path: "/subscriber/feature",
		Effect: EffectConfig,
		Description: "Add a feature SOC. WFC requires a valid E911 address first, so ordering against " +
			"nexus_address_e911 matters and is not enforced by the provider.",
	},
	{
		Name: "nexus_subscriber_feature_remove", Method: "DELETE", Path: "/subscriber/feature",
		Effect: EffectConfig,
		Description: "Remove a feature SOC. Same path as the add, different method — registered separately " +
			"because the matrix is keyed on operation name and the two are not the same operation.",
	},
	{
		Name: "nexus_subscriber_feature_replace", Method: "PUT", Path: "/subscriber/feature/replacement",
		Effect:      EffectConfig,
		Description: "Replace one roaming-class SOC with another.",
	},
	{
		Name: "nexus_address_e911", Method: "PUT", Path: "/address/e911",
		Effect: EffectConfig,
		Description: "Update the E911 emergency address. RESTRICTED and purpose-limited (§10); a wrong " +
			"address here has emergency-services consequences, so it is not a routine config write.",
	},
	{
		Name: "nexus_network_voicemail_language", Method: "PUT", Path: "/network/voicemail_language",
		Effect:      EffectConfig,
		Description: "Change voicemail language (ENGL or SPAN).",
	},
	{
		Name: "nexus_network_voicemail_password_reset", Method: "POST", Path: "/network/voicemail_password_reset",
		Effect: EffectConfig,
		Description: "Reset the voicemail password to the last four digits of the MSISDN. " +
			"Customer-affecting and predictable by design — the provider's choice, not ours.",
	},

	// ── Customer-visible notification ────────────────────────────────────────
	{
		Name: "nexus_notification_sms", Method: "POST", Path: "/notification/sms",
		Effect: EffectNotify,
		Description: "Admin SMS to a subscriber, delivered even while suspended. A duplicate is visible " +
			"to the customer, which is why this is not retryable despite looking harmless.",
	},

	// ── Batch submissions ────────────────────────────────────────────────────
	{
		Name: "nexus_subscriber_deactivate_batch", Method: "POST", Path: "/subscriber/deactivate/batch",
		Effect:      EffectBatchSubmit,
		CancelsLine: true,
		Description: "Batch deactivate (requestModel). Added in the 2026-12-12 swagger. Irreversible for every line in it.",
	},
	{
		Name: "nexus_subscriber_reactivate_batch", Method: "POST", Path: "/subscriber/reactivate/batch",
		Effect:      EffectBatchSubmit,
		Description: "Batch reactivate (requestModel). Added in the 2026-12-12 swagger.",
	},
	{
		Name: "nexus_subscriber_plan_change_batch", Method: "POST", Path: "/subscriber/plan_change/batch",
		Effect:      EffectBatchSubmit,
		Description: "Batch plan change (requestModel). Added in the 2026-12-12 swagger. Commercial effect on every line in it.",
	},
	{
		Name: "nexus_subscriber_suspend_batch", Method: "POST", Path: "/subscriber/suspend/batch",
		Effect:      EffectBatchSubmit,
		Description: "Batch suspend. A duplicate submission affects every subscriber in the batch.",
	},
	{
		Name: "nexus_subscriber_restore_batch", Method: "POST", Path: "/subscriber/restore/batch",
		Effect:      EffectBatchSubmit,
		Description: "Batch restore.",
	},
	{
		Name: "nexus_subscriber_sim_batch", Method: "POST", Path: "/subscriber/sim/batch",
		Effect:      EffectBatchSubmit,
		Description: "Batch activate. The highest-blast-radius operation in the catalogue.",
	},
	{
		Name: "nexus_billing_code_batch", Method: "POST", Path: "/billing/billing_code/batch",
		Effect:      EffectBatchSubmit,
		Description: "Batch billing-code update.",
	},
}

// POST /auth/login is deliberately absent.
//
// It is not a business operation: it is how the connection authenticates, and it
// is handled by TokenProvider, which resolves the credential itself. Registering
// it in the matrix would invite it to be invoked through the gateway, which
// resolves credentials from the connector's vault path and attaches them — so a
// login would arrive already authenticated, which is either a no-op or a
// confusing 4xx depending on how Nexus reacts to an unexpected Authorization
// header.

// Catalog returns every registrable operation, ordered so that reads come first.
//
// The order is the certification order: reads can be exercised against a live
// credential without touching a subscriber, so they are what a new connection is
// certified on before anything with an effect is attempted.
func Catalog() []CatalogEntry {
	out := make([]CatalogEntry, len(catalog))
	copy(out, catalog)
	sort.SliceStable(out, func(i, j int) bool {
		return certificationRank(out[i].Effect) < certificationRank(out[j].Effect)
	})
	return out
}

// certificationRank orders effect classes from safest to most consequential.
func certificationRank(e Effect) int {
	switch e {
	case EffectRead:
		return 0
	case EffectConfig:
		return 1
	case EffectReversible:
		return 2
	case EffectNotify:
		return 3
	case EffectCommercial:
		return 4
	case EffectIrreversible:
		return 5
	case EffectBatchSubmit:
		return 6
	default:
		return 7
	}
}

// Lookup finds a catalogue entry by capability-matrix operation name.
func Lookup(name string) (CatalogEntry, bool) {
	for _, entry := range catalog {
		if entry.Name == name {
			return entry, true
		}
	}
	return CatalogEntry{}, false
}

// CanonicalOperationName maps a canonical operation to the matrix name the
// adapter will ask for, so a caller can confirm the operation is registered
// before an invocation is attempted.
func CanonicalOperationName(op pc.Operation) (string, error) {
	for _, entry := range catalog {
		if entry.CanonicalOp == op {
			return entry.Name, nil
		}
	}
	return "", fmt.Errorf("nexus: no catalogue entry implements canonical operation %q", op)
}

// Coverage summarises how much of the provider surface has a canonical contract.
//
// For a certification report: an operation registered but not covered is callable
// only as a raw invocation, which is a legitimate interim state and a bad
// permanent one.
type Coverage struct {
	Total         int
	Reads         int
	Mutating      int
	WithCanonical int
	Unverified    []string
}

// Summarise reports catalogue coverage.
func Summarise() Coverage {
	c := Coverage{Total: len(catalog)}
	for _, entry := range catalog {
		if entry.Effect == EffectRead {
			c.Reads++
		} else {
			c.Mutating++
		}
		if entry.CanonicalOp != "" {
			c.WithCanonical++
		}
		if entry.PathUnverified {
			c.Unverified = append(c.Unverified, entry.Name)
		}
	}
	sort.Strings(c.Unverified)
	return c
}

// ValidateCatalog checks the catalogue's own invariants.
//
// Run from a test rather than at startup: a malformed catalogue is a source
// defect, and the place to find it is a failing build, not a failing deployment.
func ValidateCatalog() error {
	seenName := map[string]bool{}
	seenRoute := map[string]bool{}

	for _, entry := range catalog {
		switch {
		case !strings.HasPrefix(entry.Name, "nexus_"):
			return fmt.Errorf("%s: operation name must be prefixed nexus_", entry.Name)
		case seenName[entry.Name]:
			return fmt.Errorf("%s: duplicate operation name", entry.Name)
		case !strings.HasPrefix(entry.Path, "/"):
			return fmt.Errorf("%s: path must start with /", entry.Name)
		case strings.Contains(entry.Path, ".."):
			return fmt.Errorf("%s: path must not contain ..", entry.Name)
		case entry.Effect == "":
			return fmt.Errorf("%s: effect is required — it decides retryability", entry.Name)
		case strings.TrimSpace(entry.Description) == "":
			return fmt.Errorf("%s: description is required", entry.Name)
		}
		seenName[entry.Name] = true

		// Method and path together must be unique. Two entries differing only in
		// name would be the same provider call registered twice, which means one
		// of them is dead and a caller cannot tell which.
		route := entry.Method + " " + entry.Path
		if seenRoute[route] {
			return fmt.Errorf("%s: %s is already registered under another name", entry.Name, route)
		}
		seenRoute[route] = true
	}
	return nil
}
