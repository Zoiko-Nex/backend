package termsservices

import "context"

// Notification is the admin e-mail describing a new terms-and-services review
// request.
type Notification struct {
	To      string
	Subject string
	Body    string
}

// Mailer delivers the admin notification. A non-nil error is recorded verbatim
// on the request as the reason mail was not sent (mail_status = NOT_SENT).
type Mailer interface {
	Send(ctx context.Context, n Notification) error
}
