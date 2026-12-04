// Package grpc implements the gRPC delivery layer for the Evidence Ledger service.
// Port: 50056 (internal service-to-service only — not exposed externally).
//
// Producing services (billing-invoice, payments, etc.) call Append before writing
// their outbox event, then store the returned evidence_id on their aggregate (ZN-ADR-012).
//
// Encoding: JSON codec (content-type: application/grpc+json).
// The hand-written pb structs use json tags; proto codec is not used.
package grpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/zoiko/zoikonex/packages/platform/tlsconf"

	"zoikonex/evidence-ledger/internal/delivery/grpc/pb"
	"zoikonex/evidence-ledger/internal/domain/evidence"
	"zoikonex/evidence-ledger/internal/usecase"
)

// jsonCodec lets gRPC encode/decode messages as JSON instead of protobuf.
// Registered globally so both the server and any in-process test client can use it.
type jsonCodec struct{}

func (jsonCodec) Marshal(v any) ([]byte, error)     { return json.Marshal(v) }
func (jsonCodec) Unmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }
func (jsonCodec) Name() string                       { return "json" }

func init() {
	encoding.RegisterCodec(jsonCodec{})
}

// GRPCServer wraps the gRPC server and manages its lifecycle.
type GRPCServer struct {
	server *grpc.Server
	addr   string
	logger *slog.Logger
}

// NewGRPCServer builds the gRPC server, registers the Evidence service, and wires interceptors.
func NewGRPCServer(addr string, logger *slog.Logger, appendUC *usecase.AppendUseCase, verifyUC *usecase.VerifyUseCase) *GRPCServer {
	creds, err := tlsconf.EnvServerConfig()
	if err != nil {
		panic(fmt.Sprintf("failed to load gRPC server TLS config: %v", err))
	}
	chain := chainInterceptors(
		recoveryInterceptor(logger),
		loggingInterceptor(logger),
	)
	srv := grpc.NewServer(
		grpc.UnaryInterceptor(chain),
		grpc.Creds(creds),
	)
	pb.RegisterEvidenceServiceServer(srv, &evidenceServer{
		logger:   logger,
		appendUC: appendUC,
		verifyUC: verifyUC,
	})
	return &GRPCServer{server: srv, addr: addr, logger: logger}
}

// Start opens the TCP listener and blocks serving gRPC requests.
func (s *GRPCServer) Start() error {
	lis, err := net.Listen("tcp", s.addr)
	if err != nil {
		return fmt.Errorf("evidence-ledger gRPC listen %s: %w", s.addr, err)
	}
	s.logger.Info("Evidence Ledger gRPC server listening", slog.String("addr", s.addr))
	return s.server.Serve(lis)
}

// Shutdown gracefully stops the gRPC server.
func (s *GRPCServer) Shutdown() {
	s.logger.Info("Stopping Evidence Ledger gRPC server...")
	s.server.GracefulStop()
}

// ── Handler implementation ────────────────────────────────────────────────────

type evidenceServer struct {
	logger   *slog.Logger
	appendUC *usecase.AppendUseCase
	verifyUC *usecase.VerifyUseCase
}

// Append records a new evidence entry. Called by producing services before outbox write.
func (s *evidenceServer) Append(ctx context.Context, req *pb.AppendRequest) (*pb.AppendResponse, error) {
	if req.TenantID == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if req.AggregateType == "" {
		return nil, status.Error(codes.InvalidArgument, "aggregate_type is required")
	}
	if req.AggregateID == "" {
		return nil, status.Error(codes.InvalidArgument, "aggregate_id is required")
	}
	if req.ProducerService == "" {
		return nil, status.Error(codes.InvalidArgument, "producer_service is required")
	}
	if req.PayloadJSON == "" {
		return nil, status.Error(codes.InvalidArgument, "payload_json is required")
	}

	// Unmarshal payload_json into interface{} for the use case.
	var payload interface{}
	if err := json.Unmarshal([]byte(req.PayloadJSON), &payload); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "payload_json is not valid JSON: %v", err)
	}

	occurredAt := req.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	}
	region := req.DataResidencyRegion
	if region == "" {
		region = "us-east-1"
	}

	out, err := s.appendUC.Execute(ctx, &usecase.AppendInput{
		TenantID:            req.TenantID,
		BrandID:             req.BrandID,
		AggregateType:       req.AggregateType,
		AggregateID:         req.AggregateID,
		ProducerService:     req.ProducerService,
		EventID:             req.EventID,
		OccurredAt:          occurredAt,
		JurisdictionCode:    req.JurisdictionCode,
		DataResidencyRegion: region,
		PolicyVersionID:     req.PolicyVersionID,
		CorrelationID:       req.CorrelationID,
		CausationID:         req.CausationID,
		Payload:             payload,
	})
	if err != nil {
		s.logger.Error("gRPC Append failed", slog.String("error", err.Error()))
		if errors.Is(err, evidence.ErrEventIDConflict) {
			return nil, status.Error(codes.AlreadyExists, evidence.ErrEventIDConflict.Error())
		}
		return nil, status.Errorf(codes.Internal, "append failed: %v", err)
	}

	return &pb.AppendResponse{
		EvidenceID:    out.EvidenceID,
		ChainSequence: out.ChainSequence,
		PayloadHash:   out.PayloadHash,
		RecordedAt:    out.RecordedAt,
	}, nil
}

// Verify checks the cryptographic integrity of a specific evidence record.
func (s *evidenceServer) Verify(ctx context.Context, req *pb.VerifyRequest) (*pb.VerifyResponse, error) {
	if req.TenantID == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if req.EvidenceID == "" {
		return nil, status.Error(codes.InvalidArgument, "evidence_id is required")
	}

	out, err := s.verifyUC.VerifySingle(ctx, req.TenantID, req.EvidenceID)
	if err != nil {
		s.logger.Error("gRPC Verify failed", slog.String("error", err.Error()))
		return nil, status.Errorf(codes.Internal, "verify failed: %v", err)
	}
	if out == nil {
		return nil, status.Error(codes.NotFound, "evidence record not found")
	}


	return &pb.VerifyResponse{
		EvidenceID:     out.EvidenceID,
		ChainSequence:  out.ChainSequence,
		Valid:          out.Valid,
		HashValid:      out.HashValid,
		ChainValid:     out.ChainValid,
		SignatureValid: out.SignatureValid,
		FailureReason:  out.FailureReason,
	}, nil
}

// ── Interceptors ──────────────────────────────────────────────────────────────

func chainInterceptors(interceptors ...grpc.UnaryServerInterceptor) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		chain := handler
		for i := len(interceptors) - 1; i >= 0; i-- {
			ic := interceptors[i]
			next := chain
			chain = func(ctx context.Context, req any) (any, error) {
				return ic(ctx, req, info, next)
			}
		}
		return chain(ctx, req)
	}
}

func loggingInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		attrs := []any{
			slog.String("method", info.FullMethod),
			slog.Duration("duration", time.Since(start)),
		}
		corrID := correlationIDFromMD(ctx)
		if corrID != "" {
			attrs = append(attrs, slog.String("correlation_id", corrID))
		}
		if err != nil {
			attrs = append(attrs, slog.String("error", err.Error()))
			logger.ErrorContext(ctx, "gRPC request failed", attrs...)
		} else {
			logger.InfoContext(ctx, "gRPC request completed", attrs...)
		}
		return resp, err
	}
}

func recoveryInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				logger.ErrorContext(ctx, "gRPC handler panic",
					slog.String("method", info.FullMethod),
					slog.String("panic", fmt.Sprintf("%v", r)),
				)
				err = status.Errorf(codes.Internal, "internal server error")
			}
		}()
		return handler(ctx, req)
	}
}

func correlationIDFromMD(ctx context.Context) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	vals := md.Get("x-correlation-id")
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}
