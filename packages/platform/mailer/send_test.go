package mailer

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/mail"
	"strings"
	"testing"
)

// server speaks just enough SMTP for one message. answer maps a command to its
// reply; "." is the reply to the body, and an empty reply hangs up.
func server(t *testing.T, answer map[string]string) (Sender, <-chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	got := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.WriteString(c, "220 ready\r\n")
		r := bufio.NewReader(c)
		reply := func(cmd, normal string) bool {
			if a, ok := answer[cmd]; ok {
				normal = a
			}
			if normal == "" {
				return false
			}
			_, _ = io.WriteString(c, normal+"\r\n")
			return true
		}
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.Fields(line)[0])
			if cmd == "DATA" {
				if !reply(cmd, "354 go on") {
					return
				}
				var body strings.Builder
				for {
					line, err := r.ReadString('\n')
					if err != nil || line == ".\r\n" {
						break
					}
					body.WriteString(line)
				}
				got <- body.String()
				cmd = "."
			}
			if !reply(cmd, "250 ok") {
				return
			}
		}
	}()
	host, port, _ := net.SplitHostPort(l.Addr().String())
	return NewSender(Config{Host: host, Port: port, FromAddress: "platform@example.test"}, slog.New(slog.DiscardHandler)), got
}

func TestSendMessageCarriesTheBrand(t *testing.T) {
	s, got := server(t, map[string]string{"QUIT": ""}) // hangs up on goodbye
	err := s.SendMessage(context.Background(), Message{To: "c@example.test", Subject: "Votre ligne sera coup\u00e9e\r\nBcc: x@example.test",
		Text: strings.Repeat("a", 3000), HTML: "<p>b</p>", FromName: "Brand, Mobile", ReplyTo: "help@example.test", MessageID: "1@example.test"})
	if err != nil {
		t.Fatalf("an accepted message was reported as an error: %v", err)
	}
	raw := <-got
	for _, line := range strings.Split(raw, "\r\n") {
		if len(line) > 998 {
			t.Fatalf("a line of %d bytes", len(line))
		}
	}
	m, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	from, err := mail.ParseAddress(m.Header.Get("From"))
	if err != nil || from.Name != "Brand, Mobile" || from.Address != "platform@example.test" {
		t.Errorf("from %v, %v", from, err)
	}
	if m.Header.Get("Reply-To") != "help@example.test" || m.Header.Get("Message-ID") != "<1@example.test>" || m.Header.Get("Bcc") != "" {
		t.Errorf("headers %v", m.Header)
	}
}

func TestSendMessageTellsRefusedFromUnknown(t *testing.T) {
	for name, c := range map[string]struct {
		answer map[string]string
		want   error
		code   int
	}{
		"no such mailbox":           {map[string]string{"RCPT": "550 c@example.test unknown"}, ErrRefused, 550},
		"try later":                 {map[string]string{"RCPT": "451 busy"}, nil, 451},
		"refused after the body":    {map[string]string{".": "554 spam"}, ErrRefused, 554},
		"hung up after the body":    {map[string]string{".": ""}, ErrOutcomeUnknown, 0},
		"sender address is refused": {map[string]string{"MAIL": "553 not yours"}, nil, 553},
	} {
		s, _ := server(t, c.answer)
		err := s.SendMessage(context.Background(), Message{To: "c@example.test", Subject: "s", Text: "t", HTML: "h"})
		if err == nil || ReplyCode(err) != c.code {
			t.Errorf("%s: %v", name, err)
		}
		for _, known := range []error{ErrRefused, ErrOutcomeUnknown} {
			if errors.Is(err, known) != (c.want == known) {
				t.Errorf("%s: %v, want %v", name, err, c.want)
			}
		}
	}
}
