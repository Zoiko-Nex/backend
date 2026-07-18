package mailer

import (
	"context"

	cudomain "zoikonex/request-forms/internal/domain/contactus"
	demodomain "zoikonex/request-forms/internal/domain/demorequest"
)

// contactUsMailer adapts the SMTP relay to the contactus.Mailer port. It reuses
// the exact same delivery path as the demo-request mailer; only the domain
// Notification type differs (identical shape: To / Subject / Body).
type contactUsMailer struct {
	inner *smtpMailer
}

// NewContactUsMailer builds a contactus.Mailer backed by the SMTP relay.
func NewContactUsMailer(cfg Config) cudomain.Mailer {
	return &contactUsMailer{inner: &smtpMailer{cfg: cfg}}
}

func (m *contactUsMailer) Send(ctx context.Context, n cudomain.Notification) error {
	return m.inner.Send(ctx, demodomain.Notification{
		To:      n.To,
		Subject: n.Subject,
		Body:    n.Body,
	})
}
