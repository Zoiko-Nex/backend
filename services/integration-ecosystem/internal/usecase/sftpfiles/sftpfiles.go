// Package sftpfiles lists and previews files on a tenant's MFT_SFTP connector
// (backend #191): read-only, through the pinned host key, with the login from
// the connector's own Vault path.
package sftpfiles

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/adapter/sftpfile"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	"zoikonex/integration-ecosystem/internal/domain/providercatalog"
)

var (
	ErrNotFound     = errors.New("connector not found")
	ErrNotSFTP      = errors.New("this connector is not an MFT_SFTP file connector")
	ErrNotUsable    = errors.New("this connector is suspended or retired")
	ErrNoCredential = errors.New("no SFTP login is stored for this connector; submit it through onboarding")
	// ErrStoreUnavailable: the credential store could not be read, so whether a
	// login is stored is unknown (#220).
	ErrStoreUnavailable = errors.New("the credential store cannot be read")
	ErrNotPinned        = errors.New("the connector's server is not in the provider catalogue with a pinned host key")
)

// FileServer is the SFTP transport (sftpfile in production).
type FileServer interface {
	List(ctx context.Context, ep sftpfile.Endpoint, dir string) ([]sftpfile.Entry, error)
	Preview(ctx context.Context, ep sftpfile.Endpoint, file string, sampleRows int) (*sftpfile.Preview, error)
	Read(ctx context.Context, ep sftpfile.Endpoint, file string, maxBytes int64) (*sftpfile.File, error)
}

type liveServer struct{}

func (liveServer) List(ctx context.Context, ep sftpfile.Endpoint, dir string) ([]sftpfile.Entry, error) {
	return sftpfile.List(ctx, ep, dir)
}
func (liveServer) Preview(ctx context.Context, ep sftpfile.Endpoint, file string, rows int) (*sftpfile.Preview, error) {
	return sftpfile.PreviewFile(ctx, ep, file, rows)
}
func (liveServer) Read(ctx context.Context, ep sftpfile.Endpoint, file string, maxBytes int64) (*sftpfile.File, error) {
	return sftpfile.ReadFile(ctx, ep, file, maxBytes)
}

// LiveServer is the real SFTP transport.
func LiveServer() FileServer { return liveServer{} }

// Usecase reads SFTP connectors.
type Usecase struct {
	connectors connector.ConnectorRepository
	creds      domcred.Resolver
	vaultMount string
	server     FileServer
}

// New builds the usecase.
func New(connectors connector.ConnectorRepository, creds domcred.Resolver, vaultMount string, server FileServer) *Usecase {
	return &Usecase{connectors: connectors, creds: creds, vaultMount: vaultMount, server: server}
}

// ListFiles lists a folder on the connector's server.
func (u *Usecase) ListFiles(ctx context.Context, connectorID, dir string) ([]sftpfile.Entry, error) {
	ep, err := u.endpoint(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	return u.server.List(ctx, *ep, dir)
}

// PreviewFile describes a file on the connector's server.
func (u *Usecase) PreviewFile(ctx context.Context, connectorID, file string, sampleRows int) (*sftpfile.Preview, error) {
	ep, err := u.endpoint(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	return u.server.Preview(ctx, *ep, file, sampleRows)
}

func (u *Usecase) endpoint(ctx context.Context, connectorID string) (*sftpfile.Endpoint, error) {
	conn, err := u.connectors.GetByID(ctx, connectorID) // tenant-scoped
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, ErrNotFound
	}
	if !strings.EqualFold(conn.ConnectorType, connector.ConnectorTypeSFTP) {
		return nil, ErrNotSFTP
	}
	switch conn.Status {
	case connector.StatusSuspended, connector.StatusDecommissioning, connector.StatusArchived:
		return nil, ErrNotUsable
	}
	// The pinned key comes from the catalogue, and the connector must point at
	// the catalogue's own server: a base_url edited to another host cannot
	// borrow the pin.
	p, ok := providercatalog.Lookup(conn.ProviderName)
	if !ok || p.HostKeySHA256 == "" || p.HostKeyAlgorithm == "" || p.BaseURL == "" {
		return nil, ErrNotPinned
	}
	host, port, err := sftpfile.ParseAddress(conn.BaseURL)
	if err != nil {
		return nil, err
	}
	pinHost, pinPort, err := sftpfile.ParseAddress(p.BaseURL)
	if err != nil || !strings.EqualFold(host, pinHost) || port != pinPort {
		return nil, ErrNotPinned
	}
	// Only the path derived for this tenant and connector is read.
	cred, err := u.creds.Resolve(ctx, domcred.VaultPathFor(u.vaultMount, conn.TenantID, conn.ConnectorID, "PRODUCTION"))
	if err != nil && !errors.Is(err, domcred.ErrNotFound) {
		return nil, fmt.Errorf("%w: %w", ErrStoreUnavailable, err)
	}
	if err != nil || cred == nil || cred.Username == "" || cred.Password == "" {
		return nil, ErrNoCredential
	}
	timeout := time.Duration(conn.TimeoutMs) * time.Millisecond
	return &sftpfile.Endpoint{Host: host, Port: port, User: cred.Username, Password: cred.Password,
		HostKeySHA256: p.HostKeySHA256, HostKeyAlgorithm: p.HostKeyAlgorithm, Timeout: timeout}, nil
}
