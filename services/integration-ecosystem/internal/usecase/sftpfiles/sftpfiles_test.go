package sftpfiles

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/adapter/sftpfile"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
)

type fakeConnectors struct{ c *connector.Connector }

func (f fakeConnectors) Create(context.Context, *connector.Connector) error { return nil }
func (f fakeConnectors) GetByID(_ context.Context, id string) (*connector.Connector, error) {
	if f.c == nil || f.c.ConnectorID != id {
		return nil, nil
	}
	c := *f.c
	return &c, nil
}
func (f fakeConnectors) ListByTenant(context.Context, string, string, string) ([]connector.Connector, error) {
	return nil, nil
}
func (f fakeConnectors) Update(context.Context, *connector.Connector) error { return nil }

type fakeCreds struct {
	asked string
	cred  *domcred.Credential
	err   error
}

func (f *fakeCreds) Resolve(_ context.Context, path string) (*domcred.Credential, error) {
	f.asked = path
	if f.err != nil {
		return nil, f.err
	}
	if f.cred == nil {
		return nil, domcred.ErrNotFound
	}
	return f.cred, nil
}
func (f *fakeCreds) Name() string { return "fake" }

type fakeServer struct {
	ep      sftpfile.Endpoint
	entries []sftpfile.Entry
	files   map[string]string
}

func (s *fakeServer) Read(_ context.Context, ep sftpfile.Endpoint, file string, _ int64) (*sftpfile.File, error) {
	s.ep = ep
	data, ok := s.files[file]
	if !ok {
		return nil, errors.New("no such file")
	}
	return &sftpfile.File{Path: file, SHA256: strings.Repeat("ab", 32), ModTime: time.Unix(1700000000, 0).UTC(), Data: []byte(data)}, nil
}

func (s *fakeServer) List(_ context.Context, ep sftpfile.Endpoint, _ string) ([]sftpfile.Entry, error) {
	s.ep = ep
	if s.entries != nil {
		return s.entries, nil
	}
	return []sftpfile.Entry{{Name: "inventory", IsDir: true}}, nil
}
func (s *fakeServer) Preview(_ context.Context, ep sftpfile.Endpoint, file string, _ int) (*sftpfile.Preview, error) {
	s.ep = ep
	return &sftpfile.Preview{Path: file}, nil
}

func sftpConnector() *connector.Connector {
	return &connector.Connector{ConnectorID: "c1", TenantID: "t1", ConnectorType: "MFT_SFTP", ProviderName: "mvnoc_sftp",
		AuthType: "SSH_PASSWORD", BaseURL: "sftp://cdr.mvnoc.ai:10022", Status: connector.StatusDraft, TimeoutMs: 60000,
		VaultCredentialPath: "zoikonex/tenants/OTHER/connectors/c9/production"}
}

func TestUnitListUsesTheDerivedLoginAndThePinnedKey(t *testing.T) {
	creds := &fakeCreds{cred: &domcred.Credential{Username: "zoiko", Password: "pw"}}
	srv := &fakeServer{}
	u := New(fakeConnectors{c: sftpConnector()}, creds, "zoikonex", srv)
	if _, err := u.ListFiles(context.Background(), "c1", ""); err != nil {
		t.Fatal(err)
	}
	if creds.asked != "zoikonex/tenants/t1/connectors/c1/production" {
		t.Fatalf("read the login at %q: only the path derived for this tenant and connector may be used", creds.asked)
	}
	if srv.ep.Host != "cdr.mvnoc.ai" || srv.ep.Port != 10022 || srv.ep.User != "zoiko" ||
		srv.ep.HostKeySHA256 != "SHA256:sxBeVw23hVpFIFhnClGlwR/cDDuBtzeZHec9n5oMHP8" || srv.ep.HostKeyAlgorithm != "ssh-ed25519" {
		t.Fatalf("endpoint %+v", srv.ep)
	}
}

func TestUnitConnectorChecks(t *testing.T) {
	good := &fakeCreds{cred: &domcred.Credential{Username: "u", Password: "p"}}
	cases := map[string]struct {
		mutate func(*connector.Connector)
		creds  *fakeCreds
		want   error
	}{
		"not an SFTP connector":         {func(c *connector.Connector) { c.ConnectorType = "MVNE_PLATFORM" }, good, ErrNotSFTP},
		"suspended":                     {func(c *connector.Connector) { c.Status = connector.StatusSuspended }, good, ErrNotUsable},
		"provider not in the catalogue": {func(c *connector.Connector) { c.ProviderName = "someone_else" }, good, ErrNotPinned},
		"pointed at another host":       {func(c *connector.Connector) { c.BaseURL = "sftp://evil.example:10022" }, good, ErrNotPinned},
		"pointed at another port":       {func(c *connector.Connector) { c.BaseURL = "sftp://cdr.mvnoc.ai:22" }, good, ErrNotPinned},
		"no login stored":               {nil, &fakeCreds{}, ErrNoCredential},
		"credential store sealed":       {nil, &fakeCreds{err: errors.New("vault read returned status 503")}, ErrStoreUnavailable},
		"login without a password":      {nil, &fakeCreds{cred: &domcred.Credential{Username: "u"}}, ErrNoCredential},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			conn := sftpConnector()
			if c.mutate != nil {
				c.mutate(conn)
			}
			srv := &fakeServer{}
			_, err := New(fakeConnectors{c: conn}, c.creds, "zoikonex", srv).PreviewFile(context.Background(), "c1", "x.csv", 5)
			if !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
			if errors.Is(c.want, ErrStoreUnavailable) && errors.Is(err, ErrNoCredential) {
				t.Fatal("a store outage was reported as a missing login")
			}
			if srv.ep.Host != "" {
				t.Fatal("the server was contacted despite the refusal")
			}
		})
	}
	if _, err := New(fakeConnectors{}, good, "zoikonex", &fakeServer{}).ListFiles(context.Background(), "nope", ""); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}
