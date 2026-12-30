package oncall

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/invocation"
	dom "zoikonex/integration-ecosystem/internal/domain/oncall"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
	"zoikonex/integration-ecosystem/internal/usecase/providergateway"
)

// carrier knows one line, on brand b2's connector.
type carrier struct {
	outcome string
	sent    []invocationUC.Request
}

func (*carrier) TextSenders(context.Context, string) ([]dom.TextSender, error) {
	return []dom.TextSender{{ConnectorID: "c1", BrandID: "b1", ServiceGrade: "1", Language: "ENGL"}, {ConnectorID: "c2", BrandID: "b2", ServiceGrade: "2", Language: "ENGL"}}, nil
}

func (*carrier) GetSubscriber(ctx context.Context, req *pc.SubscriberGetRequest) (*providergateway.Result, error) {
	if postgres.GetTenantID(ctx) != "t" || postgres.GetBrandID(ctx) != "b2" || req.Subscriber.MSISDN != "5005550001" {
		return nil, errors.New("no such line")
	}
	return &providergateway.Result{Response: &pc.SubscriberGetResponse{Subscriber: pc.SubscriberRef{ICCID: "8901"}}}, nil
}

func (c *carrier) Invoke(_ context.Context, r invocationUC.Request) (*invocationUC.Result, error) {
	c.sent = append(c.sent, r)
	return &invocationUC.Result{InvocationID: "i", Outcome: c.outcome}, nil
}

func TestCarrierTextsTheLineOnItsOwnConnector(t *testing.T) {
	c := &carrier{outcome: invocation.OutcomeSuccess}
	ref, err := NewCarrier(c, c, c).Send(context.Background(), "t", "+15005550001", "hello")
	if err != nil || ref != "i" || len(c.sent) != 1 || c.sent[0].ConnectorID != "c2" || c.sent[0].Operation != "nexus_notification_sms" {
		t.Fatalf("%q %v %+v", ref, err, c.sent)
	}
	var body map[string]string
	if err := json.Unmarshal(c.sent[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"msisdn": "5005550001", "iccid": "8901", "language": "ENGL", "message": "hello", "serviceGrade": "2"} {
		if body[k] != want {
			t.Errorf("%s = %q, want %q", k, body[k], want)
		}
	}
}

func TestCarrierRefusalAndSilenceAreToldApart(t *testing.T) {
	ctx := context.Background()
	c := &carrier{}
	if _, err := NewCarrier(c, c, c).Send(ctx, "t", "+15005550009", "x"); !errors.Is(err, dom.ErrRefused) || len(c.sent) != 0 {
		t.Fatalf("a number without a line: %v", err)
	}
	c.outcome = invocation.OutcomeTimeout
	if _, err := NewCarrier(c, c, c).Send(ctx, "t", "+15005550001", "x"); err == nil || errors.Is(err, dom.ErrRefused) {
		t.Fatalf("a timeout must stay unknown: %v", err)
	}
}
