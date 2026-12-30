package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	uc "github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/recurring"
)

// The body is what dunning's TestLateFeeBodyAndAnswer sends. Without no_hold the
// same body is refused, so the field is really read.
func TestFeeEventBodyFromDunning(t *testing.T) {
	const invoice = "a0000000-0000-0000-0000-000000000001"
	for body, want := range map[string]string{
		`{"fee_type":"LATE_PAYMENT","invoice_id":"` + invoice + `","no_hold":true}`: "reached the database",
		`{"fee_type":"LATE_PAYMENT","invoice_id":"` + invoice + `"}`:                "no_hold must be true",
		`{"fee_type":"LATE_PAYMENT","no_hold":true}`:                                "names the invoice_id only",
	} {
		got := func() (out string) {
			// The usecase has no database here; getting that far means the body was accepted.
			defer func() {
				if recover() != nil {
					out = "reached the database"
				}
			}()
			rec := httptest.NewRecorder()
			NewRecurringHandler(uc.New(uc.Deps{})).FeeEvent(rec, httptest.NewRequest(http.MethodPost, "/v1/fee-events", strings.NewReader(body)))
			return rec.Body.String()
		}()
		if !strings.Contains(got, want) {
			t.Errorf("%s: %s, want %s", body, got, want)
		}
	}
}
