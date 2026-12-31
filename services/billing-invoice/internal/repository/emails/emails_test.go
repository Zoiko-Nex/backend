package emails

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func TestSendBill(t *testing.T) {
	var status int
	var answer, asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"t","expires_in":600}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		asked = r.Header.Get("X-Tenant-ID") + r.URL.Path + strings.TrimSpace(string(body))
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := Client{serviceclient.New(serviceclient.Config{BaseURL: srv.URL, TokenURL: srv.URL + "/token", ClientID: "c", ClientSecret: "s"}, nil)}
	day := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	inv := &billing.Invoice{InvoiceID: "i", InvoiceNumber: "INV-1", TenantID: "ten", BrandID: "b", AccountID: "a", TotalMinorUnits: 3217, CurrencyCode: "USD", IssueDate: &day}
	for name, x := range map[string]struct {
		status int
		answer string
		want   error
	}{
		"queued":           {200, `{"message_id":"m","status":"QUEUED"}`, nil},
		"empty answer":     {200, `{}`, dom.ErrEmailUnavailable},
		"unknown account":  {404, `{"code":"NOT_FOUND"}`, dom.ErrConflict},
		"no such route":    {404, `not found`, dom.ErrEmailUnavailable},
		"scope is missing": {403, `{"code":"FORBIDDEN"}`, dom.ErrEmailUnavailable},
		"down":             {502, ``, dom.ErrEmailUnavailable},
	} {
		status, answer = x.status, x.answer
		e, err := c.SendBill(context.Background(), inv)
		if !errors.Is(err, x.want) || (x.want == nil && e.Status != "QUEUED") {
			t.Errorf("%s: %+v, %v", name, e, err)
		}
	}
	if want := `ten/v1/message-requests{"account_id":"a","brand_id":"b","facts":{"bill_id":"i","bill_total_minor_units":3217,"currency_code":"USD","due_on":"2027-02-01","invoice_number":"INV-1"},"kind":"BILL_READY","reference":"bill:i"}`; asked != want {
		t.Errorf("asked %s", asked)
	}
	status, answer = 200, `{"message_id":"m","status":"QUEUED"}`
	if _, err := c.SendCreditNote(context.Background(), inv, &billing.Note{ID: "n", Number: "CN-1", Total: 500}); err != nil {
		t.Error(err)
	}
	if want := `ten/v1/message-requests{"account_id":"a","brand_id":"b","facts":{"bill_id":"i","credit_total_minor_units":500,"currency_code":"USD","invoice_number":"INV-1","note_id":"n","note_number":"CN-1"},"kind":"CREDIT_NOTE","reference":"credit-note:n"}`; asked != want {
		t.Errorf("asked %s", asked)
	}
}
