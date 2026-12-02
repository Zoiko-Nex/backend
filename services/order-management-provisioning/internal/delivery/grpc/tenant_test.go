package grpc

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"zoikonex/order-management-provisioning/internal/delivery/grpc/pb"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	"zoikonex/order-management-provisioning/internal/domain/sim"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	ucorder "zoikonex/order-management-provisioning/internal/usecase/order"
	ucprov "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeAuth accepts exactly one token, "token-a", as tenant tn_a / brand br_a.
// Like the production authenticator, it ignores the x-tenant-id override for a
// non-platform principal.
func fakeAuth(_ context.Context, token, _, _ string) (string, string, error) {
	if token != "token-a" {
		return "", "", errors.New("signature invalid")
	}
	return "tn_a", "br_a", nil
}

func incoming(pairs ...string) context.Context {
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs(pairs...))
}

func withTenant(tenantID string) context.Context {
	ctx := context.WithValue(context.Background(), pgstore.TenantIDKey, tenantID)
	return context.WithValue(ctx, pgstore.BrandIDKey, "br_a")
}

func codeOf(err error) codes.Code { return status.Code(err) }

var getOrderInfo = &grpc.UnaryServerInfo{FullMethod: "/zoikonex.ordering.v1.OrderService/GetOrder"}

// ─── TenantInterceptor ────────────────────────────────────────────────────────

func TestTenantInterceptorRejectsCallsWithoutATrustedIdentity(t *testing.T) {
	cases := []struct {
		name string
		auth Authenticator
		ctx  context.Context
	}{
		{"no authenticator configured", nil, incoming("authorization", "Bearer token-a")},
		{"no metadata at all", fakeAuth, context.Background()},
		// The pre-fix behaviour: a bare x-tenant-id header was the tenant.
		{"x-tenant-id metadata without a token", fakeAuth, incoming("x-tenant-id", "tn_a")},
		{"not a bearer token", fakeAuth, incoming("authorization", "Basic dXNlcg==")},
		{"empty bearer token", fakeAuth, incoming("authorization", "Bearer   ")},
		{"token that does not verify", fakeAuth, incoming("authorization", "Bearer forged", "x-tenant-id", "tn_a")},
		{"principal without a tenant", func(context.Context, string, string, string) (string, string, error) {
			return "", "", nil
		}, incoming("authorization", "Bearer token-a")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			_, err := TenantInterceptor(tc.auth)(tc.ctx, nil, getOrderInfo, func(context.Context, any) (any, error) {
				called = true
				return nil, nil
			})
			if codeOf(err) != codes.Unauthenticated {
				t.Fatalf("expected Unauthenticated, got %v", err)
			}
			if called {
				t.Fatal("handler ran without an authenticated tenant")
			}
		})
	}
}

func TestTenantInterceptorTakesTheTenantFromThePrincipalNotMetadata(t *testing.T) {
	var gotTenant, gotBrand string
	ctx := incoming("authorization", "Bearer token-a", "x-tenant-id", "tn_b", "x-brand-id", "br_b")
	_, err := TenantInterceptor(fakeAuth)(ctx, nil, getOrderInfo, func(ctx context.Context, _ any) (any, error) {
		gotTenant, gotBrand = pgstore.GetTenantID(ctx), pgstore.GetBrandID(ctx)
		return nil, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotTenant != "tn_a" || gotBrand != "br_a" {
		t.Fatalf("expected the authenticated tn_a/br_a, got %q/%q", gotTenant, gotBrand)
	}
}

func TestTenantInterceptorLetsHealthChecksThrough(t *testing.T) {
	called := false
	info := &grpc.UnaryServerInfo{FullMethod: "/grpc.health.v1.Health/Check"}
	if _, err := TenantInterceptor(nil)(context.Background(), nil, info, func(context.Context, any) (any, error) {
		called = true
		return nil, nil
	}); err != nil || !called {
		t.Fatalf("health check refused: %v", err)
	}
}

// ─── Order handlers ───────────────────────────────────────────────────────────

// stubOrderUC records the tenant each call received. Methods not overridden
// panic via the nil embedded interface, which would fail the test loudly.
type stubOrderUC struct {
	ucorder.OrderUsecase
	tenants []string
	err     error
}

func (s *stubOrderUC) record(tenantID string) { s.tenants = append(s.tenants, tenantID) }

func (s *stubOrderUC) CreateOrder(_ context.Context, _, tenantID, brandID, _, _, _, _, _, _, _, _, _, _, _ string) (*order.Order, error) {
	s.record(tenantID + "/" + brandID)
	return &order.Order{OrderID: "ord_new", TenantID: tenantID}, s.err
}
func (s *stubOrderUC) GetOrder(_ context.Context, tenantID, orderID string) (*order.Order, error) {
	s.record(tenantID)
	if s.err != nil {
		return nil, s.err
	}
	return &order.Order{OrderID: orderID, TenantID: tenantID}, nil
}
func (s *stubOrderUC) CancelOrder(_ context.Context, tenantID, _, _ string) error {
	s.record(tenantID)
	return s.err
}
func (s *stubOrderUC) AddOrderItem(_ context.Context, tenantID, _, orderID, _, _, _, _, _, _ string, _ int, _ int64) (*orderitem.OrderItem, error) {
	s.record(tenantID)
	if s.err != nil {
		return nil, s.err
	}
	return &orderitem.OrderItem{OrderItemID: "item_new", OrderID: orderID, TenantID: tenantID}, nil
}
func (s *stubOrderUC) ListOrderItems(_ context.Context, tenantID, _ string) ([]*orderitem.OrderItem, error) {
	s.record(tenantID)
	return nil, s.err
}

func TestOrderHandlersRefuseWithoutAnAuthenticatedTenant(t *testing.T) {
	uc := &stubOrderUC{}
	srv := NewOrderGRPCServer(uc, quiet)
	ctx := context.Background() // no interceptor ran

	calls := map[string]func() error{
		"CreateOrder": func() error { _, err := srv.CreateOrder(ctx, &pb.CreateOrderRequest{TenantId: "tn_a"}); return err },
		"GetOrder": func() error {
			_, err := srv.GetOrder(ctx, &pb.GetOrderRequest{TenantId: "tn_a", OrderId: "o"})
			return err
		},
		"UpdateOrder": func() error {
			_, err := srv.UpdateOrder(ctx, &pb.UpdateOrderRequest{TenantId: "tn_a", OrderId: "o", Action: "CANCEL"})
			return err
		},
		"AddOrderItem": func() error {
			_, err := srv.AddOrderItem(ctx, &pb.AddOrderItemRequest{TenantId: "tn_a", OrderId: "o"})
			return err
		},
		"ListOrderItems": func() error { _, err := srv.ListOrderItems(ctx, &pb.ListOrderItemsRequest{OrderId: "o"}); return err },
	}
	for name, call := range calls {
		if err := call(); codeOf(err) != codes.Unauthenticated {
			t.Errorf("%s: expected Unauthenticated, got %v", name, err)
		}
	}
	if len(uc.tenants) != 0 {
		t.Fatalf("usecase reached without an authenticated tenant: %v", uc.tenants)
	}
}

func TestOrderHandlersRejectAMismatchedBodyTenant(t *testing.T) {
	uc := &stubOrderUC{}
	srv := NewOrderGRPCServer(uc, quiet)
	ctx := withTenant("tn_a")

	calls := map[string]func() error{
		"CreateOrder": func() error { _, err := srv.CreateOrder(ctx, &pb.CreateOrderRequest{TenantId: "tn_b"}); return err },
		"GetOrder": func() error {
			_, err := srv.GetOrder(ctx, &pb.GetOrderRequest{TenantId: "tn_b", OrderId: "o"})
			return err
		},
		"UpdateOrder": func() error {
			_, err := srv.UpdateOrder(ctx, &pb.UpdateOrderRequest{TenantId: "tn_b", OrderId: "o", Action: "CANCEL"})
			return err
		},
		"AddOrderItem": func() error {
			_, err := srv.AddOrderItem(ctx, &pb.AddOrderItemRequest{TenantId: "tn_b", OrderId: "o"})
			return err
		},
	}
	for name, call := range calls {
		if err := call(); codeOf(err) != codes.PermissionDenied {
			t.Errorf("%s: expected PermissionDenied, got %v", name, err)
		}
	}
	if len(uc.tenants) != 0 {
		t.Fatalf("usecase reached with a mismatched tenant: %v", uc.tenants)
	}
}

func TestOrderHandlersUseTheAuthenticatedTenantForSameTenantCalls(t *testing.T) {
	uc := &stubOrderUC{}
	srv := NewOrderGRPCServer(uc, quiet)
	ctx := withTenant("tn_a")

	if _, err := srv.CreateOrder(ctx, &pb.CreateOrderRequest{BrandId: "br_other"}); err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}
	if _, err := srv.GetOrder(ctx, &pb.GetOrderRequest{TenantId: "tn_a", OrderId: "o"}); err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if _, err := srv.GetOrder(ctx, &pb.GetOrderRequest{TenantId: "ten_tn_a", OrderId: "o"}); err != nil {
		t.Fatalf("GetOrder with display-prefixed tenant: %v", err)
	}
	if _, err := srv.AddOrderItem(ctx, &pb.AddOrderItemRequest{OrderId: "o"}); err != nil {
		t.Fatalf("AddOrderItem: %v", err)
	}
	if _, err := srv.ListOrderItems(ctx, &pb.ListOrderItemsRequest{OrderId: "o"}); err != nil {
		t.Fatalf("ListOrderItems: %v", err)
	}
	want := []string{"tn_a/br_a", "tn_a", "tn_a", "tn_a", "tn_a"}
	if len(uc.tenants) != len(want) {
		t.Fatalf("expected %v, got %v", want, uc.tenants)
	}
	for i := range want {
		if uc.tenants[i] != want[i] {
			t.Fatalf("call %d: expected tenant %q, got %q (all: %v)", i, want[i], uc.tenants[i], uc.tenants)
		}
	}
}

func TestOrderItemHandlersMapCrossTenantToNotFound(t *testing.T) {
	srv := NewOrderGRPCServer(&stubOrderUC{err: ucorder.ErrOrderNotFound}, quiet)
	ctx := withTenant("tn_b")

	if _, err := srv.AddOrderItem(ctx, &pb.AddOrderItemRequest{OrderId: "ord_a"}); codeOf(err) != codes.NotFound {
		t.Errorf("AddOrderItem: expected NotFound, got %v", err)
	}
	if _, err := srv.ListOrderItems(ctx, &pb.ListOrderItemsRequest{OrderId: "ord_a"}); codeOf(err) != codes.NotFound {
		t.Errorf("ListOrderItems: expected NotFound, got %v", err)
	}
}

// Interceptor and handler together, the way the server composes them: a forged
// x-tenant-id header and body tenant cannot redirect an authenticated call to
// another tenant, and a call carrying only x-tenant-id never reaches the usecase.
func TestInterceptorAndHandlerTogetherDoNotTrustMetadataOrBody(t *testing.T) {
	uc := &stubOrderUC{}
	srv := NewOrderGRPCServer(uc, quiet)
	chain := ChainUnaryInterceptors(RecoveryInterceptor(quiet), TenantInterceptor(fakeAuth))
	invoke := func(ctx context.Context, req *pb.GetOrderRequest) error {
		_, err := chain(ctx, req, getOrderInfo, func(ctx context.Context, r any) (any, error) {
			return srv.GetOrder(ctx, r.(*pb.GetOrderRequest))
		})
		return err
	}

	if err := invoke(incoming("x-tenant-id", "tn_b"), &pb.GetOrderRequest{TenantId: "tn_b", OrderId: "ord_b"}); codeOf(err) != codes.Unauthenticated {
		t.Fatalf("metadata-only call: expected Unauthenticated, got %v", err)
	}
	authed := incoming("authorization", "Bearer token-a", "x-tenant-id", "tn_b")
	if err := invoke(authed, &pb.GetOrderRequest{TenantId: "tn_b", OrderId: "ord_b"}); codeOf(err) != codes.PermissionDenied {
		t.Fatalf("tenant A asking for tenant B: expected PermissionDenied, got %v", err)
	}
	if len(uc.tenants) != 0 {
		t.Fatalf("usecase reached: %v", uc.tenants)
	}
	if err := invoke(authed, &pb.GetOrderRequest{OrderId: "ord_a"}); err != nil {
		t.Fatalf("same-tenant call: %v", err)
	}
	if len(uc.tenants) != 1 || uc.tenants[0] != "tn_a" {
		t.Fatalf("expected the usecase to see tn_a, got %v", uc.tenants)
	}
}

// ─── Provisioning and SIM handlers (same flaw, same fix) ──────────────────────

type stubProvUC struct {
	ucprov.ProvisioningUsecase
	tenants []string
}

func (s *stubProvUC) GetProvisioningRecord(_ context.Context, tenantID, id string) (*provisioning.ProvisioningRecord, error) {
	s.tenants = append(s.tenants, tenantID)
	return &provisioning.ProvisioningRecord{ProvisioningID: id, TenantID: tenantID}, nil
}
func (s *stubProvUC) GetSIM(_ context.Context, tenantID, id string) (*sim.SIMRecord, error) {
	s.tenants = append(s.tenants, tenantID)
	return &sim.SIMRecord{SIMID: id, TenantID: tenantID}, nil
}

func TestProvisioningAndSIMHandlersUseTheAuthenticatedTenant(t *testing.T) {
	uc := &stubProvUC{}
	prov := NewProvisioningGRPCServer(uc, quiet)
	sims := NewSIMGRPCServer(uc, quiet)
	ctx := withTenant("tn_a")

	if _, err := prov.GetProvisioning(ctx, &pb.GetProvisioningRequest{TenantId: "tn_b", ProvisioningId: "p"}); codeOf(err) != codes.PermissionDenied {
		t.Errorf("GetProvisioning mismatched: expected PermissionDenied, got %v", err)
	}
	if _, err := sims.GetSIM(ctx, &pb.GetSIMRequest{TenantId: "tn_b", SimId: "s"}); codeOf(err) != codes.PermissionDenied {
		t.Errorf("GetSIM mismatched: expected PermissionDenied, got %v", err)
	}
	if _, err := prov.GetProvisioning(context.Background(), &pb.GetProvisioningRequest{ProvisioningId: "p"}); codeOf(err) != codes.Unauthenticated {
		t.Errorf("GetProvisioning without identity: expected Unauthenticated, got %v", err)
	}
	if len(uc.tenants) != 0 {
		t.Fatalf("usecase reached on a refused call: %v", uc.tenants)
	}

	if _, err := prov.GetProvisioning(ctx, &pb.GetProvisioningRequest{ProvisioningId: "p"}); err != nil {
		t.Fatalf("GetProvisioning same-tenant: %v", err)
	}
	if _, err := sims.GetSIM(ctx, &pb.GetSIMRequest{TenantId: "tn_a", SimId: "s"}); err != nil {
		t.Fatalf("GetSIM same-tenant: %v", err)
	}
	if len(uc.tenants) != 2 || uc.tenants[0] != "tn_a" || uc.tenants[1] != "tn_a" {
		t.Fatalf("expected tn_a for both, got %v", uc.tenants)
	}
}

func TestGRPCErrorMappingForProvisioningOwnership(t *testing.T) {
	cases := map[error]codes.Code{
		ucprov.ErrOrderNotFound:      codes.NotFound,
		ucprov.ErrOrderPartyMismatch: codes.FailedPrecondition,
		ucprov.ErrMissingTenant:      codes.Unauthenticated,
		// SIM ASSIGN without an order (its parties cannot be validated).
		ucprov.ErrSIMAssignmentRequiresOrder: codes.InvalidArgument,
	}
	for err, want := range cases {
		if got := codeOf(grpcErr(err)); got != want {
			t.Errorf("%v: expected %s, got %s", err, want, got)
		}
	}
}

// A missing or failing subscriber-ownership source is Unavailable, distinct from
// a subscriber mismatch, and the lookup's own error text is not passed through.
func TestGRPCErrorMappingForSubscriberOwnershipUnavailable(t *testing.T) {
	for _, err := range []error{
		ucprov.ErrNoSubscriberOwnershipLookup,
		errors.Join(ucprov.ErrNoSubscriberOwnershipLookup, errors.New("dial tcp 10.0.0.9:443: secret-host")),
	} {
		got := grpcErr(err)
		if c := codeOf(got); c != codes.Unavailable {
			t.Errorf("%v: expected Unavailable, got %s", err, c)
		}
		if strings.Contains(got.Error(), "secret-host") {
			t.Errorf("lookup cause leaked: %v", got)
		}
	}
	for _, err := range []error{ucprov.ErrSubscriberNotOwned, ucprov.ErrSubscriberOrderMismatch} {
		if c := codeOf(grpcErr(err)); c == codes.Unavailable {
			t.Errorf("%v must not be reported as Unavailable", err)
		}
	}
}
