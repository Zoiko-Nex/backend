package nexus

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

// The reference file is what operators import into a Nexus connector's
// registry. It is data, but data whose mistakes turn a refusal into a recorded
// success, so it is validated with the same rules the import applies and its
// most consequential rows are checked by scenario.
func loadReferenceCodes(t *testing.T) []resultcode.Entry {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "reference-data", "nexus", "result-codes.json"))
	if err != nil {
		t.Fatalf("read reference data: %v", err)
	}
	var doc struct {
		SourceDocument string             `json:"source_document"`
		ResultCodes    []resultcode.Entry `json:"result_codes"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("reference data is not valid JSON: %v", err)
	}
	for i := range doc.ResultCodes {
		doc.ResultCodes[i].IsActive = true
	}
	return doc.ResultCodes
}

func TestReferenceResultCodesPassImportValidation(t *testing.T) {
	codes := loadReferenceCodes(t)
	if err := resultcode.ValidateBatch(codes); err != nil {
		t.Fatalf("the reference file would be refused by the import: %v", err)
	}
}

func TestReferenceResultCodesClassifyRealResponses(t *testing.T) {
	byCode := map[string][]resultcode.Entry{}
	for _, e := range loadReferenceCodes(t) {
		byCode[e.Code] = append(byCode[e.Code], e)
	}
	lookup := func(code string) ([]resultcode.Entry, error) { return byCode[code], nil }

	cases := []struct {
		name    string
		body    string
		mutates bool
		outcome string
		class   resultcode.Class
	}{
		{"activation accepted, callback pending", `{"result":[{"result":"100","status":"INPROGRESS"}]}`, true,
			resultcode.OutcomePending, resultcode.ClassPending},
		{"activation applied", `{"result":[{"result":"100","status":"SUCCESS"}]}`, true,
			resultcode.OutcomeSuccess, resultcode.ClassSuccess},
		{"direct 100 is a failed number change", `{"resultCode":{"code":"100","message":"Change MSISDN Failed"},"result":null}`, true,
			resultcode.OutcomeOutcomeUnknown, resultcode.ClassProviderFault},
		{"direct 100 without a message is still the failure", `{"resultCode":{"code":"100"},"result":null}`, true,
			resultcode.OutcomeOutcomeUnknown, resultcode.ClassProviderFault},
		{"callback 100 without a message stays success", `{"subscriber":{"result":[{"result":"100"}]}}`, true,
			resultcode.OutcomeSuccess, resultcode.ClassSuccess},
		{"direct 00 is success", `{"resultCode":{"code":"00","message":"Success"},"result":{}}`, true,
			resultcode.OutcomeSuccess, resultcode.ClassSuccess},
		{"unknown plan is a refusal", `{"resultCode":{"code":"109","message":"Plan Code is not valid."}}`, true,
			resultcode.OutcomeProviderRejected, resultcode.ClassBusinessRejection},
		{"one code, second meaning", `{"resultCode":{"code":"125","message":"Invalid Language Value"}}`, true,
			resultcode.OutcomeProviderRejected, resultcode.ClassBusinessRejection},
		{"request limit", `{"resultCode":{"code":"176","message":"Subscriber request limit reached."}}`, true,
			resultcode.OutcomeProviderRejected, resultcode.ClassRateLimited},
		{"observed 105", `{"resultCode":"105","message":"subscriber is not valid"}`, false,
			resultcode.OutcomeProviderRejected, resultcode.ClassBusinessRejection},
		{"invalid MSISDN on activation", `{"result":[{"result":"GENS-0013","resultMsg":"Invalid MSISDN"}]}`, true,
			resultcode.OutcomeProviderRejected, resultcode.ClassBusinessRejection},
		{"auto-added SLO is only a warning", `{"result":[{"result":"100"},{"result":"GENS-0322","resultMsg":"SLO is auto added for WFC"}]}`, true,
			resultcode.OutcomeSuccess, resultcode.ClassSuccess},
		{"incompatible product is a refusal", `{"result":[{"result":"GENS-0322","resultMsg":"Product cannot be added as it is not compatible with the base product"}]}`, true,
			resultcode.OutcomeProviderRejected, resultcode.ClassBusinessRejection},
		{"T-Mobile timeout on a write is unknown", `{"result":[{"result":"GENS-0403","resultMsg":"T-Mobile System Timed out. Please Retry"}]}`, true,
			resultcode.OutcomeOutcomeUnknown, resultcode.ClassTransient},
		{"T-Mobile quota is a refusal", `{"result":[{"result":"GENS-0403","resultMsg":"Due to high volume, please wait a few minutes and try again."}]}`, true,
			resultcode.OutcomeProviderRejected, resultcode.ClassRateLimited},
		{"IN provisioning fault on a write is unknown", `{"result":[{"result":"GENS-0292"}]}`, true,
			resultcode.OutcomeOutcomeUnknown, resultcode.ClassProviderFault},
		{"subscriber busy", `{"result":[{"result":"GENS-0054"}]}`, true,
			resultcode.OutcomeProviderRejected, resultcode.ClassInProgressConflict},
		{"port needs the OSP account number", `{"subscriber":{"result":[{"result":"GENS-0047","resultMsg":"8A-ACCOUNT_NUM_REQ_OR_INCORRECT","status":"ResolutionRequired"}]}}`, true,
			resultcode.OutcomeProviderRejected, resultcode.ClassBusinessRejection},
		{"port delayed by OSP outage is pending", `{"subscriber":{"result":[{"result":"GENS-0047","resultMsg":"6H-SYSTEM_OUTAGES"}]}}`, true,
			resultcode.OutcomePending, resultcode.ClassPending},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			results, ok := ExtractResults([]byte(tc.body))
			if !ok {
				t.Fatal("body did not decode")
			}
			got := resultcode.Interpret(200, results, tc.mutates, lookup)
			if got.Outcome != tc.outcome || got.Class != tc.class {
				t.Fatalf("got %s/%s, want %s/%s (%+v)", got.Outcome, got.Class, tc.outcome, tc.class, got)
			}
			if got.Class != resultcode.ClassSuccess && got.Class != resultcode.ClassPending && got.ActionToFix == "" {
				t.Fatalf("a refusal must tell the operator what to do: %+v", got)
			}
		})
	}
}

// The rate-policy reference file must pass the policy validation, and every
// effect class it names must exist in the catalogue — a typo would make a
// policy silently match nothing.
func TestReferenceRatePoliciesAreValid(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "reference-data", "nexus", "rate-policies.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		RatePolicies []guardrail.RatePolicy `json:"rate_policies"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.RatePolicies) == 0 {
		t.Fatal("no policies")
	}
	effects := map[string]bool{guardrail.AppliesAnyWrite: true}
	for _, e := range Catalog() {
		effects[string(e.Effect)] = true
	}
	for _, p := range doc.RatePolicies {
		if err := p.Validate(); err != nil {
			t.Fatalf("%s: %v", p.PolicyName, err)
		}
		for _, a := range p.AppliesTo {
			if !effects[a] {
				t.Errorf("%s applies to %q, which no catalogued operation has", p.PolicyName, a)
			}
		}
	}
}
