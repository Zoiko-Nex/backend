package grpc

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"zoikonex/order-management-provisioning/internal/customeraccount"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
)

func ChainUnaryInterceptors(interceptors ...grpc.UnaryServerInterceptor) grpc.UnaryServerInterceptor {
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

func RecoveryInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				logger.ErrorContext(ctx, "gRPC handler panic",
					slog.String("method", info.FullMethod),
					slog.String("panic", fmt.Sprintf("%v", r)),
					slog.String("stack", string(debug.Stack())),
				)
				err = status.Errorf(codes.Internal, "internal server error")
			}
		}()
		return handler(ctx, req)
	}
}

func LoggingInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		dur := time.Since(start)

		attrs := []any{
			slog.String("method", info.FullMethod),
			slog.Duration("duration", dur),
		}
		if err != nil {
			st, _ := status.FromError(err)
			attrs = append(attrs,
				slog.String("grpc_code", st.Code().String()),
				slog.String("error", err.Error()),
			)
			logger.ErrorContext(ctx, "gRPC request failed", attrs...)
		} else {
			logger.InfoContext(ctx, "gRPC request completed", attrs...)
		}
		return resp, err
	}
}

// Authenticator verifies a bearer token and returns the tenant and brand the call
// may act for. headerTenant/headerBrand are the raw x-tenant-id/x-brand-id
// metadata. An Authenticator must treat them as an override request only, honoured
// for a verified platform-level role, never as the tenant itself. Production
// wires httpDelivery.AuthenticateBearer (see cmd/server/main.go), so gRPC and HTTP
// apply one rule.
type Authenticator func(ctx context.Context, token, headerTenant, headerBrand string) (tenantID, brandID string, err error)
type TenantClaimResolver func(ctx context.Context, token string) (tenantID string, err error)

// SubjectResolver verifies a bearer token and returns its subject ("sub").
type SubjectResolver func(ctx context.Context, token string) (subject string, err error)

// ActorInterceptor binds the verified token subject as the acting identity
// (pgstore.ActorIDKey), so usecases record the real caller as updated_by
// rather than a service constant. Chain it after TenantInterceptor, which has
// already refused an unauthenticated call. It fails closed: a token whose
// subject cannot be resolved is rejected rather than recorded as nobody.
func ActorInterceptor(resolve SubjectResolver) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if info.FullMethod == "/grpc.health.v1.Health/Check" || resolve == nil {
			return handler(ctx, req)
		}
		md, _ := metadata.FromIncomingContext(ctx)
		token, ok := strings.CutPrefix(firstMD(md, "authorization"), "Bearer ")
		if !ok || strings.TrimSpace(token) == "" {
			return nil, status.Error(codes.Unauthenticated, "missing bearer token in authorization metadata")
		}
		subject, err := resolve(ctx, strings.TrimSpace(token))
		if err != nil || strings.TrimSpace(subject) == "" {
			return nil, status.Error(codes.Unauthenticated, "authentication failed")
		}
		return handler(pgstore.WithActorID(ctx, subject), req)
	}
}

// TenantInterceptor establishes the tenant for every RPC from an authenticated
// principal. It requires "authorization: Bearer <token>" metadata and takes the
// tenant only from auth. x-tenant-id metadata on its own carries no authority.
//
// It fails closed. With a nil Authenticator, no token, a token that does not
// verify, or no tenant, the call is rejected with Unauthenticated before any
// handler runs.
//
// Interceptors run only if the service handlers pass them through. The
// hand-written handlers in pb/order.pb.go previously discarded them (fixed in
// the same change).
func TenantInterceptor(auth Authenticator, tenantClaimResolvers ...TenantClaimResolver) grpc.UnaryServerInterceptor {
	bypass := map[string]bool{
		"/grpc.health.v1.Health/Check": true,
	}

	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		correlationID := firstMD(md, "x-correlation-id")

		if bypass[info.FullMethod] {
			return handler(context.WithValue(ctx, pgstore.CorrelationIDKey, correlationID), req)
		}

		if auth == nil {
			return nil, status.Error(codes.Unauthenticated, "gRPC authentication is not configured; request refused")
		}
		authz := firstMD(md, "authorization")
		token, ok := strings.CutPrefix(authz, "Bearer ")
		if !ok || strings.TrimSpace(token) == "" {
			return nil, status.Error(codes.Unauthenticated, "missing bearer token in authorization metadata")
		}
		tenantID, brandID, err := auth(ctx, strings.TrimSpace(token), firstMD(md, "x-tenant-id"), firstMD(md, "x-brand-id"))
		if err != nil {
			// The cause is not echoed: it can describe the token.
			return nil, status.Error(codes.Unauthenticated, "authentication failed")
		}
		if tenantID == "" {
			return nil, status.Error(codes.Unauthenticated, "authenticated principal has no tenant")
		}

		verifiedTenantID := tenantID
		if len(tenantClaimResolvers) > 0 {
			verifiedTenantID, err = tenantClaimResolvers[0](ctx, strings.TrimSpace(token))
			if err != nil || normalizeTenantID(verifiedTenantID) == "" {
				return nil, status.Error(codes.Unauthenticated, "authentication failed")
			}
		}
		newCtx := customeraccount.WithBearerToken(ctx, strings.TrimSpace(token))
		newCtx = customeraccount.WithVerifiedTenantID(newCtx, verifiedTenantID)
		newCtx = context.WithValue(newCtx, pgstore.TenantIDKey, tenantID)
		newCtx = context.WithValue(newCtx, pgstore.BrandIDKey, brandID)
		newCtx = context.WithValue(newCtx, pgstore.CorrelationIDKey, correlationID)

		return handler(newCtx, req)
	}
}

func normalizeTenantID(id string) string {
	return strings.TrimPrefix(id, "ten_")
}

func firstMD(md metadata.MD, key string) string {
	if ids := md.Get(key); len(ids) > 0 {
		return ids[0]
	}
	return ""
}

// authenticatedTenant returns the tenant TenantInterceptor established, checking
// any tenant_id the request body carries against it. The body tenant is never
// authoritative. Empty is accepted (the field is redundant); anything else must
// match, or the call is PermissionDenied. With no authenticated tenant on the
// context (e.g. a handler reached without the interceptor) the call is refused.
func authenticatedTenant(ctx context.Context, bodyTenant string) (string, error) {
	tenantID := pgstore.GetTenantID(ctx)
	if tenantID == "" {
		return "", status.Error(codes.Unauthenticated, "no authenticated tenant on this call")
	}
	if bodyTenant != "" && strings.TrimPrefix(bodyTenant, "ten_") != tenantID {
		return "", status.Error(codes.PermissionDenied, "tenant_id in the request does not match the authenticated tenant")
	}
	return tenantID, nil
}

// OrderAction names the permission an order RPC needs, matching the HTTP rule
// (backend #117): Get and List methods read ("order:read"), every other
// method writes ("order:write"). An unknown method is treated as a write.
func OrderAction(ctx context.Context) string {
	full, _ := grpc.Method(ctx)
	name := full[strings.LastIndex(full, "/")+1:]
	if strings.HasPrefix(name, "Get") || strings.HasPrefix(name, "List") {
		return "order:read"
	}
	return "order:write"
}
