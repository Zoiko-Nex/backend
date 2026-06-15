package grpc

import (
	"context"
	"errors"

	"google.golang.org/grpc/metadata"
)

var (
	ErrMissingTenantID = errors.New("missing mandatory x-tenant-id metadata header")
)

// ContextInfo encapsulates the extracted metadata context values.
type ContextInfo struct {
	TenantID      string
	BrandID       string
	CorrelationID string
}

// ExtractContextInfo extracts tenant, brand, and correlation metadata headers from context.
func ExtractContextInfo(ctx context.Context) (*ContextInfo, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return nil, ErrMissingTenantID
	}

	var tenantID string
	if ids := md.Get("x-tenant-id"); len(ids) > 0 {
		tenantID = ids[0]
	}
	if tenantID == "" {
		return nil, ErrMissingTenantID
	}

	var brandID string
	if ids := md.Get("x-brand-id"); len(ids) > 0 {
		brandID = ids[0]
	}

	var correlationID string
	if ids := md.Get("x-correlation-id"); len(ids) > 0 {
		correlationID = ids[0]
	}

	return &ContextInfo{
		TenantID:      tenantID,
		BrandID:       brandID,
		CorrelationID: correlationID,
	}, nil
}
