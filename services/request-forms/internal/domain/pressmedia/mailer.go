package pressmedia

import "context"

// Notification is the admin e-mail describing a new press / media inquiry.
type Notification struct {
	To      string
	Subject string
	Body    string
}

// Mailer delivers the admin notification. A non-nil error is recorded verbatim
// on the inquiry as the reason mail was not sent (mail_status = NOT_SENT).
type Mailer interface {
	Send(ctx context.Context, n Notification) error
}
