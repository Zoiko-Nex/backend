package mailer

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"time"

	domain "zoikonex/request-forms/internal/domain/demorequest"
)

// Config holds SMTP relay connection settings.
type Config struct {
	Host     string
	Port     string
	Username string
	Password string
	From     string
	// UseTLS dials an implicit-TLS port (e.g. 465). When false, the stdlib
	// SendMail path is used, which upgrades to STARTTLS opportunistically
	// (e.g. 587) if the server advertises it.
	UseTLS bool
}

type smtpMailer struct {
	cfg Config
}

// NewSMTPMailer builds a Mailer backed by an SMTP relay. When Host is empty the
// mailer is effectively disabled: every Send returns an error, which is then
// recorded on the demo request as mail_status = NOT_SENT with that reason.
func NewSMTPMailer(cfg Config) domain.Mailer {
	return &smtpMailer{cfg: cfg}
}

func (m *smtpMailer) Send(ctx context.Context, n domain.Notification) error {
	if strings.TrimSpace(m.cfg.Host) == "" {
		return errors.New("SMTP is not configured (SMTP_HOST is empty)")
	}
	if strings.TrimSpace(n.To) == "" {
		return errors.New("recipient address is empty")
	}

	addr := net.JoinHostPort(m.cfg.Host, m.cfg.Port)
	msg := buildMessage(m.cfg.From, n)

	// Bound the whole attempt so a hung relay cannot block the HTTP request.
	done := make(chan error, 1)
	go func() {
		done <- m.deliver(addr, n.To, msg)
	}()

	select {
	case <-ctx.Done():
		return fmt.Errorf("mail send cancelled: %w", ctx.Err())
	case err := <-done:
		return err
	case <-time.After(15 * time.Second):
		return errors.New("mail send timed out after 15s")
	}
}

func (m *smtpMailer) deliver(addr, to, msg string) error {
	var auth smtp.Auth
	if m.cfg.Username != "" {
		auth = smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)
	}

	if m.cfg.UseTLS {
		return m.deliverImplicitTLS(addr, auth, to, msg)
	}

	if err := smtp.SendMail(addr, auth, m.cfg.From, []string{to}, []byte(msg)); err != nil {
		return fmt.Errorf("smtp send failed: %w", err)
	}
	return nil
}

func (m *smtpMailer) deliverImplicitTLS(addr string, auth smtp.Auth, to, msg string) error {
	conn, err := tls.Dial("tcp", addr, &tls.Config{
		ServerName: m.cfg.Host,
		MinVersion: tls.VersionTLS12,
	})
	if err != nil {
		return fmt.Errorf("smtp tls dial failed: %w", err)
	}

	client, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp client init failed: %w", err)
	}
	defer func() { _ = client.Close() }()

	if auth != nil {
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth failed: %w", err)
		}
	}
	if err := client.Mail(m.cfg.From); err != nil {
		return fmt.Errorf("smtp MAIL FROM failed: %w", err)
	}
	if err := client.Rcpt(to); err != nil {
		return fmt.Errorf("smtp RCPT TO failed: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA failed: %w", err)
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return fmt.Errorf("smtp write failed: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp body close failed: %w", err)
	}
	return client.Quit()
}

func buildMessage(from string, n domain.Notification) string {
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + n.To + "\r\n")
	b.WriteString("Subject: " + n.Subject + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=\"utf-8\"\r\n")
	b.WriteString("\r\n")
	b.WriteString(n.Body)
	return b.String()
}
