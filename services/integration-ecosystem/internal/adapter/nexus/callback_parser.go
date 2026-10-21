package nexus

import (
	"time"

	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
	callbackUC "zoikonex/integration-ecosystem/internal/usecase/callback"
)

// CallbackParser lets the callback receiver read Nexus notifications without
// knowing their shapes.
type CallbackParser struct{}

// Parse reads one Nexus notification.
func (CallbackParser) Parse(body []byte) (callbackUC.Parsed, error) {
	n, err := ParseNotification(body)
	if err != nil {
		return callbackUC.Parsed{}, err
	}
	p := callbackUC.Parsed{
		RequestType: n.RequestType, ProviderTransactionID: n.ProviderTransactionID, BatchID: n.BatchID,
		Known: n.Known(), EventName: n.EventName(), Results: n.Results,
		Stored: n.Stored(), EventPayload: n.EventPayload(),
	}
	if n.PortOut != nil {
		p.PortOut = &domcb.PortOutRequest{
			MSISDN: n.PortOut.MSISDN, ICCID: n.PortOut.ICCID, Name: n.PortOut.Name,
			AccountNumber: n.PortOut.AccountNumber, Password: n.PortOut.AccountPassword, ZIP: n.PortOut.ZIP,
		}
	}
	return p, nil
}

func (CallbackParser) Ack(now time.Time) []byte          { return Ack(now) }
func (CallbackParser) PortOutAnswer(code string) []byte  { return PortOutAnswer(code) }
func (CallbackParser) ValidPortOutCode(code string) bool { return ValidPortOutCode(code) }
