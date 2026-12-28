// Package sftpfile reads a provider's SFTP file server (backend #191): it
// lists a folder and previews a file. It never writes, renames or deletes, and
// it talks only to a server presenting the pinned host key.
//
// A preview gives what is needed to learn a file's format without keeping the
// file: size, SHA-256, line count, delimiter, header and a few sample rows in
// which identifiers, secret columns and eSIM activation codes are masked.
package sftpfile

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

var (
	ErrHostKeyMismatch = errors.New("the SFTP server presented a host key other than the pinned one; refusing to connect")
	ErrNoPinnedKey     = errors.New("no host key is pinned for this SFTP server")
	ErrNotAFile        = errors.New("the path is a folder, not a file")
	ErrTooLarge        = errors.New("the file is larger than this operation reads")
	ErrBadAddress      = errors.New("base_url must be sftp://host:port")
)

// Endpoint is one SFTP login.
type Endpoint struct {
	Host          string
	Port          int
	User          string
	Password      string
	HostKeySHA256 string // OpenSSH "SHA256:..." fingerprint
	// HostKeyAlgorithm is the pinned key's type (e.g. ssh-ed25519). A server
	// holds several host keys; the client asks for this type only, so the key
	// it is shown is the one the fingerprint pins.
	HostKeyAlgorithm string
	Timeout          time.Duration
}

// ParseAddress reads host and port from an sftp:// base_url.
func ParseAddress(baseURL string) (string, int, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Scheme != "sftp" || u.Hostname() == "" || u.User != nil {
		return "", 0, ErrBadAddress
	}
	port := 22
	if p := u.Port(); p != "" {
		if port, err = strconv.Atoi(p); err != nil || port < 1 || port > 65535 {
			return "", 0, ErrBadAddress
		}
	}
	return u.Hostname(), port, nil
}

// Entry is one item in a folder.
type Entry struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size_bytes"`
	ModTime time.Time `json:"modified_at"`
	IsDir   bool      `json:"is_dir"`
}

// Preview describes a file without keeping it.
type Preview struct {
	Path       string     `json:"path"`
	Size       int64      `json:"size_bytes"`
	ModTime    time.Time  `json:"modified_at"`
	SHA256     string     `json:"sha256"`
	Gzipped    bool       `json:"gzipped"`
	Text       bool       `json:"text"`
	Lines      int64      `json:"lines"`
	Delimiter  string     `json:"delimiter,omitempty"`
	Header     []string   `json:"header,omitempty"`
	SampleRows [][]string `json:"sample_rows,omitempty"`
	// Complete is false when the file was larger than the read limit: Lines
	// and SHA256 then cover only the part read.
	Complete bool `json:"complete"`
}

// MaxReadBytes bounds how much of one file a preview reads.
const MaxReadBytes int64 = 1 << 30

// dial opens an SSH connection that accepts only the pinned host key.
func dial(ctx context.Context, ep Endpoint) (*ssh.Client, *sftp.Client, error) {
	if strings.TrimSpace(ep.HostKeySHA256) == "" || strings.TrimSpace(ep.HostKeyAlgorithm) == "" {
		return nil, nil, ErrNoPinnedKey
	}
	timeout := ep.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	cfg := &ssh.ClientConfig{
		User: ep.User,
		Auth: []ssh.AuthMethod{
			ssh.Password(ep.Password),
			// Some servers ask through keyboard-interactive; answer every prompt
			// with the password.
			ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range answers {
					answers[i] = ep.Password
				}
				return answers, nil
			}),
		},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != strings.TrimSpace(ep.HostKeySHA256) {
				return ErrHostKeyMismatch
			}
			return nil
		},
		HostKeyAlgorithms: []string{strings.TrimSpace(ep.HostKeyAlgorithm)},
		Timeout:           timeout,
	}
	addr := net.JoinHostPort(ep.Host, strconv.Itoa(ep.Port))
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("connect to the SFTP server: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		_ = conn.Close()
		if errors.Is(err, ErrHostKeyMismatch) || strings.Contains(err.Error(), ErrHostKeyMismatch.Error()) {
			return nil, nil, ErrHostKeyMismatch
		}
		return nil, nil, fmt.Errorf("SFTP login: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	client := ssh.NewClient(c, chans, reqs)
	s, err := sftp.NewClient(client)
	if err != nil {
		_ = client.Close()
		return nil, nil, fmt.Errorf("start SFTP: %w", err)
	}
	return client, s, nil
}

func cleanPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "."
	}
	return path.Clean(p)
}

// List returns a folder's entries, folders first, then by name.
func List(ctx context.Context, ep Endpoint, dir string) ([]Entry, error) {
	sshc, s, err := dial(ctx, ep)
	if err != nil {
		return nil, err
	}
	defer sshc.Close()
	defer s.Close()
	infos, err := s.ReadDir(cleanPath(dir))
	if err != nil {
		return nil, fmt.Errorf("list %q: %w", cleanPath(dir), err)
	}
	out := make([]Entry, 0, len(infos))
	for _, fi := range infos {
		out = append(out, Entry{Name: fi.Name(), Size: fi.Size(), ModTime: fi.ModTime().UTC(), IsDir: fi.IsDir()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// PreviewFile reads a file once, read-only: it hashes the bytes, counts the
// lines and keeps the header and up to sampleRows masked rows.
func PreviewFile(ctx context.Context, ep Endpoint, file string, sampleRows int) (*Preview, error) {
	sshc, s, err := dial(ctx, ep)
	if err != nil {
		return nil, err
	}
	defer sshc.Close()
	defer s.Close()
	p := cleanPath(file)
	fi, err := s.Stat(p)
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", p, err)
	}
	if fi.IsDir() {
		return nil, ErrNotAFile
	}
	f, err := s.Open(p) // read-only
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", p, err)
	}
	defer f.Close()
	out := &Preview{Path: p, Size: fi.Size(), ModTime: fi.ModTime().UTC()}
	if err := describe(f, strings.HasSuffix(strings.ToLower(p), ".gz"), sampleRows, MaxReadBytes, out); err != nil {
		return nil, err
	}
	return out, nil
}

// File is one small file read whole, in memory only.
type File struct {
	Path    string
	ModTime time.Time
	SHA256  string
	Data    []byte
}

// ReadFile reads a whole file of at most maxBytes, read-only. A larger file is
// refused rather than cut short.
func ReadFile(ctx context.Context, ep Endpoint, file string, maxBytes int64) (*File, error) {
	sshc, s, err := dial(ctx, ep)
	if err != nil {
		return nil, err
	}
	defer sshc.Close()
	defer s.Close()
	p := cleanPath(file)
	fi, err := s.Stat(p)
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", p, err)
	}
	if fi.IsDir() {
		return nil, ErrNotAFile
	}
	f, err := s.Open(p) // read-only
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", p, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", p, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrTooLarge
	}
	sum := sha256.Sum256(data)
	return &File{Path: p, ModTime: fi.ModTime().UTC(), SHA256: hex.EncodeToString(sum[:]), Data: data}, nil
}

// describe fills a preview from a file's bytes. Separate from the transport
// so it is tested without a server.
func describe(r io.Reader, gz bool, sampleRows int, maxBytes int64, out *Preview) error {
	if sampleRows < 0 {
		sampleRows = 0
	}
	if sampleRows > 20 {
		sampleRows = 20
	}
	h := sha256.New()
	limited := &io.LimitedReader{R: r, N: maxBytes + 1}
	raw := io.TeeReader(limited, h)
	var text io.Reader = raw
	if gz {
		zr, err := gzip.NewReader(raw)
		if err != nil {
			return fmt.Errorf("the file is named .gz but is not gzip: %w", err)
		}
		defer zr.Close()
		text, out.Gzipped = zr, true
	}
	sc := bufio.NewScanner(text)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	out.Text = true
	var lines int64
	var secret []bool // columns whose name says they hold a secret
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		lines++
		if lines == 1 {
			line = strings.TrimPrefix(line, "\ufeff")
			if !utf8.ValidString(line) || strings.ContainsRune(line, 0) {
				out.Text = false
				break
			}
			out.Delimiter = detectDelimiter(line)
			out.Header = split(line, out.Delimiter)
			secret = make([]bool, len(out.Header))
			for i := range out.Header {
				secret[i] = secretColumn.MatchString(out.Header[i])
				// A file without a header has data in its first line.
				out.Header[i] = Mask(out.Header[i])
			}
			continue
		}
		if int(lines-1) <= sampleRows && strings.TrimSpace(line) != "" {
			cells := split(line, out.Delimiter)
			for i := range cells {
				if i < len(secret) && secret[i] {
					cells[i] = hidden(cells[i])
				} else {
					cells[i] = Mask(cells[i])
				}
			}
			out.SampleRows = append(out.SampleRows, cells)
		}
	}
	if err := sc.Err(); err != nil && out.Text {
		return fmt.Errorf("read the file: %w", err)
	}
	_, _ = io.Copy(io.Discard, raw) // hash whatever the scan did not read
	out.Lines = lines
	out.Complete = limited.N > 0
	out.SHA256 = hex.EncodeToString(h.Sum(nil))
	if !out.Text {
		out.Header, out.SampleRows, out.Delimiter = nil, nil, ""
	}
	return nil
}

func detectDelimiter(line string) string {
	best, n := "", 0
	for _, d := range []string{",", ";", "|", "\t"} {
		if c := strings.Count(line, d); c > n {
			best, n = d, c
		}
	}
	return best
}

func split(line, delim string) []string {
	if delim == "" {
		return []string{strings.TrimSpace(line)}
	}
	parts := strings.Split(line, delim)
	for i := range parts {
		parts[i] = strings.Trim(strings.TrimSpace(parts[i]), `"`)
	}
	return parts
}

var (
	digitRun = regexp.MustCompile(`[0-9]{4,}`)
	// secretColumn names columns never shown, whatever they hold: PINs, PUKs,
	// eSIM activation codes and SIM keys.
	secretColumn = regexp.MustCompile(`(?i)(^|[^a-z])(pin|puk|adm|ki|opc?|qr)[0-9]*($|[^a-z])|activation_?code|^qr|confirmation|password|secret|token|key`)
	// activationCode is an SGP.22 eSIM activation code (LPA:1$server$id): with
	// it anyone can install the profile, so nothing of it is shown.
	activationCode = regexp.MustCompile(`(?i)(LPA:)?1\$[^\s]+`)
	codeRun        = regexp.MustCompile(`[A-Za-z0-9-]{12,}`)
)

const hiddenText = "***"

func hidden(cell string) string {
	if cell == "" {
		return ""
	}
	return hiddenText
}

// Mask hides identifiers in a sample cell: an eSIM activation code and a run
// of 12 or more characters mixing letters and digits (a code or key) are hidden
// entirely; a run of 8 or more digits keeps only its last 4; a run of 4 to 7
// digits (a PIN, a short code) is hidden entirely.
func Mask(cell string) string {
	cell = activationCode.ReplaceAllString(cell, hiddenText)
	cell = codeRun.ReplaceAllStringFunc(cell, func(c string) string {
		if strings.ContainsAny(c, "0123456789") && strings.IndexFunc(c, unicode.IsLetter) >= 0 {
			return hiddenText
		}
		return c
	})
	return digitRun.ReplaceAllStringFunc(cell, func(d string) string {
		if len(d) >= 8 {
			return strings.Repeat("*", len(d)-4) + d[len(d)-4:]
		}
		return strings.Repeat("*", len(d))
	})
}
