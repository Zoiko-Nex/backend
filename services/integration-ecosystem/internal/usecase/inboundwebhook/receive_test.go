package inboundwebhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	domin "zoikonex/integration-ecosystem/internal/domain/inboundwebhook"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
)

const (
	secret     = "whsec_endpoint_specific_secret_value"
	connID     = "11111111-1111-1111-1111-111111111111"
	tenantA    = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	tenantB    = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	endpointID = "ee000000-0000-0000-0000-000000000001"
)

func sign(ts time.Time, body []byte) string {
	t := strconv.FormatInt(ts.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(t + "."))
	mac.Write(body)
	return "t=" + t + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

func newUsecase(repo *fakeRepo) *Usecase {
	return New(repo, sealerStub{}, repo, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func dedicatedRepo() *fakeRepo {
	return &fakeRepo{
		endpoint: domin.Endpoint{
			EndpointID:       endpointID,
			ConnectionID:     connID,
			TenantID:         tenantA,
			ProviderName:     "stripe",
			Scheme:           domin.SchemeStripeV1,
			SignatureHeader:  "Stripe-Signature",
			ToleranceSeconds: 300,
			Mode:             domin.ModeDedicatedTenant,
		},
	}
}

// TestVerifiedWebhookIsRecordedThenPublished is the INT-WHK-007 ordering: the
// receipt is durable before anything downstream can act on it, and business
// processing runs from the outbox rather than on the request goroutine.
func TestVerifiedWebhookIsRecordedThenPublished(t *testing.T) {
	repo := dedicatedRepo()
	uc := newUsecase(repo)
	body := []byte(`{"id":"evt_1","type":"payment_intent.succeeded"}`)
	now := time.Now()

	out, err := uc.Receive(context.Background(), Request{
		ConnectionID: connID, Environment: "PRODUCTION",
		RawBody: body, SignatureHeader: sign(now, body), ReceivedAt: now,
	})
	if err != nil {
		t.Fatalf("a correctly signed webhook was refused: %v", err)
	}
	if out.TenantID != tenantA {
		t.Fatalf("want the connection's bound tenant, got %q", out.TenantID)
	}

	if len(repo.events) != 1 {
		t.Fatalf("want 1 recorded receipt, got %d", len(repo.events))
	}
	if repo.events[0].ProviderEventID != "evt_1" {
		t.Errorf("provider event id not carried onto the receipt: %q", repo.events[0].ProviderEventID)
	}
	if len(repo.published) != 1 {
		t.Fatalf("want 1 outbox message, got %d", len(repo.published))
	}
	if repo.published[0].EventType != "integration.webhook.received.v1" {
		t.Errorf("unexpected event type %q", repo.published[0].EventType)
	}
	if len(repo.quarantined) != 0 {
		t.Errorf("a valid webhook was quarantined")
	}
}

// TestOutboxCarriesNoProviderPayload is INT-ARC-002: provider-shaped fields do
// not leak onto the backbone. The consuming adapter reads the stored payload and
// maps it through its own ACL.
func TestOutboxCarriesNoProviderPayload(t *testing.T) {
	repo := dedicatedRepo()
	uc := newUsecase(repo)
	body := []byte(`{"id":"evt_2","type":"charge.refunded","card_last4":"4242"}`)
	now := time.Now()

	if _, err := uc.Receive(context.Background(), Request{
		ConnectionID: connID, RawBody: body, SignatureHeader: sign(now, body), ReceivedAt: now,
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if strings.Contains(repo.published[0].PayloadJSON, "4242") {
		t.Fatal("the provider's payload was copied onto the canonical event")
	}
	if !strings.Contains(repo.published[0].PayloadJSON, "evt_2") {
		t.Error("the event carries no reference back to the provider event")
	}
}

// TestBadSignatureQuarantinesAndPublishesNothing is INT-WHK-003: a signature
// failure is a security signal, not a DLQ record an operator might replay.
func TestBadSignatureQuarantinesAndPublishesNothing(t *testing.T) {
	repo := dedicatedRepo()
	uc := newUsecase(repo)
	body := []byte(`{"id":"evt_forged","type":"payment_intent.succeeded"}`)
	now := time.Now()

	_, err := uc.Receive(context.Background(), Request{
		ConnectionID: connID, RawBody: body,
		SignatureHeader: "t=" + strconv.FormatInt(now.Unix(), 10) + ",v1=deadbeef",
		ReceivedAt:      now,
	})

	var rejection *Rejection
	if !errors.As(err, &rejection) || rejection.Status != 401 {
		t.Fatalf("want a 401 rejection, got %v", err)
	}
	if len(repo.events) != 0 || len(repo.published) != 0 {
		t.Fatal("an unverified webhook was recorded or published")
	}
	if len(repo.quarantined) != 1 {
		t.Fatalf("want 1 quarantine record, got %d", len(repo.quarantined))
	}
	q := repo.quarantined[0]
	if q.ReasonCode != "SECURITY_FAILURE" {
		t.Errorf("want SECURITY_FAILURE, got %s", q.ReasonCode)
	}
	if q.TenantID != "" {
		t.Errorf("an unverified message was attributed to tenant %q", q.TenantID)
	}
}

// TestQuarantineStoresADigestNotThePayload is INT-DPR-003: the refused body is
// unauthenticated input of unknown provenance and is not retained.
func TestQuarantineStoresADigestNotThePayload(t *testing.T) {
	repo := dedicatedRepo()
	uc := newUsecase(repo)
	body := []byte(`{"id":"evt_pii","email":"someone@example.com"}`)
	now := time.Now()

	_, _ = uc.Receive(context.Background(), Request{
		ConnectionID: connID, RawBody: body, SignatureHeader: "t=1,v1=bad", ReceivedAt: now,
	})

	q := repo.quarantined[0]
	if strings.Contains(q.PayloadRef, "example.com") || strings.Contains(q.Description, "example.com") {
		t.Fatal("the refused payload was retained on the quarantine record")
	}
	if !strings.HasPrefix(q.PayloadRef, "sha256:") {
		t.Errorf("want a digest reference, got %q", q.PayloadRef)
	}
}

// TestPayloadTenantClaimCannotOverrideTheBinding is the regression test for the
// receiver this replaces, which took the tenant from the body.
func TestPayloadTenantClaimCannotOverrideTheBinding(t *testing.T) {
	repo := dedicatedRepo() // bound to tenantA
	uc := newUsecase(repo)
	body := []byte(`{"id":"evt_3","type":"x","tenant_id":"` + tenantB + `"}`)
	now := time.Now()

	// The signature is valid: the caller holds this endpoint's secret. It still
	// cannot act for another tenant.
	_, err := uc.Receive(context.Background(), Request{
		ConnectionID: connID, RawBody: body, SignatureHeader: sign(now, body), ReceivedAt: now,
	})

	var rejection *Rejection
	if !errors.As(err, &rejection) || rejection.Code != "TENANT_UNRESOLVED" {
		t.Fatalf("a correctly signed webhook claiming another tenant was accepted: %v", err)
	}
	if len(repo.events) != 0 {
		t.Fatal("a contradictory tenant claim was recorded")
	}
	if repo.quarantined[0].ReasonCode != "TENANT_AMBIGUITY" {
		t.Errorf("want TENANT_AMBIGUITY, got %s", repo.quarantined[0].ReasonCode)
	}
}

// TestSharedConnectionResolvesThroughRoutingKeys covers INT-TEN-003 end to end.
func TestSharedConnectionResolvesThroughRoutingKeys(t *testing.T) {
	repo := dedicatedRepo()
	repo.endpoint.Mode = domin.ModeSharedPartner
	repo.endpoint.RoutingAttribute = "merchant_account"
	repo.routes = []domin.TenantRoute{
		{RoutingAttribute: "merchant_account", RoutingValue: "acct_b", TenantID: tenantB},
	}
	uc := newUsecase(repo)

	// The routing value is nested under data, which is where providers put it.
	body := []byte(`{"id":"evt_4","type":"x","data":{"merchant_account":"acct_b"}}`)
	now := time.Now()

	out, err := uc.Receive(context.Background(), Request{
		ConnectionID: connID, RawBody: body, SignatureHeader: sign(now, body), ReceivedAt: now,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.TenantID != tenantB {
		t.Fatalf("want tenant-b from the registered routing key, got %q", out.TenantID)
	}
}

func TestUnmappedRoutingValueIsQuarantined(t *testing.T) {
	repo := dedicatedRepo()
	repo.endpoint.Mode = domin.ModeSharedPartner
	repo.endpoint.RoutingAttribute = "merchant_account"
	repo.routes = []domin.TenantRoute{
		{RoutingAttribute: "merchant_account", RoutingValue: "acct_known", TenantID: tenantB},
	}
	uc := newUsecase(repo)

	body := []byte(`{"id":"evt_5","type":"x","data":{"merchant_account":"acct_unknown"}}`)
	now := time.Now()

	_, err := uc.Receive(context.Background(), Request{
		ConnectionID: connID, RawBody: body, SignatureHeader: sign(now, body), ReceivedAt: now,
	})
	if err == nil {
		t.Fatal("an unmapped merchant account was accepted")
	}
	if repo.quarantined[0].ReasonCode != "TENANT_AMBIGUITY" {
		t.Errorf("want TENANT_AMBIGUITY, got %s", repo.quarantined[0].ReasonCode)
	}
}

// TestDuplicateIsAcceptedNotFailed: a provider retry is ordinary at-least-once
// traffic (INT-WHK-006), so it is acknowledged rather than answered with an
// error that keeps it retrying.
func TestDuplicateIsAcceptedNotFailed(t *testing.T) {
	repo := dedicatedRepo()
	uc := newUsecase(repo)
	body := []byte(`{"id":"evt_dup","type":"x"}`)
	now := time.Now()
	req := Request{ConnectionID: connID, RawBody: body, SignatureHeader: sign(now, body), ReceivedAt: now}

	if _, err := uc.Receive(context.Background(), req); err != nil {
		t.Fatalf("first delivery failed: %v", err)
	}
	out, err := uc.Receive(context.Background(), req)
	if err != nil {
		t.Fatalf("a redelivery was refused: %v", err)
	}
	if !out.Duplicate {
		t.Error("the redelivery was not reported as a duplicate")
	}
	if len(repo.published) != 1 {
		t.Fatalf("a duplicate produced %d outbox messages; effects would run twice", len(repo.published))
	}
}

// TestEventWithNoProviderIdIsRefused: without a dedup key, at-least-once
// delivery becomes at-least-once processing.
func TestEventWithNoProviderIdIsRefused(t *testing.T) {
	repo := dedicatedRepo()
	uc := newUsecase(repo)
	body := []byte(`{"type":"payment_intent.succeeded"}`)
	now := time.Now()

	_, err := uc.Receive(context.Background(), Request{
		ConnectionID: connID, RawBody: body, SignatureHeader: sign(now, body), ReceivedAt: now,
	})
	var rejection *Rejection
	if !errors.As(err, &rejection) || rejection.Code != "SCHEMA_INVALID" {
		t.Fatalf("want SCHEMA_INVALID, got %v", err)
	}
	if repo.quarantined[0].ReasonCode != "SCHEMA_INVALID" {
		t.Errorf("want a SCHEMA_INVALID quarantine, got %s", repo.quarantined[0].ReasonCode)
	}
}

// TestDisabledConnectionAcceptsNothing is INT-ARC-003: disablement takes effect
// on the receipt path without redeploying anything.
func TestDisabledConnectionAcceptsNothing(t *testing.T) {
	repo := dedicatedRepo()
	repo.endpointErr = domin.ErrEndpointNotFound
	uc := newUsecase(repo)
	body := []byte(`{"id":"evt_6","type":"x"}`)
	now := time.Now()

	_, err := uc.Receive(context.Background(), Request{
		ConnectionID: connID, RawBody: body, SignatureHeader: sign(now, body), ReceivedAt: now,
	})
	var rejection *Rejection
	if !errors.As(err, &rejection) || rejection.Status != 404 {
		t.Fatalf("want 404 for a connection not accepting inbound traffic, got %v", err)
	}
	if len(repo.events) != 0 || len(repo.published) != 0 {
		t.Fatal("a disabled connection still recorded traffic")
	}
}

// TestUnsealFailureRefusesRatherThanSkipsVerification: an endpoint whose secret
// cannot be recovered must fail closed.
func TestUnsealFailureRefusesRatherThanSkipsVerification(t *testing.T) {
	repo := dedicatedRepo()
	uc := New(repo, brokenSealer{}, repo, slog.New(slog.NewTextHandler(io.Discard, nil)))
	body := []byte(`{"id":"evt_7","type":"x"}`)
	now := time.Now()

	_, err := uc.Receive(context.Background(), Request{
		ConnectionID: connID, RawBody: body, SignatureHeader: sign(now, body), ReceivedAt: now,
	})
	var rejection *Rejection
	if !errors.As(err, &rejection) || rejection.Status != 503 {
		t.Fatalf("want 503 when the secret cannot be unsealed, got %v", err)
	}
	if len(repo.events) != 0 {
		t.Fatal("a webhook was accepted without its signature being checked")
	}
}

// ─── fakes ───────────────────────────────────────────────────────────────────

type sealerStub struct{}

func (sealerStub) Open(string) (string, error) { return secret, nil }

type brokenSealer struct{}

func (brokenSealer) Open(string) (string, error) {
	return "", errors.New("sealing key does not open this ciphertext")
}

type fakeRepo struct {
	mu          sync.Mutex
	endpoint    domin.Endpoint
	endpointErr error
	routes      []domin.TenantRoute
	events      []domin.ReceivedEvent
	quarantined []domin.QuarantineEntry
	published   []outbox.Outbox
	seen        map[string]bool
}

func (f *fakeRepo) FindEndpoint(context.Context, string, string) (domin.Endpoint, error) {
	if f.endpointErr != nil {
		return domin.Endpoint{}, f.endpointErr
	}
	return f.endpoint, nil
}

func (f *fakeRepo) EndpointSecret(context.Context, string) (string, error) {
	return "sealed:" + secret, nil
}

func (f *fakeRepo) RoutingKeys(context.Context, string) ([]domin.TenantRoute, error) {
	return f.routes, nil
}

func (f *fakeRepo) RecordEvent(_ context.Context, ev domin.ReceivedEvent) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	// Mirrors the unique index on (connection_id, provider_event_id).
	key := ev.ConnectionID + "|" + ev.ProviderEventID
	if f.seen[key] {
		return "", domin.ErrDuplicateEvent
	}
	f.seen[key] = true
	f.events = append(f.events, ev)
	return "inbound-" + strconv.Itoa(len(f.events)), nil
}

func (f *fakeRepo) MarkPublished(context.Context, string) error { return nil }

func (f *fakeRepo) Quarantine(_ context.Context, e domin.QuarantineEntry) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.quarantined = append(f.quarantined, e)
	return nil
}

func (f *fakeRepo) Create(_ context.Context, msg *outbox.Outbox) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.published = append(f.published, *msg)
	return nil
}
