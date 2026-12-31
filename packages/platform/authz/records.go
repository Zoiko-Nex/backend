package authz

import (
	"log/slog"
	"net/http"
)

// RecordWork is the permission to see customers' bills, payments, orders, lines
// and usage without the customer, for work that needs it: billing, fulfilment,
// collections. Everyone else sees them on the customer page, which opens after
// an identity check (closure item 12).
const RecordWork = "customer:record:back-office"

// RecordRefused is the error code and message for whoever lacks RecordWork.
const (
	RecordRefused        = "IDENTITY_CHECK_NEEDED"
	RecordRefusedMessage = "Check the customer's identity and open their customer page. Seeing these records without the customer needs the permission " + RecordWork + "."
)

// Reader is who asks to see customers' records, from the verified token.
type Reader struct {
	Subject, IdentityType, TenantID string
	Roles                           []string
}

// SeesRecords reports whether the reader may see customers' records without an
// identity check. A service passes: its own scope decides what it may read.
func (r Reader) SeesRecords() bool {
	return r.IdentityType == "Machine" || Allows(r.Roles, RecordWork)
}

// RequireRecords wraps a route that shows customers' records. Every view by a
// person is logged; refuse writes the 403 with RecordRefused.
func RequireRecords(logger *slog.Logger, reader func(*http.Request) Reader, refuse func(http.ResponseWriter, *http.Request)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			by := reader(r)
			seen := by.SeesRecords()
			if by.IdentityType != "Machine" {
				logger.InfoContext(r.Context(), "customer records", slog.String("audit_event", "customer.records.viewed"), slog.Bool("allowed", seen),
					slog.String("subject", by.Subject), slog.String("tenant_id", by.TenantID), slog.String("path", r.URL.Path))
			}
			if !seen {
				refuse(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
