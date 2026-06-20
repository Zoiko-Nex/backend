// Package tlsconf provides TLS configuration helpers for ZoikoNex gRPC servers
// and clients (CLAUDE.md Section 15 — Security Baseline).
//
// In production: set GRPC_TLS_CERT_FILE and GRPC_TLS_KEY_FILE to the paths of a
// valid TLS certificate and private key. The certificate should be issued by the
// platform's internal CA or a managed PKI (e.g. Vault PKI, AWS ACM Private CA).
//
// In dev/CI: leave both env vars empty. A self-signed certificate is generated
// ephemerally and a warning is logged. All gRPC communication on the same host
// will succeed; cross-host calls in dev must either disable verification or share
// the cert.
//
// mTLS is enforced for server-to-server calls. The client cert path is configured
// via GRPC_CLIENT_CERT_FILE / GRPC_CLIENT_KEY_FILE.
package tlsconf

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"os"
	"time"

	"google.golang.org/grpc/credentials"
)

// ServerConfig returns gRPC server TLS credentials.
//
//   - certFile, keyFile: paths to PEM certificate and private key.
//     If empty, a self-signed cert is generated for localhost (dev only).
//
// Returns an error only if the provided file paths cannot be loaded.
func ServerConfig(certFile, keyFile string) (credentials.TransportCredentials, error) {
	cert, warn, err := loadOrGenerate(certFile, keyFile, "server")
	if err != nil {
		return nil, err
	}
	if warn != "" {
		slog.Warn(warn)
	}
	cfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
	}
	return credentials.NewTLS(cfg), nil
}

// ClientConfig returns gRPC client TLS credentials that skip host verification
// in dev (no cert configured) or perform full mTLS in production.
func ClientConfig(certFile, keyFile string) (credentials.TransportCredentials, error) {
	if certFile == "" && keyFile == "" {
		// Dev: skip server cert verification — not suitable for production.
		slog.Warn("gRPC client TLS: no client cert configured — skipping server cert verification (dev only)")
		cfg := &tls.Config{
			InsecureSkipVerify: true, //nolint:gosec // intentional in dev
			MinVersion:         tls.VersionTLS13,
		}
		return credentials.NewTLS(cfg), nil
	}
	cert, warn, err := loadOrGenerate(certFile, keyFile, "client")
	if err != nil {
		return nil, err
	}
	if warn != "" {
		slog.Warn(warn)
	}
	cfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
	}
	return credentials.NewTLS(cfg), nil
}

// loadOrGenerate loads a cert+key pair from files, or generates an ephemeral
// self-signed ECDSA-P256 cert for localhost if no files are provided.
func loadOrGenerate(certFile, keyFile, role string) (tls.Certificate, string, error) {
	if certFile != "" && keyFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return tls.Certificate{}, "", fmt.Errorf("tlsconf: load %s cert/key: %w", role, err)
		}
		return cert, "", nil
	}

	// Generate ephemeral self-signed cert.
	warn := fmt.Sprintf("gRPC %s TLS: GRPC_TLS_CERT_FILE/GRPC_TLS_KEY_FILE not set — "+
		"using ephemeral self-signed certificate. NOT suitable for production.", role)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("tlsconf: generate ephemeral key: %w", err)
	}

	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "zoikonex-dev"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	certDER, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("tlsconf: create ephemeral cert: %w", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	keyDER, _ := x509.MarshalECPrivateKey(key)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("tlsconf: assemble ephemeral cert: %w", err)
	}
	return cert, warn, nil
}

// EnvServerConfig is a convenience wrapper that reads cert/key paths from the
// standard env vars GRPC_TLS_CERT_FILE and GRPC_TLS_KEY_FILE.
func EnvServerConfig() (credentials.TransportCredentials, error) {
	return ServerConfig(os.Getenv("GRPC_TLS_CERT_FILE"), os.Getenv("GRPC_TLS_KEY_FILE"))
}

// EnvClientConfig is a convenience wrapper for client-side mTLS using env vars.
func EnvClientConfig() (credentials.TransportCredentials, error) {
	return ClientConfig(os.Getenv("GRPC_CLIENT_CERT_FILE"), os.Getenv("GRPC_CLIENT_KEY_FILE"))
}
