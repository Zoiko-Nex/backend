package payments

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func TestSend(t *testing.T) {
	answer, status := `{"status":"COMPLETED","evidence_id":"ev"}`, http.StatusCreated
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"t","expires_in":600}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/payment-intents/pay/bill-refunds" || r.Header.Get("X-Tenant-ID") != "ten" {
			t.Errorf("asked %s %s for %q", r.Method, r.URL.Path, r.Header.Get("X-Tenant-ID"))
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := Refunds{serviceclient.New(serviceclient.Config{BaseURL: srv.URL, TokenURL: srv.URL + "/token", ClientID: "c", ClientSecret: "s"}, nil)}
	x := &dom.BillRefund{ID: "r1", TenantID: "ten", PaymentID: "pay", InvoiceID: "inv", Amount: 2200, CurrencyCode: "USD", Case: dom.CaseNoService}

	a, err := c.Send(context.Background(), x)
	if err != nil || a.Status != "COMPLETED" || a.EvidenceID != "ev" {
		t.Fatalf("%+v %v", a, err)
	}
	if body["idempotency_key"] != "bill-refund:r1" || body["invoice_id"] != "inv" || body["refund_amount_minor_units"] != 2200.0 || body["currency_code"] != "USD" {
		t.Fatalf("sent %v", body)
	}
	answer = `{"status":"FAILED","reason_description":"card closed"}`
	if a, err = c.Send(context.Background(), x); err != nil || a.Status != "FAILED" || a.FailureReason != "card closed" {
		t.Fatalf("%+v %v", a, err)
	}
	answer, status = `{"code":"PAYMENT_GATEWAY_NOT_CONFIGURED"}`, http.StatusServiceUnavailable
	if a, err = c.Send(context.Background(), x); err == nil {
		t.Fatalf("an outage looked like an answer: %+v", a)
	}
}
