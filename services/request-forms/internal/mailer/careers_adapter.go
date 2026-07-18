package mailer

import (
	"context"

	careersdomain "zoikonex/request-forms/internal/domain/careers"
	demodomain "zoikonex/request-forms/internal/domain/demorequest"
)

// careersMailer adapts the SMTP relay to the careers.Mailer port. It reuses the
// exact same delivery path as the demo-request mailer; only the domain
// Notification type differs (identical shape: To / Subject / Body).
type careersMailer struct {
	inner *smtpMailer
}

// NewCareersMailer builds a careers.Mailer backed by the SMTP relay.
func NewCareersMailer(cfg Config) careersdomain.Mailer {
	return &careersMailer{inner: &smtpMailer{cfg: cfg}}
}

func (m *careersMailer) Send(ctx context.Context, n careersdomain.Notification) error {
	return m.inner.Send(ctx, demodomain.Notification{
		To:      n.To,
		Subject: n.Subject,
		Body:    n.Body,
	})
}
