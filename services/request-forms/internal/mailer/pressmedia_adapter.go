package mailer

import (
	"context"

	demodomain "zoikonex/request-forms/internal/domain/demorequest"
	pmdomain "zoikonex/request-forms/internal/domain/pressmedia"
)

// pressMediaMailer adapts the SMTP relay to the pressmedia.Mailer port. It
// reuses the exact same delivery path as the demo-request mailer; only the
// domain Notification type differs (identical shape: To / Subject / Body).
type pressMediaMailer struct {
	inner *smtpMailer
}

// NewPressMediaMailer builds a pressmedia.Mailer backed by the SMTP relay.
func NewPressMediaMailer(cfg Config) pmdomain.Mailer {
	return &pressMediaMailer{inner: &smtpMailer{cfg: cfg}}
}

func (m *pressMediaMailer) Send(ctx context.Context, n pmdomain.Notification) error {
	return m.inner.Send(ctx, demodomain.Notification{
		To:      n.To,
		Subject: n.Subject,
		Body:    n.Body,
	})
}
