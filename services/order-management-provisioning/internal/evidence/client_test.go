package evidence

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/encoding"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
)

// fakeLedger mirrors the Evidence Ledger's gRPC contract: method
// /zoikonex.evidence.v1.EvidenceService/Append, JSON-encoded messages with the
// ledger's json tags. It records what it received.
type appendRequest struct {
	TenantID        string `json:"tenant_id,omitempty"`
	AggregateType   string `json:"aggregate_type,omitempty"`
	AggregateID     string `json:"aggregate_id,omitempty"`
	ProducerService string `json:"producer_service,omitempty"`
	EventID         string `json:"event_id,omitempty"`
	PayloadJSON     string `json:"payload_json,omitempty"`
}

type appendResponse struct {
	EvidenceID    string `json:"evidence_id,omitempty"`
	ChainSequence int64  `json:"chain_sequence,omitempty"`
}

type fakeLedger struct{ got *appendRequest }

func (f *fakeLedger) desc() *grpc.ServiceDesc {
	return &grpc.ServiceDesc{
		ServiceName: "zoikonex.evidence.v1.EvidenceService",
		HandlerType: (*any)(nil),
		Methods: []grpc.MethodDesc{{
			MethodName: "Append",
			Handler: func(_ any, _ context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
				req := &appendRequest{}
				if err := dec(req); err != nil {
					return nil, err
				}
				f.got = req
				return &appendResponse{EvidenceID: "9a1b2c3d-0000-4000-8000-00000000e001", ChainSequence: 42}, nil
			},
		}},
	}
}

// The ledger server registers this codec globally (server.go init); do the
// same for the in-process fake server.
func init() { encoding.RegisterCodec(Codec{}) }

func TestDialOptionsSpeakTheLedgersJSONContract(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ledger := &fakeLedger{}
	srv := grpc.NewServer()
	srv.RegisterService(ledger.desc(), ledger)
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	opts := append(DialOptions(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	conn, err := grpc.NewClient(lis.Addr().String(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := evidenceclient.NewGRPCClient(conn)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := client.Append(ctx, &evidenceclient.AppendRequest{
		TenantID: "11111111-1111-4111-8111-111111111111", AggregateType: "ManualFulfilmentTask",
		AggregateID: "22222222-2222-4222-8222-222222222222", ProducerService: "order-management-provisioning",
		EventID: "33333333-3333-5333-8333-333333333333", Payload: map[string]any{"fact": "x"},
		DataResidencyRegion: "eu-west-2",
	})
	if err != nil {
		t.Fatalf("Append over the JSON codec failed: %v", err)
	}
	if resp.EvidenceID != "9a1b2c3d-0000-4000-8000-00000000e001" || resp.ChainSequence != 42 {
		t.Errorf("response = %+v", resp)
	}
	if ledger.got == nil || ledger.got.EventID != "33333333-3333-5333-8333-333333333333" ||
		ledger.got.ProducerService != "order-management-provisioning" {
		t.Fatalf("ledger received %+v", ledger.got)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(ledger.got.PayloadJSON), &payload); err != nil || payload["fact"] != "x" {
		t.Errorf("payload_json = %q", ledger.got.PayloadJSON)
	}
}
