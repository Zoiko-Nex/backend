package mailer

import (
	"context"

	demodomain "zoikonex/request-forms/internal/domain/demorequest"
	tsdomain "zoikonex/request-forms/internal/domain/termsservices"
)

// termsServicesMailer adapts the SMTP relay to the termsservices.Mailer port.
// It reuses the exact same delivery path as the demo-request mailer; only the
// domain Notification type differs (identical shape: To / Subject / Body).
type termsServicesMailer struct {
	inner *smtpMailer
}

// NewTermsServicesMailer builds a termsservices.Mailer backed by the SMTP relay.
func NewTermsServicesMailer(cfg Config) tsdomain.Mailer {
	return &termsServicesMailer{inner: &smtpMailer{cfg: cfg}}
}

func (m *termsServicesMailer) Send(ctx context.Context, n tsdomain.Notification) error {
	return m.inner.Send(ctx, demodomain.Notification{
		To:      n.To,
		Subject: n.Subject,
		Body:    n.Body,
	})
}
