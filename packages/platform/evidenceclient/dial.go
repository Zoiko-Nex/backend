// Dial connects a service to the Evidence Ledger.
//
// The ledger's gRPC server speaks JSON, not protobuf: its message types are
// hand-written structs and it registers a "json" codec (evidence-ledger
// internal/delivery/grpc/server.go). The platform client uses the same
// hand-written structs, so the connection must force the JSON codec too;
// with grpc's default proto codec every call fails to marshal. Every service
// must connect through Dial (moved here from order-management-provisioning).
package evidenceclient

import (
	"encoding/json"
	"fmt"

	"google.golang.org/grpc"

	"github.com/zoiko/zoikonex/packages/platform/tlsconf"
)

// Codec is the JSON codec the Evidence Ledger expects. Its name selects the
// server's codec via the gRPC content-subtype ("application/grpc+json").
type Codec struct{}

func (Codec) Marshal(v any) ([]byte, error)      { return json.Marshal(v) }
func (Codec) Unmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }
func (Codec) Name() string                       { return "json" }

// DialOptions are the client options the Evidence Ledger requires, apart from
// transport credentials.
func DialOptions() []grpc.DialOption {
	return []grpc.DialOption{grpc.WithDefaultCallOptions(grpc.ForceCodec(Codec{}))}
}

// Dial connects to the Evidence Ledger at addr with mTLS from the standard
// GRPC_CLIENT_CERT_FILE/GRPC_CLIENT_KEY_FILE environment (tlsconf), as the
// payments service does.
func Dial(addr string) (Client, *grpc.ClientConn, error) {
	creds, err := tlsconf.EnvClientConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("evidence ledger TLS: %w", err)
	}
	opts := append(DialOptions(), grpc.WithTransportCredentials(creds))
	conn, err := grpc.NewClient(addr, opts...)
	if err != nil {
		return nil, nil, fmt.Errorf("evidence ledger dial %s: %w", addr, err)
	}
	return NewGRPCClient(conn), conn, nil
}
