package nexus

import (
	"net/http"
	"time"

	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	callbackUC "zoikonex/integration-ecosystem/internal/usecase/callback"
)

// CallbackParser lets the callback receiver read Nexus notifications without
// knowing their shapes. Hasher keys the subscriber identifiers it stores and
// publishes; nil keeps only their last four digits.
type CallbackParser struct {
	Hasher *guardrail.Hasher
}

// Parse reads one Nexus notification.
func (p CallbackParser) Parse(body []byte) (callbackUC.Parsed, error) {
	n, err := ParseNotification(body)
	if err != nil {
		return callbackUC.Parsed{}, err
	}
	parsed := callbackUC.Parsed{
		RequestType: n.RequestType, ProviderTransactionID: n.ProviderTransactionID, BatchID: n.BatchID,
		Known: n.Known(), EventName: n.EventName(), Results: n.Results,
		Stored: n.Stored(p.Hasher), EventPayload: n.EventPayload(p.Hasher),
	}
	if n.PortOut != nil {
		parsed.PortOut = &domcb.PortOutRequest{
			MSISDN: n.PortOut.MSISDN, ICCID: n.PortOut.ICCID, Name: n.PortOut.Name,
			AccountNumber: n.PortOut.AccountNumber, Password: n.PortOut.AccountPassword, ZIP: n.PortOut.ZIP,
		}
	}
	return parsed, nil
}

// Verify: MVNOC does not sign notifications; the URL secret and the source
// allowlist authenticate them.
func (CallbackParser) Verify(string, string, []byte) error { return nil }

func (CallbackParser) Ack(now time.Time) (int, []byte)   { return http.StatusOK, Ack(now) }
func (CallbackParser) PortOutAnswer(code string) []byte  { return PortOutAnswer(code) }
func (CallbackParser) ValidPortOutCode(code string) bool { return ValidPortOutCode(code) }
