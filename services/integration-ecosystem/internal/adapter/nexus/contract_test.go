package nexus

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Contract tests for the Nexus anti-corruption layer — certification gate G1,
// which requires contract tests against version-controlled fixtures.
//
// The corpus is empty. See testdata/README.md: Nexus has been observed answering
// once, and what was recorded was the meaning of that answer rather than its
// JSON. Writing fixtures from that would be testing the adapter against my own
// invention, which would pass, look complete, and fail on the first real call.
//
// So these tests SKIP with a stated reason rather than pass. A green suite must
// not be readable as "the contract is verified" when nothing has been verified.

// corpus is the manifest: every fixture G1 needs, and the canonical outcome it
// must produce. Adding a file to testdata is not enough — it has to be named
// here, so a fixture cannot sit in the directory unexercised.
var corpus = []struct {
	File   string
	Op     pc.Operation
	Status int
	// Assert checks the canonical result. Nil means "capture it first, then decide
	// what it should mean" — used where the provider's answer is not yet known,
	// which is most of them.
	Assert func(t *testing.T, parsed any, err error)
}{
	{
		// No Op: this is not a call's response, it is the provider's taxonomy. Its
		// assertion reads the file directly and checks that every code it lists is
		// classified rather than falling through to UNMAPPED.
		File: "result_codes_all.json", Status: 200,
		Assert: assertEveryCodeIsClassified,
	},
	{
		File: "subscriber_information_success.json", Op: pc.OpSubscriberGet, Status: 200,
		Assert: assertSubscriberReadIsClean,
	},
	{
		File: "subscriber_information_105.json", Op: pc.OpSubscriberGet, Status: 200,
		Assert: assertDeclinedWithProviderCode("105"),
	},
	{
		File: "device_info_success.json", Op: pc.OpDeviceGet, Status: 200,
		Assert: assertDeviceCapabilitiesAreTriState,
	},
	{
		File: "device_info_unknown_imei.json", Op: pc.OpDeviceGet, Status: 200,
		Assert: nil,
	},
	{
		File: "sim_activate_success.json", Op: pc.OpSIMActivate, Status: 200,
		Assert: assertProvisioningResultIsHonest,
	},
	{
		File: "sim_activate_duplicate.json", Op: pc.OpSIMActivate, Status: 200,
		// The single most consequential fixture in the corpus: it answers whether
		// Nexus deduplicates on partnerTransactionId or merely echoes it, and that
		// decides the retryability of all 32 mutating operations (INT-API-015).
		Assert: nil,
	},
	{
		File: "suspend_success.json", Op: pc.OpSubscriberSuspend, Status: 200,
		Assert: assertProvisioningResultIsHonest,
	},
	{
		File: "suspend_already_suspended.json", Op: pc.OpSubscriberSuspend, Status: 200,
		Assert: nil,
	},
}

// TestContractAgainstCapturedFixtures is gate G1.
func TestContractAgainstCapturedFixtures(t *testing.T) {
	present := 0
	for _, entry := range corpus {
		if _, err := os.Stat(filepath.Join("testdata", entry.File)); err == nil {
			present++
		}
	}

	if present == 0 {
		t.Skip("G1 NOT ASSESSED: testdata/ holds no captured Nexus responses. " +
			"See testdata/README.md — fixtures must be recorded from the live provider " +
			"from 136.114.16.250 with a rotated credential, not written from the endpoint " +
			"catalogue. This test skips rather than passes so a green suite cannot be " +
			"misread as a verified contract.")
	}

	// Status mappings are registered data; record them here as they are attested.
	adapter := New(withStatuses(map[string]string{}))
	for _, entry := range corpus {
		t.Run(entry.File, func(t *testing.T) {
			if entry.Op == "" && entry.Assert != nil {
				// A fixture with no operation is checked by its assertion alone.
				entry.Assert(t, nil, nil)
				return
			}
			body, err := os.ReadFile(filepath.Join("testdata", entry.File))
			if err != nil {
				t.Skipf("not captured yet: %v", err)
			}
			if entry.Assert == nil {
				t.Skipf("captured, but the canonical outcome is not yet decided — " +
					"see testdata/README.md")
			}
			parsed, parseErr := parse(t, adapter, entry.Op, entry.Status, string(body))
			entry.Assert(t, parsed, parseErr)
		})
	}
}

// TestCorpusManifestMatchesTheDirectory stops a fixture existing without being
// exercised, and stops the manifest naming a file that was never captured while
// claiming coverage.
func TestCorpusManifestMatchesTheDirectory(t *testing.T) {
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatalf("read testdata: %v", err)
	}

	named := map[string]bool{}
	for _, entry := range corpus {
		named[entry.File] = true
	}

	for _, file := range entries {
		name := file.Name()
		if file.IsDir() || strings.HasSuffix(name, ".md") {
			continue
		}
		if !named[name] {
			t.Errorf("testdata/%s is not in the corpus manifest, so nothing exercises it", name)
		}
	}
}

// TestCorpusCoversBothOutcomesOfTheSameCall. A corpus of only successes proves
// the adapter works when nothing goes wrong, which is not the interesting half.
func TestCorpusCoversBothOutcomesOfTheSameCall(t *testing.T) {
	byOp := map[pc.Operation]int{}
	for _, entry := range corpus {
		if entry.Op == "" {
			continue // not a call's response
		}
		byOp[entry.Op]++
	}
	for op, count := range byOp {
		if count < 2 {
			t.Errorf("%s has %d fixture(s) in the manifest; a success and a failure are both needed", op, count)
		}
	}
}

// ─── assertions the fixtures will be held to ─────────────────────────────────

// assertSubscriberReadIsClean is the ACL property: nothing provider-shaped
// survives into the canonical response.
func assertSubscriberReadIsClean(t *testing.T, parsed any, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("a successful subscriber read was refused: %v", err)
	}
	resp, ok := parsed.(*pc.SubscriberGetResponse)
	if !ok {
		t.Fatalf("want *SubscriberGetResponse, got %T", parsed)
	}
	if resp.State == pc.ServiceUnknown {
		t.Error("the provider's status did not map to a canonical state — register a STATUS mapping for it rather than accepting UNKNOWN")
	}

	encoded, _ := json.Marshal(resp)
	for _, leak := range []string{"planCode", "socs", "resultCode", "subscriberStatus", "SOC"} {
		if strings.Contains(string(encoded), leak) {
			t.Errorf("provider vocabulary %q reached the canonical response", leak)
		}
	}
}

// assertDeclinedWithProviderCode pins a business rejection arriving on an HTTP
// 200 — the trap this integration is most likely to fall into.
func assertDeclinedWithProviderCode(code string) func(*testing.T, any, error) {
	return func(t *testing.T, _ any, err error) {
		t.Helper()
		var canonical *pc.Error
		if !errors.As(err, &canonical) {
			t.Fatalf("result code %s on an HTTP 200 was treated as success", code)
		}
		if canonical.Code != pc.ErrCodeDeclined {
			t.Errorf("want DECLINED, got %s", canonical.Code)
		}
		if canonical.Retryable {
			t.Error("a deterministic business rejection was marked retryable")
		}
		if canonical.ProviderCode != code {
			t.Errorf("provider code not carried for support: want %s, got %q", code, canonical.ProviderCode)
		}
	}
}

func assertDeviceCapabilitiesAreTriState(t *testing.T, parsed any, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("a successful device read was refused: %v", err)
	}
	info, ok := parsed.(*pc.DeviceInfo)
	if !ok {
		t.Fatalf("want *DeviceInfo, got %T", parsed)
	}
	for name, value := range map[string]pc.Capable{
		"network_compatible": info.NetworkCompatible,
		"volte":              info.VoLTECapable,
		"wifi_calling":       info.WiFiCallingCapable,
		"esim":               info.ESIMCapable,
		"five_g":             info.FiveGCapable,
	} {
		switch value {
		case pc.CapableYes, pc.CapableNo, pc.CapableUnknown:
		default:
			t.Errorf("%s is %q, which is not a tri-state value", name, value)
		}
	}
}

// assertProvisioningResultIsHonest: a write must not report an effect it was not
// told about. Billing reads Confirmed.
func assertProvisioningResultIsHonest(t *testing.T, parsed any, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("a successful write was refused: %v", err)
	}
	result, ok := parsed.(*pc.ProvisioningResult)
	if !ok {
		t.Fatalf("want *ProvisioningResult, got %T", parsed)
	}
	if result.Confirmed && result.State == pc.ServicePending {
		t.Error("a result is both confirmed and pending")
	}
	if result.Confirmed && result.State == pc.ServiceUnknown {
		t.Error("an effect was confirmed while its state is UNKNOWN")
	}
}

// assertEveryCodeIsClassified holds the taxonomy fixture to the point of
// capturing it: once the provider's own list is in the corpus, every code on it
// must be in the reference result-code registry rather than falling through to UNMAPPED.
func assertEveryCodeIsClassified(t *testing.T, _ any, _ error) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "result_codes_all.json"))
	if err != nil {
		t.Skipf("taxonomy not captured: %v", err)
	}

	// The response shape is unknown, so every string that looks like a numeric
	// result code is extracted rather than assuming a field name.
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("taxonomy fixture is not JSON: %v", err)
	}
	codes := map[string]bool{}
	collectNumericStrings(raw, codes)

	if len(codes) == 0 {
		t.Fatal("no result codes found in the taxonomy fixture — check the shape and update this extraction")
	}

	known := map[string]bool{}
	for _, e := range loadReferenceCodes(t) {
		known[e.Code] = true
	}
	var missing []string
	for code := range codes {
		if _, ok := known[code]; !ok {
			missing = append(missing, code)
		}
	}
	if len(missing) > 0 {
		t.Errorf("%d of %d provider result codes are not in the reference registry and would classify as "+
			"UNMAPPED: %v — add them to reference-data/nexus/result-codes.json and import it", len(missing), len(codes), missing)
	}
}

// collectNumericStrings walks arbitrary JSON gathering values that look like
// result codes, so the extraction does not depend on a field name nobody has
// confirmed.
func collectNumericStrings(node any, into map[string]bool) {
	switch value := node.(type) {
	case map[string]any:
		for _, v := range value {
			collectNumericStrings(v, into)
		}
	case []any:
		for _, v := range value {
			collectNumericStrings(v, into)
		}
	case string:
		if looksLikeResultCode(value) {
			into[value] = true
		}
	case json.Number:
		if looksLikeResultCode(value.String()) {
			into[value.String()] = true
		}
	case float64:
		// encoding/json decodes numbers as float64 by default. Only a
		// non-negative integer can be a result code.
		if value == float64(int64(value)) && value >= 0 && value < 100000 {
			into[strconv.FormatInt(int64(value), 10)] = true
		}
	}
}

func looksLikeResultCode(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) == 0 || len(s) > 5 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
