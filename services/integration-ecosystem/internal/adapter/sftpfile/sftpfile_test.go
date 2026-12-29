package sftpfile

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const csv = "ICCID,MSISDN,SIM_TYPE,STATUS,PIN\n" +
	"89012401871155566664,5553335555,ESIM,AVAILABLE,1234\n" +
	"89012401871155566665,,PHYSICAL,AVAILABLE,4321\n" +
	"89012401871155566666,,PHYSICAL,ACTIVE,9999\n"

func TestDescribeReadsTheFormatAndMasksIdentifiers(t *testing.T) {
	var p Preview
	if err := describe(strings.NewReader(csv), false, 2, MaxReadBytes, &p); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(csv))
	if p.SHA256 != hex.EncodeToString(sum[:]) || p.Lines != 4 || !p.Complete || !p.Text || p.Delimiter != "," {
		t.Fatalf("%+v", p)
	}
	if strings.Join(p.Header, "|") != "ICCID|MSISDN|SIM_TYPE|STATUS|PIN" || len(p.SampleRows) != 2 {
		t.Fatalf("header %v rows %v", p.Header, p.SampleRows)
	}
	row := p.SampleRows[0]
	if row[0] != "****************6664" || row[1] != "******5555" || row[2] != "ESIM" || row[4] != "***" {
		t.Fatalf("masking %v", row)
	}
}

func TestDescribeHandlesPipeGzipBinaryAndTheReadLimit(t *testing.T) {
	var p Preview
	_ = describe(strings.NewReader("a|b|c\n1|2|3\n"), false, 5, MaxReadBytes, &p)
	if p.Delimiter != "|" || len(p.Header) != 3 {
		t.Fatalf("pipe %+v", p)
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte(csv))
	_ = zw.Close()
	raw := buf.Bytes()
	p = Preview{}
	if err := describe(bytes.NewReader(raw), true, 1, MaxReadBytes, &p); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if !p.Gzipped || p.Lines != 4 || p.SHA256 != hex.EncodeToString(sum[:]) || len(p.SampleRows) != 1 {
		t.Fatalf("gzip: hash must cover the file as stored %+v", p)
	}
	p = Preview{}
	_ = describe(bytes.NewReader([]byte{0x50, 0x4b, 0x03, 0x04, 0x00, 0x00, 0x01}), false, 5, MaxReadBytes, &p)
	if p.Text || p.Header != nil || p.SampleRows != nil {
		t.Fatalf("binary file previewed as text %+v", p)
	}
	p = Preview{}
	_ = describe(strings.NewReader(csv), false, 0, 10, &p)
	if p.Complete {
		t.Fatal("a file over the read limit must be reported incomplete")
	}
}

func TestParseAddress(t *testing.T) {
	if h, p, err := ParseAddress("sftp://cdr.example.test:10022"); err != nil || h != "cdr.example.test" || p != 10022 {
		t.Fatalf("%s %d %v", h, p, err)
	}
	for _, bad := range []string{"https://x:1", "sftp://user:pw@x:22", "sftp://x:99999", "sftp://"} {
		if _, _, err := ParseAddress(bad); !errors.Is(err, ErrBadAddress) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// startServer runs an SSH server with a read-only SFTP subsystem over dir,
// accepting one user and password.
func startServer(t *testing.T, dir, user, password string) (host string, port int, fingerprint string) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	// Like the real server, hold an ECDSA key too: the client must ask for
	// the pinned type, or it is shown the other key and refuses.
	ecKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecSigner, err := ssh.NewSignerFromKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if c.User() == user && string(pw) == password {
			return nil, nil
		}
		return nil, errors.New("denied")
	}}
	cfg.AddHostKey(ecSigner)
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					if ch.ChannelType() != "session" {
						_ = ch.Reject(ssh.UnknownChannelType, "")
						continue
					}
					c, in, err := ch.Accept()
					if err != nil {
						return
					}
					go func() {
						for req := range in {
							ok := req.Type == "subsystem" && string(req.Payload[4:]) == "sftp"
							_ = req.Reply(ok, nil)
							if ok {
								srv, err := sftp.NewServer(c, sftp.WithServerWorkingDirectory(dir), sftp.ReadOnly())
								if err == nil {
									_ = srv.Serve()
								}
								_ = c.Close()
							}
						}
					}()
				}
			}()
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port, ssh.FingerprintSHA256(signer.PublicKey())
}

func TestListAndPreviewOverRealSFTPWithThePinnedKey(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "inventory"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inventory", "sims.csv"), []byte(csv), 0o644); err != nil {
		t.Fatal(err)
	}
	host, port, fp := startServer(t, dir, "zoiko", "s3cret")
	ep := Endpoint{Host: host, Port: port, User: "zoiko", Password: "s3cret", HostKeySHA256: fp,
		HostKeyAlgorithm: ssh.KeyAlgoED25519, Timeout: 10 * time.Second}
	ctx := context.Background()

	entries, err := List(ctx, ep, "")
	if err != nil || len(entries) != 1 || entries[0].Name != "inventory" || !entries[0].IsDir {
		t.Fatalf("root %+v %v", entries, err)
	}
	entries, err = List(ctx, ep, "inventory")
	if err != nil || len(entries) != 1 || entries[0].Name != "sims.csv" || entries[0].Size != int64(len(csv)) {
		t.Fatalf("inventory %+v %v", entries, err)
	}
	p, err := PreviewFile(ctx, ep, "inventory/sims.csv", 3)
	if err != nil || p.Lines != 4 || len(p.SampleRows) != 3 || p.Header[0] != "ICCID" {
		t.Fatalf("preview %+v %v", p, err)
	}
	if _, err := PreviewFile(ctx, ep, "inventory", 3); !errors.Is(err, ErrNotAFile) {
		t.Fatalf("folder previewed: %v", err)
	}

	wrongKey := ep
	wrongKey.HostKeySHA256 = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if _, err := List(ctx, wrongKey, ""); !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("another host key must be refused: %v", err)
	}
	ecdsaAsked := ep
	ecdsaAsked.HostKeyAlgorithm = ssh.KeyAlgoECDSA256
	if _, err := List(ctx, ecdsaAsked, ""); !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("asking for another key type must show another key and be refused: %v", err)
	}
	noPin := ep
	noPin.HostKeySHA256 = ""
	if _, err := List(ctx, noPin, ""); !errors.Is(err, ErrNoPinnedKey) {
		t.Fatalf("no pin must be refused: %v", err)
	}
	wrongPw := ep
	wrongPw.Password = "nope"
	if _, err := List(ctx, wrongPw, ""); err == nil || strings.Contains(err.Error(), "nope") {
		t.Fatalf("wrong password: %v", err)
	}
}

// An eSIM activation code lets anyone install the profile: no part of it, nor
// a PIN or PUK, may appear in a preview, with or without a header line.
func TestPreviewShowsNoActivationCodePINOrPUK(t *testing.T) {
	const code = "LPA:1$smdp.example.test$AB9CD-3X1NO-N3HOT-7V1EL"
	const bare = "7B2CB8FA88A576F9E2B1BB15E7CEB4D9"
	row := "8999000000000000011,310990000000001,0,12345678,7,87654321," + code + "," + bare + "\n"
	for name, file := range map[string]string{
		"with a header":    "SIM,IMSI,PIN1,PUK1,PIN2,PUK2,QRActivationCode,Extra\n" + row,
		"without a header": row + row,
	} {
		var p Preview
		if err := describe(strings.NewReader(file), false, 5, MaxReadBytes, &p); err != nil {
			t.Fatal(err)
		}
		shown := strings.Join(p.Header, ",")
		for _, r := range p.SampleRows {
			shown += "\n" + strings.Join(r, ",")
		}
		for _, leak := range []string{"smdp", "AB9CD", "3X1NO", "7V1EL", "7B2C", "EB4D9", "899900", "310990"} {
			if strings.Contains(shown, leak) {
				t.Errorf("%s: %q is shown in %s", name, leak, shown)
			}
		}
		if name == "with a header" {
			if p.Header[6] != "QRActivationCode" || p.Header[3] != "PUK1" {
				t.Errorf("column names must stay readable: %v", p.Header)
			}
			r := p.SampleRows[0]
			if r[2] != "***" || r[3] != "***" || r[4] != "***" || !strings.HasSuffix(r[0], "0011") {
				t.Errorf("row %v", r)
			}
		}
	}
	for _, plain := range []string{"DriverX-Mobile", "ACTIVE", "NO_CDR", "MVNO Connect", "USAGE_DATE", "SUBSCRIBER_STATE"} {
		if Mask(plain) != plain {
			t.Errorf("%q must stay readable, got %q", plain, Mask(plain))
		}
	}
	for _, c := range []string{"PIN1", "PUK2", "ActivationCode", "QRActivationCode", "activation_code", "Ki", "OPc", "ADM1"} {
		if !secretColumn.MatchString(c) {
			t.Errorf("column %q must be hidden", c)
		}
	}
	for _, c := range []string{"ICCID", "SIM", "MSISDN", "SHIPPING", "ACTIVATION_DATE", "ActivateByDate", "SKU"} {
		if secretColumn.MatchString(c) {
			t.Errorf("column %q must not be hidden", c)
		}
	}
}

func TestReadFileRefusesALargerFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sims.csv"), []byte(csv), 0o644); err != nil {
		t.Fatal(err)
	}
	host, port, fp := startServer(t, dir, "zoiko", "s3cret")
	ep := Endpoint{Host: host, Port: port, User: "zoiko", Password: "s3cret", HostKeySHA256: fp,
		HostKeyAlgorithm: ssh.KeyAlgoED25519, Timeout: 10 * time.Second}
	f, err := ReadFile(context.Background(), ep, "sims.csv", int64(len(csv)))
	sum := sha256.Sum256([]byte(csv))
	if err != nil || string(f.Data) != csv || f.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("%+v %v", f, err)
	}
	if _, err := ReadFile(context.Background(), ep, "sims.csv", int64(len(csv))-1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a cut-short file must be refused: %v", err)
	}
}
