package http

import (
	"encoding/json"
	"testing"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/delivery/http/mapper"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
)

func TestNotesAreListedAsTheConsoleReadsThem(t *testing.T) {
	out, err := json.Marshal(mapped([]*billing.CreditNote{{CreditNoteID: "i", CreditNoteNumber: "CN-1", TotalCreditMinorUnits: 109}}, mapper.ToCreditNoteResponse))
	if err != nil {
		t.Fatal(err)
	}
	var got []struct {
		ID     string `json:"id"`
		Number string `json:"note_number"`
		Amount int64  `json:"amount_minor_units"`
	}
	if err := json.Unmarshal(out, &got); err != nil || len(got) != 1 || got[0].ID != "i" || got[0].Number != "CN-1" || got[0].Amount != 109 {
		t.Fatalf("%s, %v", out, err)
	}
	if out, _ := json.Marshal(mapped(nil, mapper.ToDebitNoteResponse)); string(out) != "[]" {
		t.Errorf("no notes: %s", out)
	}
}
