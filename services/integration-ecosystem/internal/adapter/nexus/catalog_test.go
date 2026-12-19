package nexus

import (
	"strings"
	"testing"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// TestCatalogInvariants runs the catalogue's own checks. A malformed catalogue is
// a source defect, so the place to find it is a failing build.
func TestCatalogInvariants(t *testing.T) {
	if err := ValidateCatalog(); err != nil {
		t.Fatal(err)
	}
}

// TestOnlyReadsAreRetryable is the safety property of the whole matrix.
//
// INT-API-015 permits an automatic retry of a state-changing call only where
// idempotency is proven, and whether Nexus deduplicates on
// partnerTransactionId is still unconfirmed. So nothing that mutates may be
// retryable, regardless of how harmless it looks.
func TestOnlyReadsAreRetryable(t *testing.T) {
	for _, entry := range Catalog() {
		retryable := entry.Effect.Retryable()

		if entry.Effect == EffectRead && !retryable {
			t.Errorf("%s is a read but is not retryable", entry.Name)
		}
		if entry.Effect != EffectRead && retryable {
			t.Errorf("%s mutates (%s) but is marked retryable", entry.Name, entry.Effect)
		}
		if entry.Mutates() == (entry.Effect == EffectRead) {
			t.Errorf("%s: Mutates() disagrees with its effect class", entry.Name)
		}
	}
}

// TestSendingAnSMSIsNotRetryable is worth its own case because it is the one
// most likely to be reclassified by someone reasoning that a notification is
// harmless. A duplicate SMS is visible to the customer.
func TestSendingAnSMSIsNotRetryable(t *testing.T) {
	entry, ok := Lookup("nexus_notification_sms")
	if !ok {
		t.Fatal("the admin SMS operation is not in the catalogue")
	}
	if entry.Effect.Retryable() {
		t.Fatal("sending an SMS is marked retryable")
	}
}

// TestBatchSubmissionsAreNotRetryable: the blast radius of a duplicate is the
// whole batch.
func TestBatchSubmissionsAreNotRetryable(t *testing.T) {
	batches := 0
	for _, entry := range Catalog() {
		if entry.Effect != EffectBatchSubmit {
			continue
		}
		batches++
		if entry.Effect.Retryable() {
			t.Errorf("%s is a batch submission marked retryable", entry.Name)
		}
		if entry.Method != "POST" {
			t.Errorf("%s: want POST for a batch submission, got %s", entry.Name, entry.Method)
		}
	}
	if batches != 7 {
		t.Errorf("want 7 batch submissions, found %d", batches)
	}
}

// TestBatchStatusReadsAreSeparateFromSubmissions. Reading a batch's status has no
// effect; submitting one does. Conflating them would make either the read
// non-retryable or the submission retryable, and the second is dangerous.
func TestBatchStatusReadsAreSeparateFromSubmissions(t *testing.T) {
	pairs := map[string]string{
		"nexus_subscriber_suspend_batch": "nexus_subscriber_suspend_batch_status",
		"nexus_subscriber_restore_batch": "nexus_subscriber_restore_batch_status",
		"nexus_billing_code_batch":       "nexus_billing_code_batch_status",
		"nexus_subscriber_sim_batch":     "nexus_subscriber_sim_batch_status",
	}
	for submit, status := range pairs {
		s, ok := Lookup(submit)
		if !ok {
			t.Errorf("%s missing", submit)
			continue
		}
		r, ok := Lookup(status)
		if !ok {
			t.Errorf("%s missing", status)
			continue
		}
		if s.Effect.Retryable() {
			t.Errorf("%s: submission is retryable", submit)
		}
		if !r.Effect.Retryable() {
			t.Errorf("%s: status read is not retryable", status)
		}
	}
}

// TestCertificationOrderPutsReadsFirst. Reads can be exercised against a live
// credential without touching a subscriber, so they are what a new connection is
// certified on before anything with an effect is attempted (§6).
func TestCertificationOrderPutsReadsFirst(t *testing.T) {
	ordered := Catalog()

	seenNonRead := false
	for _, entry := range ordered {
		if entry.Effect != EffectRead {
			seenNonRead = true
			continue
		}
		if seenNonRead {
			t.Fatalf("read %s is ordered after an effectful operation", entry.Name)
		}
	}

	// And the most consequential classes come last.
	last := ordered[len(ordered)-1]
	if last.Effect != EffectBatchSubmit {
		t.Errorf("want a batch submission last, got %s (%s)", last.Name, last.Effect)
	}
}

// TestIrreversibleOperationsAreClassifiedAsSuch. Getting one of these wrong is
// how an integration double-submits a port.
func TestIrreversibleOperationsAreClassifiedAsSuch(t *testing.T) {
	mustBeIrreversible := []string{
		"nexus_subscriber_sim",
		"nexus_subscriber_deactivate",
		"nexus_subscriber_msisdn_change",
		"nexus_subscriber_sim_change",
		"nexus_port_activate",
		"nexus_port_cancel",
		"nexus_esim_download_order",
	}
	for _, name := range mustBeIrreversible {
		entry, ok := Lookup(name)
		if !ok {
			t.Errorf("%s missing from the catalogue", name)
			continue
		}
		if entry.Effect != EffectIrreversible {
			t.Errorf("%s is classified %s, not MUTATE_IRREVERSIBLE", name, entry.Effect)
		}
	}
}

func TestCommercialOperationsAreClassifiedAsSuch(t *testing.T) {
	for _, name := range []string{
		"nexus_subscriber_plan_purchase",
		"nexus_subscriber_plan_change",
		"nexus_subscriber_modify_soc",
		"nexus_subscriber_plan_expiration",
		"nexus_plan_create",
		"nexus_billing_code_change",
	} {
		entry, ok := Lookup(name)
		if !ok {
			t.Errorf("%s missing", name)
			continue
		}
		if entry.Effect != EffectCommercial {
			t.Errorf("%s is classified %s, not COMMERCIAL", name, entry.Effect)
		}
	}
}

// TestEveryCanonicalOperationHasACatalogueEntry: the adapter asks for a matrix
// name by canonical operation, so a canonical operation with no entry would fail
// at invocation rather than at build.
func TestEveryCanonicalOperationHasACatalogueEntry(t *testing.T) {
	a := New(nil)
	for _, op := range a.Operations() {
		name, err := CanonicalOperationName(op)
		if err != nil {
			t.Errorf("%s: %v", op, err)
			continue
		}
		if _, ok := Lookup(name); !ok {
			t.Errorf("%s maps to %q, which is not in the catalogue", op, name)
		}
	}
}

// TestCanonicalMappingIsOneToOne. Two entries claiming the same canonical
// operation means one is unreachable, and a caller cannot tell which.
func TestCanonicalMappingIsOneToOne(t *testing.T) {
	seen := map[pc.Operation]string{}
	for _, entry := range Catalog() {
		if entry.CanonicalOp == "" {
			continue
		}
		if other, dup := seen[entry.CanonicalOp]; dup {
			t.Errorf("%s is claimed by both %s and %s", entry.CanonicalOp, other, entry.Name)
		}
		seen[entry.CanonicalOp] = entry.Name
	}
}

// TestWritesWithACanonicalContractRequireIdempotency ties the two halves
// together: an operation the catalogue says mutates must be one the canonical
// contract refuses to build without a key.
func TestWritesWithACanonicalContractRequireIdempotency(t *testing.T) {
	for _, entry := range Catalog() {
		if entry.CanonicalOp == "" {
			continue
		}
		wantsKey := pc.MutatesProvisioningState(entry.CanonicalOp)
		if wantsKey != entry.Mutates() {
			t.Errorf("%s: catalogue says mutates=%v, canonical contract says %v",
				entry.Name, entry.Mutates(), wantsKey)
		}
	}
}

// TestLoginIsNotRegistrable. It is how the connection authenticates, not a
// business operation, and the gateway attaches credentials itself — so a login
// routed through it would arrive already authenticated.
func TestLoginIsNotRegistrable(t *testing.T) {
	for _, entry := range Catalog() {
		if strings.Contains(entry.Path, "/auth/login") {
			t.Fatalf("%s registers the login endpoint in the capability matrix", entry.Name)
		}
	}
}

// TestUnverifiedPathsAreFlaggedRatherThanCorrected.
//
// The source document gives /subscriber/subscriber/sim/batch/id/{id} with
// "subscriber" doubled, where every sibling batch-status path has it once. It was
// registered exactly as documented and flagged unverified rather than "fixed";
// MVNOC confirmed on 2026-10-21 that the doubled path is correct. The flag is
// therefore cleared, and this test now guards against the path being "corrected"
// by someone who reads it as a typo.
func TestConfirmedDoubledPathIsKeptAsDocumented(t *testing.T) {
	entry, ok := Lookup("nexus_subscriber_sim_batch_status")
	if !ok {
		t.Fatal("the activation batch-status operation is missing")
	}
	if entry.Path != "/subscriber/subscriber/sim/batch/id/{id}" {
		t.Errorf("the confirmed path was altered to %q", entry.Path)
	}
	if entry.PathUnverified {
		t.Error("MVNOC confirmed this path; it should no longer be flagged unverified")
	}
	if !strings.Contains(entry.Description, "confirmed") {
		t.Error("the description should record that the doubled segment is confirmed, so it is not 'fixed' later")
	}
	if got := Summarise().Unverified; len(got) != 0 {
		t.Errorf("unexpected unverified paths: %v", got)
	}
}

// TestCoverageIsReportedHonestly. The source document estimates "~46"; the
// enumeration gave 49 business operations, and the 2026-12-12 swagger adds 8. Six have a canonical contract so
// far, and a report that implied otherwise would overstate readiness.
func TestCoverageIsReportedHonestly(t *testing.T) {
	summary := Summarise()

	if summary.Total != 57 {
		t.Errorf("want 57 catalogued operations (58 in the 2026-12-12 swagger, less login), got %d", summary.Total)
	}
	if summary.Reads+summary.Mutating != summary.Total {
		t.Errorf("reads (%d) + mutating (%d) != total (%d)",
			summary.Reads, summary.Mutating, summary.Total)
	}
	if summary.WithCanonical != 6 {
		t.Errorf("want 6 operations with a canonical contract (subscriber usage added 2026-12-18), got %d", summary.WithCanonical)
	}
	if summary.WithCanonical >= summary.Total {
		t.Error("coverage claims a canonical contract for everything")
	}
}

// TestResultCodeEndpointIsCatalogued. Its response is what closes the §8
// classification gap blocking G1, so it needs to be callable early.
func TestResultCodeEndpointIsCatalogued(t *testing.T) {
	entry, ok := Lookup("nexus_result_codes")
	if !ok {
		t.Fatal("the result-code taxonomy endpoint is not catalogued")
	}
	if entry.Effect != EffectRead || !entry.Effect.Retryable() {
		t.Error("the taxonomy endpoint should be a retryable read")
	}
	if entry.Method != "GET" {
		t.Errorf("want GET, got %s", entry.Method)
	}
}

// TestEveryMethodIsOneThePathTemplateValidatorAccepts. The capability domain
// enforces a method allowlist; a catalogue entry it rejects would fail at
// registration, one operation at a time, in production.
func TestEveryMethodIsOneThePathTemplateValidatorAccepts(t *testing.T) {
	allowed := map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true}
	for _, entry := range Catalog() {
		if !allowed[entry.Method] {
			t.Errorf("%s uses method %q, which the capability domain will reject", entry.Name, entry.Method)
		}
	}
}

// TestSharedPathsWithDifferentMethodsAreSeparateOperations. Add and remove a
// feature SOC share /subscriber/feature and differ only by method. The matrix is
// keyed on operation name, so they must be two entries.
func TestSharedPathsWithDifferentMethodsAreSeparateOperations(t *testing.T) {
	add, addOK := Lookup("nexus_subscriber_feature_add")
	remove, removeOK := Lookup("nexus_subscriber_feature_remove")
	if !addOK || !removeOK {
		t.Fatal("the feature add/remove pair is incomplete")
	}
	if add.Path != remove.Path {
		t.Fatalf("the pair no longer shares a path: %q vs %q", add.Path, remove.Path)
	}
	if add.Method == remove.Method {
		t.Fatalf("both are %s; one of them is unreachable", add.Method)
	}
}

// TestEffectClassCountsMatchTheIDD pins the per-class breakdown published in
// ZN-INT-IDD-001 §6.
//
// It exists because two of those figures were wrong when first written — CONFIG
// and MUTATE_IRREVERSIBLE were counted by hand and the totals happened to still
// sum to the total, which is exactly how a wrong number survives review. Reclassifying
// an operation now fails here, and the document gets corrected with it.
func TestEffectClassCountsMatchTheIDD(t *testing.T) {
	published := map[Effect]int{
		EffectRead:         21,
		EffectConfig:       6,
		EffectReversible:   4,
		EffectNotify:       1,
		EffectCommercial:   6,
		EffectIrreversible: 12,
		EffectBatchSubmit:  7,
	}

	actual := map[Effect]int{}
	for _, entry := range Catalog() {
		actual[entry.Effect]++
	}

	for effect, want := range published {
		if actual[effect] != want {
			t.Errorf("%s: catalogue has %d, ZN-INT-IDD-001 §6 publishes %d — correct whichever is wrong",
				effect, actual[effect], want)
		}
	}
	for effect, count := range actual {
		if _, ok := published[effect]; !ok {
			t.Errorf("%s has %d entries but is not in the published table", effect, count)
		}
	}
}
