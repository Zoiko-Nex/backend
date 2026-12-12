package http

import (
	"testing"

	"zoikonex/integration-ecosystem/internal/adapter/nexus"
	domgr "zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	referencedata "zoikonex/integration-ecosystem/reference-data"
)

// The shipped Nexus documents must survive exactly the path ApplyReferenceData
// takes: strict decoding, then the validation the result-code import and the
// rate-policy usecase apply. A document that fails here would fail for every
// operator who presses "Load defaults", so it fails the build instead.
func TestShippedNexusReferenceDataPassesTheApplyPath(t *testing.T) {
	docs, ok := referencedata.For(nexus.NormalizeProviderName("Nexus"))
	if !ok {
		t.Fatal("no reference data shipped for nexus")
	}

	var codes resultCodeDocument
	if err := decodeStrict(docs.ResultCodes, &codes); err != nil {
		t.Fatalf("result-codes.json does not decode strictly: %v", err)
	}
	req := codes.importRequest("c1", "tester")
	if len(req.Entries) == 0 {
		t.Fatal("no result codes in the shipped document")
	}
	for i := range req.Entries {
		req.Entries[i].IsActive = true
	}
	if err := resultcode.ValidateBatch(req.Entries); err != nil {
		t.Fatalf("the import would refuse the shipped result codes: %v", err)
	}
	for _, e := range req.Entries {
		if e.SourceDocument == "" || e.SourceVersion == "" {
			t.Fatalf("row %s has no provenance after the document's was applied", e.Code)
		}
	}

	var policies struct {
		RatePolicies []domgr.RatePolicy `json:"rate_policies"`
	}
	if err := decodeStrict(docs.RatePolicies, &policies); err != nil {
		t.Fatalf("rate-policies.json does not decode strictly: %v", err)
	}
	if len(policies.RatePolicies) == 0 {
		t.Fatal("no rate policies in the shipped document")
	}
	for i := range policies.RatePolicies {
		if err := policies.RatePolicies[i].Validate(); err != nil {
			t.Fatalf("rate policy %q would be refused: %v", policies.RatePolicies[i].PolicyName, err)
		}
	}
}

func TestDecodeStrictRefusesUnknownFieldsButAllowsComment(t *testing.T) {
	var into struct {
		A int `json:"a"`
	}
	if err := decodeStrict([]byte(`{"$comment":"for people","a":1}`), &into); err != nil || into.A != 1 {
		t.Fatalf("a $comment must be ignored: err=%v a=%d", err, into.A)
	}
	if err := decodeStrict([]byte(`{"a":1,"typo":2}`), &into); err == nil {
		t.Fatal("an unknown field must be refused, so a renamed key cannot be silently dropped")
	}
}

func TestImportRequestDoesNotMutateTheDocument(t *testing.T) {
	doc := resultCodeDocument{SourceDocument: "d", SourceVersion: "v", ResultCodes: []resultcode.Entry{{Code: "X"}}}
	_ = doc.importRequest("c1", "a")
	if doc.ResultCodes[0].SourceDocument != "" {
		t.Fatal("importRequest must copy rows, not fill provenance into the caller's document")
	}
}
