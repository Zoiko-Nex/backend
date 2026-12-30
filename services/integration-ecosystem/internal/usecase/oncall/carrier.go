package oncall

import (
	"context"
	"errors"
	"fmt"
	"strings"

	domalert "zoikonex/integration-ecosystem/internal/domain/linealert"
	dom "zoikonex/integration-ecosystem/internal/domain/oncall"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	linealertUC "zoikonex/integration-ecosystem/internal/usecase/linealert"
	"zoikonex/integration-ecosystem/internal/usecase/providergateway"
)

// LineReader reads a line at the carrier.
type LineReader interface {
	GetSubscriber(ctx context.Context, req *pc.SubscriberGetRequest) (*providergateway.Result, error)
}

// SenderFinder finds the tenant's connectors that can send an admin SMS.
type SenderFinder interface {
	TextSenders(ctx context.Context, tenantID string) ([]dom.TextSender, error)
}

// Carrier texts staff through the tenant's own carrier (Nexus admin SMS), the
// way customers get line alerts. It reaches only lines on that carrier account.
type Carrier struct {
	senders SenderFinder
	lines   LineReader
	gateway linealertUC.Invoker
}

func NewCarrier(senders SenderFinder, lines LineReader, gateway linealertUC.Invoker) *Carrier {
	return &Carrier{senders: senders, lines: lines, gateway: gateway}
}

func (c *Carrier) Ready(ctx context.Context, tenantID string) (bool, error) {
	s, err := c.senders.TextSenders(ctx, tenantID)
	return len(s) > 0, err
}

// Send reads the SIM of the number at the moment of sending, because the
// carrier needs both and a person can change their SIM.
func (c *Carrier) Send(ctx context.Context, tenantID, to, body string) (string, error) {
	senders, err := c.senders.TextSenders(ctx, tenantID)
	if err != nil {
		return "", err
	}
	msisdn := strings.TrimPrefix(to, dom.USPrefix)
	for _, s := range senders {
		ctx := context.WithValue(context.WithValue(ctx, postgres.TenantIDKey, tenantID), postgres.BrandIDKey, s.BrandID)
		res, err := c.lines.GetSubscriber(ctx, &pc.SubscriberGetRequest{Subscriber: pc.SubscriberRef{MSISDN: msisdn}})
		if err != nil {
			continue
		}
		line, ok := res.Response.(*pc.SubscriberGetResponse)
		if !ok || line.Subscriber.ICCID == "" {
			continue
		}
		status, id, detail := linealertUC.SendSMS(ctx, c.gateway, s.ConnectorID, linealertUC.SMS{
			MSISDN: msisdn, ICCID: line.Subscriber.ICCID, Language: s.Language, Message: body, ServiceGrade: s.ServiceGrade})
		switch status {
		case domalert.StatusSent:
			return id, nil
		case domalert.StatusFailed:
			return id, fmt.Errorf("%w: %s", dom.ErrRefused, detail)
		}
		return id, errors.New(detail)
	}
	return "", fmt.Errorf("%w: the carrier gave no line for this number; it must be a line of this brand", dom.ErrRefused)
}
