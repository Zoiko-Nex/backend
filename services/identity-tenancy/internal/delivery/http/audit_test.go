package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/identity-tenancy/internal/domain/audit"
	auditUC "zoikonex/identity-tenancy/internal/usecase/audit"
)

// fakeAuditUsecase is a minimal stand-in for auditUC.AuditUsecase.
type fakeAuditUsecase struct {
	logs   []audit.AuditTrail
	err    error
	cursor string
}

func (f *fakeAuditUsecase) CreateAuditTrail(ctx context.Context, id, tenantID, eventType, actorID, actorType, ip, ua, payload string) (*audit.AuditTrail, error) {
	return nil, nil
}
func (f *fakeAuditUsecase) ListAuditTrails(ctx context.Context, tenantID, actorID, eventType string, startTime, endTime time.Time, limit int, cursor string) ([]audit.AuditTrail, string, error) {
	if f.err != nil {
		return nil, "", f.err
	}
	return f.logs, f.cursor, nil
}
func (f *fakeAuditUsecase) ProcessPendingOutbox(ctx context.Context, limit int, publishFn func(msg *audit.Outbox) error) error {
	return nil
}

var _ auditUC.AuditUsecase = (*fakeAuditUsecase)(nil)

func TestListAuditTrails(t *testing.T) {
	t.Run("returns sanitized audit trails without leaking row_signature", func(t *testing.T) {
		fake := &fakeAuditUsecase{logs: []audit.AuditTrail{
			{
				ID: "log_1", TenantID: "tn_1", EventType: "UserCreated", ActorID: "usr_1",
				ActorType: "User", ClientIP: "1.2.3.4", UserAgent: "curl", PayloadJSON: `{"a":1}`,
				RowSignature: "super-secret-internal-hash-value", Timestamp: time.Now().UTC(),
			},
		}}
		h := &HTTPHandler{auditUC: fake}
		req := httptest.NewRequest(http.MethodGet, "/v1/audit-trails", nil)
		rec := httptest.NewRecorder()

		h.ListAuditTrails(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if strings.Contains(body, "row_signature") || strings.Contains(body, "super-secret-internal-hash-value") {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): row_signature leaked in response: %s", body)
		}
		if !strings.Contains(body, "UserCreated") {
			t.Errorf("expected event_type to be present in response: %s", body)
		}
	})

	t.Run("maps a tampered chain to 409 AUDIT_CHAIN_TAMPERED", func(t *testing.T) {
		fake := &fakeAuditUsecase{err: audit.ErrInvalidSignature}
		h := &HTTPHandler{auditUC: fake}
		req := httptest.NewRequest(http.MethodGet, "/v1/audit-trails", nil)
		rec := httptest.NewRecorder()

		h.ListAuditTrails(rec, req)

		if rec.Code != http.StatusConflict {
			t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "AUDIT_CHAIN_TAMPERED") {
			t.Errorf("expected AUDIT_CHAIN_TAMPERED code in response: %s", rec.Body.String())
		}
	})

	t.Run("maps a generic repository failure to 500", func(t *testing.T) {
		fake := &fakeAuditUsecase{err: context.DeadlineExceeded}
		h := &HTTPHandler{auditUC: fake}
		req := httptest.NewRequest(http.MethodGet, "/v1/audit-trails", nil)
		rec := httptest.NewRecorder()

		h.ListAuditTrails(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d: %s", rec.Code, rec.Body.String())
		}
	})
}
