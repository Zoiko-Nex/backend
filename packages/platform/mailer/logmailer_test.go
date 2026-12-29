package mailer

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

// Without SMTP nothing is delivered, so the mailer must say so, and the
// body (temporary passwords, invite tokens) must never reach the logs.
func TestLogOnlyMailerReportsNotDeliveredAndNeverLogsTheBody(t *testing.T) {
	var logs bytes.Buffer
	m := New(Config{}, slog.New(slog.NewTextHandler(&logs, nil)))

	secret := "TempPass-9f3c1a"
	err := m.Send(context.Background(), "admin@tenant.test", "Your credentials",
		"<p>password: "+secret+"</p>", "password: "+secret)
	if !errors.Is(err, ErrNotDelivered) {
		t.Fatalf("Send = %v, want ErrNotDelivered", err)
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("logs contain the message body: %s", logs.String())
	}
}
