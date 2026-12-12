// Package referencedata ships each provider's reference documents (result-code
// registry, rate policies) inside the service binary.
//
// The documents used to reach a connector only by an operator uploading the
// JSON files from this repository. That made the data depend on someone having
// the repository checked out at the right revision, and on picking the right
// two files. Embedded, the data a running service applies is the data that
// version of the service was tested against (see the adapter packages'
// reference_data_test.go, which validate these same files).
//
// The files stay the source of truth: correct the data here, not in code.
package referencedata

import "embed"

//go:embed nexus/result-codes.json nexus/rate-policies.json
var files embed.FS

// Documents is one provider's reference set, as the raw JSON documents the
// import endpoints accept.
type Documents struct {
	ResultCodes  []byte
	RatePolicies []byte
}

// For returns the reference documents for a normalized provider name (the
// adapter's ProviderName), and false when the provider has none.
func For(provider string) (Documents, bool) {
	dir, ok := providers[provider]
	if !ok {
		return Documents{}, false
	}
	codes, err := files.ReadFile(dir + "/result-codes.json")
	if err != nil {
		return Documents{}, false
	}
	policies, err := files.ReadFile(dir + "/rate-policies.json")
	if err != nil {
		return Documents{}, false
	}
	return Documents{ResultCodes: codes, RatePolicies: policies}, true
}

// providers maps a normalized provider name to its directory. Adding a provider
// means adding its directory, its embed pattern above, and a line here.
var providers = map[string]string{
	"nexus": "nexus",
}
