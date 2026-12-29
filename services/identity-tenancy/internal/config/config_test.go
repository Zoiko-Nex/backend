package config

import (
	"net"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The gRPC services do not authenticate callers yet, so until they do the
// listener must stay on loopback (temporary containment).

func TestGRPCDefaultsToLoopback(t *testing.T) {
	t.Setenv("GRPC_ADDR", "") // envOrDefault treats empty as unset

	cfg := Load()
	if cfg.GRPCAddr != "127.0.0.1:50051" {
		t.Fatalf("default GRPCAddr = %q, want 127.0.0.1:50051", cfg.GRPCAddr)
	}
	host, port, err := net.SplitHostPort(cfg.GRPCAddr)
	if err != nil {
		t.Fatalf("default GRPCAddr %q: %v", cfg.GRPCAddr, err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		t.Errorf("default gRPC host %q is not a loopback IP", host)
	}
	if port != "50051" {
		t.Errorf("default gRPC port = %q, want 50051", port)
	}

	// The host really binds loopback only (port 0, so a running server or
	// another test cannot collide with it).
	lis, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatalf("listen on default gRPC host: %v", err)
	}
	defer lis.Close()
	if ip := lis.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() {
		t.Errorf("default gRPC host bound %v, not loopback", ip)
	}
}

func TestHTTPDefaultUnchanged(t *testing.T) {
	t.Setenv("HTTP_ADDR", "")
	if got := Load().HTTPAddr; got != ":8080" {
		t.Errorf("default HTTPAddr = %q, want :8080", got)
	}
}

// Both compose files must keep identity-tenancy's gRPC on loopback and must
// not publish 50051, while HTTP 8080 stays published.
func TestComposeKeepsIdentityGRPCContained(t *testing.T) {
	for _, path := range []string{
		"../../../../docker-compose.yml",
		"../../../../deployments/docker-compose.production.yml",
	} {
		t.Run(path, func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read compose file: %v", err)
			}
			compose := strings.ReplaceAll(string(raw), "\r\n", "\n")
			start := strings.Index(compose, "\n  identity-tenancy:\n")
			if start < 0 {
				t.Fatal("identity-tenancy service not found")
			}
			block := compose[start+1:]
			if end := regexp.MustCompile(`\n  [a-z][a-z0-9-]*:\n`).FindStringIndex(block[1:]); end != nil {
				block = block[:end[0]+1]
			}

			addrs := regexp.MustCompile(`(?m)^      GRPC_ADDR:\s*(\S+)\s*$`).FindAllStringSubmatch(block, -1)
			if len(addrs) != 1 {
				t.Fatalf("want exactly one GRPC_ADDR for identity-tenancy, found %d", len(addrs))
			}
			if addrs[0][1] != "127.0.0.1:50051" {
				t.Errorf("GRPC_ADDR = %q, want 127.0.0.1:50051 (no ${...} override)", addrs[0][1])
			}

			ports := regexp.MustCompile(`(?m)^      - "([^"]+)"`).FindAllStringSubmatch(block, -1)
			http := false
			for _, p := range ports {
				if strings.Contains(p[1], "50051") {
					t.Errorf("gRPC port is published: %q", p[1])
				}
				if p[1] == "8080:8080" {
					http = true
				}
			}
			if !http {
				t.Error(`HTTP port "8080:8080" is no longer published`)
			}
		})
	}
}
