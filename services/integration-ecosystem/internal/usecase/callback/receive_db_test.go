package callback_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
	linealertUC "zoikonex/integration-ecosystem/internal/usecase/linealert"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/integration-ecosystem/internal/adapter/nexus"
	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
	"zoikonex/integration-ecosystem/internal/domain/invocation"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	callbackUC "zoikonex/integration-ecosystem/internal/usecase/callback"
)

var mvnoc = netip.MustParseAddr("203.0.113.10") // documentation range: "MVNOC"

type fixedValidator struct {
	code string
	err  error
	got  domcb.PortOutRequest
}

func (v *fixedValidator) ValidatePortOut(_ context.Context, req domcb.PortOutRequest) (string, error) {
	v.got = req
	return v.code, v.err
}

type harness struct {
	pool      *pgxpool.Pool
	repo      domcb.Repository
	codes     resultcode.Repository
	uc        *callbackUC.Usecase
	tenant    string
	connector string
	endpoint  string
	token     string
	ctx       context.Context
}

func newHarness(t *testing.T, validator domcb.PortOutValidator) *harness {
	t.Helper()
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set; skipping database test")
	}
	bg := context.Background()
	pool, err := pgxpool.New(bg, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	h := &harness{pool: pool, tenant: uuid.NewString(), connector: uuid.NewString()}
	if _, err := pool.Exec(bg, `INSERT INTO integration.connectors
	    (connector_id, tenant_id, connector_name, connector_type, provider_name, status, auth_type, vault_credential_path, scope_type)
	    VALUES ($1, $2, 'callbacks', 'MVNE_PLATFORM', 'nexus', 'ACTIVE', 'JWT_PASSWORD_GRANT', 'p', 'PARTNER')`,
		h.connector, h.tenant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(bg, `DELETE FROM integration.outbox WHERE aggregate_id = $1`, h.connector)
		_, _ = pool.Exec(bg, `DELETE FROM integration.provider_callbacks WHERE connector_id = $1`, h.connector)
		_, _ = pool.Exec(bg, `DELETE FROM integration.provider_callback_refusals WHERE connector_id = $1`, h.connector)
		_, _ = pool.Exec(bg, `DELETE FROM integration.provider_callback_endpoints WHERE connector_id = $1`, h.connector)
		_, _ = pool.Exec(bg, `DELETE FROM integration.connector_invocations WHERE connector_id = $1`, h.connector)
		_, _ = pool.Exec(bg, `DELETE FROM integration.connectors WHERE connector_id = $1`, h.connector)
	})
	h.ctx = context.WithValue(bg, postgres.TenantIDKey, h.tenant)

	h.codes = postgres.NewResultCodeRepository(pool)
	if _, err := h.codes.Import(h.ctx, h.connector, "ops", []resultcode.Entry{
		{Code: "100", CodeFamily: "NEXUS", Severity: resultcode.SeverityInfo, Class: resultcode.ClassSuccess, Message: "Success", SourceDocument: "t"},
		{Code: "GENS-0047", CodeFamily: "CARRIER", Severity: resultcode.SeverityError, Class: resultcode.ClassBusinessRejection, Message: "Resolution Required", SourceDocument: "t"},
	}); err != nil {
		t.Fatal(err)
	}

	h.repo = postgres.NewCallbackRepository(pool)
	h.uc = h.usecase(h.repo, validator)
	cidrs := []string{"203.0.113.0/24"}
	created, err := h.uc.CreateEndpoint(h.ctx, h.connector, "ops", domcb.SettingsPatch{AllowedSourceCIDRs: &cidrs}, false)
	if err != nil {
		t.Fatal(err)
	}
	h.endpoint, h.token = created.Endpoint.CallbackEndpointID, created.Token
	return h
}

func (h *harness) usecase(repo domcb.Repository, validator domcb.PortOutValidator) *callbackUC.Usecase {
	return callbackUC.New(repo, h.codes, nexus.CallbackParser{}, validator,
		postgres.NewOutboxRepository(h.pool), postgres.NewTxManager(h.pool), slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithPortOutAlerts(linealertUC.NewQueue(postgres.NewLineAlertRepository(h.pool)))
}

func (h *harness) send(body string, from netip.Addr, token string) callbackUC.Reply {
	return h.uc.Receive(context.Background(), callbackUC.Inbound{EndpointID: h.endpoint, Token: token, Source: from, Body: []byte(body)})
}

func (h *harness) pendingInvocation(t *testing.T, txnID string) string {
	t.Helper()
	id := uuid.NewString()
	if err := postgres.NewInvocationRepository(h.pool).Create(h.ctx, &invocation.Record{
		InvocationID: id, ConnectorID: h.connector, TenantID: h.tenant, DataResidencyRegion: "us-east-1",
		OperationName: "nexus_subscriber_sim", ProviderName: "nexus", HTTPMethod: "PUT",
		RequestURL: "https://nexus.invalid", ResponseStatus: 200, Attempts: 1, Outcome: invocation.OutcomePending,
		ProviderTransactionID: txnID, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestActivationCallbackCompletesThePendingInvocation(t *testing.T) {
	h := newHarness(t, nil)
	invID := h.pendingInvocation(t, "ZNTESTTXN0001")
	body := `{"subscriber":{"msisdn":"2065550100","result":[{"result":"100","status":"SUCCESS"}]},
	          "requestType":"ActivateSubscriber","partner-transaction-id":" ZNTESTTXN0001"}`

	reply := h.send(body, mvnoc, h.token)
	if reply.Status != http.StatusOK || !strings.Contains(string(reply.Body), `"message":"success"`) {
		t.Fatalf("reply %d %s", reply.Status, reply.Body)
	}
	var outcome, code string
	_ = h.pool.QueryRow(h.ctx, `SELECT COALESCE(completed_outcome,''), COALESCE(completed_result_code,'')
	                             FROM integration.connector_invocations WHERE invocation_id = $1`, invID).Scan(&outcome, &code)
	if outcome != "SUCCESS" || code != "100" {
		t.Fatalf("the activation was not completed by its callback: %q %q", outcome, code)
	}

	// MVNOC redelivers: acknowledged, not applied or published twice.
	if again := h.send(body, mvnoc, h.token); again.Status != http.StatusOK {
		t.Fatalf("redelivery: %d", again.Status)
	}
	var events int
	_ = h.pool.QueryRow(h.ctx, `SELECT COUNT(*) FROM integration.outbox WHERE aggregate_id = $1
	                             AND payload_json::text LIKE '%activate_subscriber%'`, h.connector).Scan(&events)
	if events != 1 {
		t.Fatalf("expected one published event, got %d", events)
	}
}

func TestPortResolutionCallbackIsARefusalWithItsReason(t *testing.T) {
	h := newHarness(t, nil)
	invID := h.pendingInvocation(t, "ZNTESTTXN0002")
	reply := h.send(`{"subscriber":{"msisdn":"3466289060","result":[{"result":"GENS-0047",
	   "resultMsg":"8A-ACCOUNT_NUM_REQ_OR_INCORRECT","status":"ResolutionRequired"}]},
	   "partner-transaction-id":"ZNTESTTXN0002","requestType":"PortinMsisdn"}`, mvnoc, h.token)
	if reply.Status != http.StatusOK {
		t.Fatal(reply.Status)
	}
	var outcome string
	_ = h.pool.QueryRow(h.ctx, `SELECT completed_outcome FROM integration.connector_invocations WHERE invocation_id = $1`, invID).Scan(&outcome)
	if outcome != invocation.OutcomeProviderRejected {
		t.Fatalf("a resolution-required port should complete as a refusal, got %q", outcome)
	}
}

func TestCallbacksAreAuthenticated(t *testing.T) {
	h := newHarness(t, nil)
	body := `{"msisdn":"4156200068","roamingCountry":"CN","requestType":"RoamingNotification"}`
	if r := h.send(body, mvnoc, "wrong-token"); r.Status != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", r.Status)
	}
	for i := 0; i < 2; i++ {
		if r := h.send(body, netip.MustParseAddr("198.51.100.7"), h.token); r.Status != http.StatusForbidden {
			t.Fatalf("right token from an address MVNOC does not use: %d", r.Status)
		}
	}
	// Migration 000030: counted once per source, under the endpoint's tenant;
	// the wrong-token probe above is not recorded.
	refusals, err := h.repo.ListRefusals(h.ctx, h.connector)
	if err != nil {
		t.Fatal(err)
	}
	if len(refusals) != 1 || refusals[0].SourceAddress != "198.51.100.7" || refusals[0].Count != 2 ||
		refusals[0].Reason != domcb.RefusalSourceNotAllowed {
		t.Fatalf("refusals = %+v", refusals)
	}
	other, err := h.repo.ListRefusals(context.WithValue(context.Background(), postgres.TenantIDKey, uuid.NewString()), h.connector)
	if err != nil || len(other) != 0 {
		t.Fatalf("another tenant sees the refusals: %v %v", other, err)
	}
	if r := h.uc.Receive(context.Background(), callbackUC.Inbound{EndpointID: uuid.NewString(), Token: h.token, Source: mvnoc, Body: []byte(body)}); r.Status != http.StatusNotFound {
		t.Fatalf("unknown endpoint: %d", r.Status)
	}
	if r := h.send(body, mvnoc, h.token); r.Status != http.StatusOK {
		t.Fatalf("legitimate callback refused: %d", r.Status)
	}
}

const portOut = `{"subscriber":{"msisdn":"9098964000","iccid":"8901240187144820000"},
  "port":{"name":"FRANK NAPI","ospAccountNumber":"1067387","ospAccountPassword":"9710",
  "ospSubscriberAddress":{"street1":"BANDERA ST","city":"MONTCLAIR","state":"CA","zip":"91763"}},
  "requestType":"PortoutValidation"}`

func portOutCode(t *testing.T, r callbackUC.Reply) string {
	t.Helper()
	var body struct {
		Result struct{ Result string } `json:"Result"`
	}
	if err := json.Unmarshal(r.Body, &body); err != nil {
		t.Fatalf("reply %s", r.Body)
	}
	return body.Result.Result
}

func TestPortOutIsNeverApprovedWithoutAValidator(t *testing.T) {
	h := newHarness(t, nil)
	r := h.send(portOut, mvnoc, h.token)
	if code := portOutCode(t, r); code != "6H" {
		t.Fatalf("with no validator the answer must be the fallback, never 7A; got %q", code)
	}
	var stored string
	_ = h.pool.QueryRow(h.ctx, `SELECT payload_json::text FROM integration.provider_callbacks WHERE connector_id = $1`, h.connector).Scan(&stored)
	var events string
	_ = h.pool.QueryRow(h.ctx, `SELECT COALESCE(string_agg(payload_json, ''), '') FROM integration.outbox WHERE aggregate_id = $1`, h.connector).Scan(&events)
	for where, text := range map[string]string{"stored notification": stored, "events": events} {
		if strings.Contains(text, "9710") {
			t.Fatalf("the port-out password reached the %s", where)
		}
	}
}

func TestPortOutValidatorDecides(t *testing.T) {
	approve := &fixedValidator{code: "7A"}
	h := newHarness(t, approve)
	if code := portOutCode(t, h.send(portOut, mvnoc, h.token)); code != "7A" {
		t.Fatalf("validator approved, answer %q", code)
	}
	if approve.got.AccountNumber != "1067387" || approve.got.Password != "9710" || approve.got.TenantID != h.tenant {
		t.Fatalf("the validator did not receive the request: %+v", approve.got)
	}
	// The customer alert is queued with the answer, in the same transaction.
	var alerts int
	var last4 string
	_ = h.pool.QueryRow(h.ctx, `SELECT count(*), max(msisdn_last4) FROM integration.line_alerts
		WHERE connector_id = $1 AND request_type = 'PORT_OUT' AND decision = '7A' AND status = 'PENDING'`, h.connector).Scan(&alerts, &last4)
	if alerts != 1 || last4 == "" {
		t.Fatalf("port-out alerts queued: %d (last4 %q), want 1", alerts, last4)
	}

	for name, v := range map[string]*fixedValidator{
		"validator failed":     {err: errors.New("customer-account unavailable")},
		"validator made it up": {code: "OK!"},
	} {
		h := newHarness(t, v)
		if code := portOutCode(t, h.send(portOut, mvnoc, h.token)); code != "6H" {
			t.Errorf("%s: answered %q, want the fallback", name, code)
		}
	}
}

func TestFallbackCanNeverBeAnApproval(t *testing.T) {
	h := newHarness(t, nil)
	for _, code := range []string{"7a", " 7A "} {
		if _, err := h.uc.UpdateEndpoint(h.ctx, h.connector, h.endpoint, "ops", domcb.SettingsPatch{
			PortOutUnavailableCode: &code}); !errors.Is(err, domcb.ErrNeverApprove) {
			t.Fatalf("%q accepted as the fallback: %v", code, err)
		}
	}
	made := "ZZ"
	if _, err := h.uc.UpdateEndpoint(h.ctx, h.connector, h.endpoint, "ops", domcb.SettingsPatch{
		PortOutUnavailableCode: &made}); !errors.Is(err, domcb.ErrUnknownPortOutCode) {
		t.Fatalf("a code the provider does not list was accepted: %v", err)
	}
	// Nor can it be written around the API.
	for _, code := range []string{"7a", " 7A", "7A "} {
		if _, err := h.pool.Exec(h.ctx, `UPDATE integration.provider_callback_endpoints
		    SET port_out_unavailable_code = $1 WHERE callback_endpoint_id = $2`, code, h.endpoint); err == nil {
			t.Fatalf("the database stored %q as the fallback", code)
		}
	}
}
