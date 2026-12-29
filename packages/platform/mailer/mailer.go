// Package mailer provides outbound email (identity-tenancy invite links and
// account notices, integration-ecosystem customer alert fallback). It
// offers an SMTP implementation (implicit TLS on 465 or
// STARTTLS) and a log-only fallback used when SMTP is not configured. The
// fallback never logs message bodies and reports every send as not delivered.
package mailer

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/smtp"
	"strings"
	"time"
)

// Mailer sends a single multipart (text + HTML) message.
type Mailer interface {
	Send(ctx context.Context, to, subject, htmlBody, textBody string) error
}

// Config holds SMTP connection settings.
type Config struct {
	Host        string
	Port        string
	Username    string
	Password    string
	FromAddress string // envelope + header From address, e.g. info@zoikonex.com
	FromName    string // display name, e.g. "ZoikoNex" (optional)
	UseTLS      bool   // true => implicit TLS (465); false => STARTTLS
}

// New returns an SMTP-backed Mailer when cfg.Host is set, otherwise a log-only
// mailer whose every Send fails with ErrNotDelivered.
func New(cfg Config, logger *slog.Logger) Mailer {
	if strings.TrimSpace(cfg.Host) == "" {
		logger.Warn("SMTP host not configured — using log-only mailer; no email will be delivered")
		return &logMailer{logger: logger}
	}
	return &smtpMailer{cfg: cfg, logger: logger}
}

// ─── SMTP implementation ──────────────────────────────────────────────────────

type smtpMailer struct {
	cfg    Config
	logger *slog.Logger
}

func (m *smtpMailer) Send(ctx context.Context, to, subject, htmlBody, textBody string) error {
	addr := net.JoinHostPort(m.cfg.Host, m.cfg.Port)
	msg := buildMIME(m.fromHeader(), to, subject, htmlBody, textBody)

	var auth smtp.Auth
	if m.cfg.Username != "" {
		auth = smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)
	}

	deadline := 15 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		if d := time.Until(dl); d > 0 && d < deadline {
			deadline = d
		}
	}

	if m.cfg.UseTLS {
		return m.sendImplicitTLS(addr, auth, to, msg, deadline)
	}
	// STARTTLS path (port 587 and friends).
	return smtp.SendMail(addr, auth, m.cfg.FromAddress, []string{to}, msg)
}

// sendImplicitTLS dials a TLS connection first (SMTPS / port 465). Go's
// smtp.SendMail only speaks STARTTLS, so implicit-TLS servers like
// smtpout.secureserver.net:465 must be driven manually.
func (m *smtpMailer) sendImplicitTLS(addr string, auth smtp.Auth, to string, msg []byte, timeout time.Duration) error {
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{
		ServerName: m.cfg.Host,
		MinVersion: tls.VersionTLS12,
	})
	if err != nil {
		return fmt.Errorf("smtp: tls dial %s: %w", addr, err)
	}

	c, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp: new client: %w", err)
	}
	defer func() { _ = c.Close() }()

	if auth != nil {
		if ok, _ := c.Extension("AUTH"); ok {
			if err := c.Auth(auth); err != nil {
				return fmt.Errorf("smtp: auth: %w", err)
			}
		}
	}
	if err := c.Mail(m.cfg.FromAddress); err != nil {
		return fmt.Errorf("smtp: mail from: %w", err)
	}
	if err := c.Rcpt(to); err != nil {
		return fmt.Errorf("smtp: rcpt to: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp: data: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("smtp: write body: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp: close body: %w", err)
	}
	return c.Quit()
}

func (m *smtpMailer) fromHeader() string {
	if m.cfg.FromName != "" {
		return fmt.Sprintf("%s <%s>", m.cfg.FromName, m.cfg.FromAddress)
	}
	return m.cfg.FromAddress
}

// buildMIME assembles a multipart/alternative message with plain-text and HTML
// parts. CRLF line endings per RFC 5322.
func buildMIME(fromHeader, to, subject, htmlBody, textBody string) []byte {
	const boundary = "zoikonex_alt_boundary_9f2c"
	var b strings.Builder
	b.WriteString("From: " + fromHeader + "\r\n")
	b.WriteString("To: " + to + "\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/alternative; boundary=\"" + boundary + "\"\r\n\r\n")

	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: text/plain; charset=\"UTF-8\"\r\n\r\n")
	b.WriteString(textBody + "\r\n\r\n")

	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: text/html; charset=\"UTF-8\"\r\n\r\n")
	b.WriteString(htmlBody + "\r\n\r\n")

	b.WriteString("--" + boundary + "--\r\n")
	return []byte(b.String())
}

// ─── Log-only fallback ─────────────────────────────────────────────────────────

type logMailer struct {
	logger *slog.Logger
}

// ErrNotDelivered is returned by the log-only mailer: nothing was sent, and
// callers must not report the email as delivered.
var ErrNotDelivered = errors.New("email not delivered: SMTP is not configured")

// Send records that a message was NOT sent and returns ErrNotDelivered.
//
// It logs only the recipient and subject. These bodies carry temporary
// passwords and invite tokens, which must never reach the logs. It used to
// log the full text body and return nil, so the API reported credentials as
// emailed when they had only been written to the log.
func (m *logMailer) Send(ctx context.Context, to, subject, htmlBody, textBody string) error {
	m.logger.Warn("email not sent: SMTP is not configured",
		slog.String("to", to),
		slog.String("subject", subject),
	)
	return ErrNotDelivered
}
