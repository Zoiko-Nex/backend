package recurring

import "time"

// EmailPeriod: a bill issued longer ago than this is not emailed by itself any
// more. By then the reminders about an unpaid bill have begun, and a brand that
// sets up its email late does not send old bills all at once. Staff still can.
const EmailPeriod = 7 * 24 * time.Hour

// Answers of customer-account that billing acts on.
const (
	EmailAccepted = "ACCEPTED" // the mail server took it; whether it arrived is not known
	EmailQueued   = "QUEUED"
)

// brandReasons stop every bill of the brand, not only the one asked about.
var brandReasons = map[string]bool{"SENDER_NOT_READY": true, "NO_APPROVED_WORDING": true, "MAIL_SERVER_NOT_SET": true}

// EmailDue is a bill, or a credit note on it when NoteID is set, whose email has
// not left. Status is the last answer, or "".
type EmailDue struct{ InvoiceID, NoteID, Status string }

// BillEmail is how the email of a bill or a credit note stands, as customer-account last said.
type BillEmail struct {
	MessageID  string     `json:"message_id"`
	Status     string     `json:"status"`
	Reason     string     `json:"reason,omitempty"`
	AcceptedAt *time.Time `json:"accepted_at,omitempty"`
}

// StopsBrand reports whether asking for the brand's others is pointless.
func (e BillEmail) StopsBrand() bool { return brandReasons[e.Reason] }
