package recurring

import "time"

// Write-off states. Only POSTED changes what the bill owes.
const (
	WriteOffPending  = "PENDING"
	WriteOffPosted   = "POSTED"
	WriteOffRejected = "REJECTED"
)

// WriteOff is an accounting entry: it is not a refund and does not itself
// release the customer from the debt.
type WriteOff struct {
	ID            string     `json:"write_off_id"`
	TenantID      string     `json:"-"`
	BrandID       string     `json:"brand_id"`
	Region        string     `json:"-"`
	InvoiceID     string     `json:"invoice_id"`
	InvoiceNumber string     `json:"invoice_number"`
	Reference     string     `json:"-"`
	Amount        int64      `json:"amount_minor_units"`
	CurrencyCode  string     `json:"currency_code"`
	Reason        string     `json:"reason"`
	Status        string     `json:"status"`
	RequestedBy   string     `json:"requested_by"`
	DecidedBy     string     `json:"decided_by,omitempty"`
	DecidedAt     *time.Time `json:"decided_at,omitempty"`
	DecisionNote  string     `json:"decision_note,omitempty"`
	EvidenceID    string     `json:"evidence_id,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

// WriteOffSettings is the tenant's own choice for its own staff.
type WriteOffSettings struct {
	TenantID             string `json:"-"`
	SecondPersonRequired bool   `json:"second_person_required"`
	UpdatedBy            string `json:"updated_by"`
	Reason               string `json:"reason"`
}

// DefaultWriteOffSettings holds until the tenant chooses: a second person.
func DefaultWriteOffSettings(tenantID string) *WriteOffSettings {
	return &WriteOffSettings{TenantID: tenantID, SecondPersonRequired: true}
}
