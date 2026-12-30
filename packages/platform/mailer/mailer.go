// Package mailer provides outbound email (identity-tenancy invite links and
// account notices, integration-ecosystem customer alert fallback). It
// offers an SMTP implementation (implicit TLS on 465 or
// STARTTLS) and a log-only fallback used when SMTP is not configured. The
// fallback never logs message bodies and reports every send as not delivered.
package mailer

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"slices"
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
	return m.SendMessage(ctx, Message{To: to, Subject: subject, HTML: htmlBody, Text: textBody, FromName: m.cfg.FromName})
}

// Message is one email with its own sender name and addresses.
type Message struct {
	To, Subject, HTML, Text string
	FromName                string
	FromAddress             string // empty: the server's own address
	ReplyTo                 string
	MessageID               string // the Message-ID header, without the angle brackets
	Attachment              *Attachment
}

// Attachment is one file sent with a message.
type Attachment struct {
	Name, ContentType string
	Body              []byte
}

// Sender sends with a sender name per message, as a brand's email needs.
type Sender interface {
	SendMessage(ctx context.Context, m Message) error
}

func NewSender(cfg Config, logger *slog.Logger) Sender { return &smtpMailer{cfg: cfg, logger: logger} }

var (
	// ErrRefused: the mail server refused this message or recipient for good.
	ErrRefused = errors.New("the mail server refused the message")
	// ErrOutcomeUnknown: the whole message was handed over but no answer came
	// back, so it may have been accepted. Sending again could send it twice.
	ErrOutcomeUnknown = errors.New("the mail server did not say whether it accepted the message")
)

// ReplyCode is the mail server's code in err, or 0. The server's text can
// repeat the recipient's address, so callers keep the code only.
func ReplyCode(err error) int {
	var r *textproto.Error
	if errors.As(err, &r) {
		return r.Code
	}
	return 0
}

func (m *smtpMailer) SendMessage(ctx context.Context, msg Message) error {
	if msg.FromAddress == "" {
		msg.FromAddress = m.cfg.FromAddress
	}
	deadline := time.Now().Add(15 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	c, err := m.connect(deadline)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	if err := c.Mail(msg.FromAddress); err != nil {
		return fmt.Errorf("smtp: mail from: %w", err)
	}
	if err := c.Rcpt(msg.To); err != nil {
		return refusal("rcpt to", err)
	}
	w, err := c.Data()
	if err != nil {
		return refusal("data", err)
	}
	if _, err := w.Write(buildMIME(msg)); err != nil {
		return fmt.Errorf("smtp: write body: %w", err)
	}
	if err := w.Close(); err != nil {
		if ReplyCode(err) == 0 {
			return fmt.Errorf("%w: %v", ErrOutcomeUnknown, err)
		}
		return refusal("body", err)
	}
	// Accepted. A failed goodbye does not change that.
	_ = c.Quit()
	return nil
}

func refusal(stage string, err error) error {
	if ReplyCode(err) >= 500 {
		return fmt.Errorf("%w: %s: %w", ErrRefused, stage, err)
	}
	return fmt.Errorf("smtp: %s: %w", stage, err)
}

// connect opens a signed-in session: TLS from the start, or STARTTLS when the
// server offers it.
func (m *smtpMailer) connect(deadline time.Time) (*smtp.Client, error) {
	addr := net.JoinHostPort(m.cfg.Host, m.cfg.Port)
	tlsCfg := &tls.Config{ServerName: m.cfg.Host, MinVersion: tls.VersionTLS12}
	dialer := &net.Dialer{Deadline: deadline}
	var conn net.Conn
	var err error
	if m.cfg.UseTLS {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("smtp: dial %s: %w", addr, err)
	}
	_ = conn.SetDeadline(deadline)
	c, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("smtp: new client: %w", err)
	}
	if ok, _ := c.Extension("STARTTLS"); ok && !m.cfg.UseTLS {
		if err := c.StartTLS(tlsCfg); err != nil {
			_ = c.Close()
			return nil, fmt.Errorf("smtp: starttls: %w", err)
		}
	}
	if m.cfg.Username != "" {
		if ok, _ := c.Extension("AUTH"); ok {
			if err := c.Auth(smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)); err != nil {
				_ = c.Close()
				return nil, fmt.Errorf("smtp: auth: %w", err)
			}
		}
	}
	return c, nil
}

// buildMIME assembles a multipart/alternative message with plain-text and HTML
// parts, inside a multipart/mixed one when a file goes with it. Names and subjects outside ASCII are encoded (RFC 2047), and so is the
// body, because a mail server may cut or refuse a line over 998 bytes.
func buildMIME(m Message) []byte {
	const boundary, outer = "zoikonex_alt_boundary_9f2c", "zoikonex_mixed_boundary_9f2c"
	var b bytes.Buffer
	from := m.FromAddress
	if m.FromName != "" {
		from = (&mail.Address{Name: m.FromName, Address: m.FromAddress}).String()
	}
	header := func(name, value string) {
		if value != "" {
			b.WriteString(name + ": " + strings.NewReplacer("\r", "", "\n", "").Replace(value) + "\r\n")
		}
	}
	header("From", from)
	header("To", m.To)
	header("Reply-To", m.ReplyTo)
	header("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	header("Date", time.Now().UTC().Format(time.RFC1123Z))
	if m.MessageID != "" {
		header("Message-ID", "<"+m.MessageID+">")
	}
	header("MIME-Version", "1.0")
	if m.Attachment != nil {
		header("Content-Type", `multipart/mixed; boundary="`+outer+`"`)
		b.WriteString("\r\n--" + outer + "\r\n")
	}
	header("Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
	b.WriteString("\r\n")
	for _, part := range []struct{ kind, body string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
		b.WriteString("--" + boundary + "\r\n")
		header("Content-Type", part.kind+`; charset="UTF-8"`)
		header("Content-Transfer-Encoding", "quoted-printable")
		b.WriteString("\r\n")
		q := quotedprintable.NewWriter(&b)
		_, _ = q.Write([]byte(part.body))
		_ = q.Close()
		b.WriteString("\r\n\r\n")
	}
	b.WriteString("--" + boundary + "--\r\n")
	if a := m.Attachment; a != nil {
		b.WriteString("--" + outer + "\r\n")
		header("Content-Type", a.ContentType)
		header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Name}))
		header("Content-Transfer-Encoding", "base64")
		b.WriteString("\r\n")
		for line := range slices.Chunk([]byte(base64.StdEncoding.EncodeToString(a.Body)), 76) {
			b.Write(line)
			b.WriteString("\r\n")
		}
		b.WriteString("--" + outer + "--\r\n")
	}
	return b.Bytes()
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
// invite and password-link tokens, which must never reach the logs. It used to
// log the full text body and return nil, so the API reported credentials as
// emailed when they had only been written to the log.
func (m *logMailer) Send(ctx context.Context, to, subject, htmlBody, textBody string) error {
	m.logger.Warn("email not sent: SMTP is not configured",
		slog.String("to", to),
		slog.String("subject", subject),
	)
	return ErrNotDelivered
}
