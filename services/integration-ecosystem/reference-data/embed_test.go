package referencedata

import (
	"encoding/json"
	"testing"
)

func TestEveryProviderHasBothDocumentsAsJSON(t *testing.T) {
	for provider := range providers {
		docs, ok := For(provider)
		if !ok {
			t.Fatalf("%s: reference documents are not embedded", provider)
		}
		var codes struct {
			ResultCodes []json.RawMessage `json:"result_codes"`
		}
		if err := json.Unmarshal(docs.ResultCodes, &codes); err != nil || len(codes.ResultCodes) == 0 {
			t.Errorf("%s: result-codes.json has no result_codes (err=%v)", provider, err)
		}
		var policies struct {
			RatePolicies []json.RawMessage `json:"rate_policies"`
		}
		if err := json.Unmarshal(docs.RatePolicies, &policies); err != nil || len(policies.RatePolicies) == 0 {
			t.Errorf("%s: rate-policies.json has no rate_policies (err=%v)", provider, err)
		}
	}
}

func TestUnknownProviderHasNoDocuments(t *testing.T) {
	if _, ok := For("not-a-provider"); ok {
		t.Fatal("an unknown provider must report no reference data")
	}
}
