// Package databaserouter provides multi-region connection routing for ZoikoNex.
//
// ZN-ADR-007 (Tenancy & Data Residency) mandates a database-per-region model.
// Services DO NOT have a single database connection pool. Instead, they have
// one pool per configured residency region (e.g. "eu-central", "us-east").
//
// All database queries MUST be routed to the correct connection pool based on
// the `data_residency_region` field of the aggregate or the request context.
package databaserouter

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

var (
	ErrUnknownRegion  = errors.New("databaserouter: unknown data_residency_region")
	ErrMissingRegion  = errors.New("databaserouter: data_residency_region is empty")
)

// Router is the interface that services use to obtain the correct database
// connection for a given region.
//
// Usage:
//   db, err := router.GetConnection(ctx, customer.DataResidencyRegion)
//   if err != nil { return err }
//   err = db.QueryRow(...)
type Router interface {
	// GetConnection returns the sql.DB pool for the specified region.
	GetConnection(ctx context.Context, dataResidencyRegion string) (*sql.DB, error)

	// CloseAll cleanly closes all managed database connection pools.
	CloseAll() error
}

// MapRouter is a static implementation of the Router interface.
// It holds a pre-configured map of region string to *sql.DB.
type MapRouter struct {
	pools map[string]*sql.DB
}

// NewMapRouter creates a new MapRouter from a map of region names to DB pools.
// Example:
//   router := NewMapRouter(map[string]*sql.DB{
//       "eu-central": euDB,
//       "us-east":    usDB,
//   })
func NewMapRouter(pools map[string]*sql.DB) *MapRouter {
	if pools == nil {
		pools = make(map[string]*sql.DB)
	}
	return &MapRouter{
		pools: pools,
	}
}

// GetConnection returns the *sql.DB for the requested region.
func (r *MapRouter) GetConnection(ctx context.Context, dataResidencyRegion string) (*sql.DB, error) {
	if dataResidencyRegion == "" {
		return nil, ErrMissingRegion
	}
	db, ok := r.pools[dataResidencyRegion]
	if !ok {
		return nil, fmt.Errorf("%w: %q is not a configured region for this service", ErrUnknownRegion, dataResidencyRegion)
	}
	return db, nil
}

// CloseAll iterates through all connection pools and closes them.
// Returns the first error encountered, but attempts to close all regardless.
func (r *MapRouter) CloseAll() error {
	var firstErr error
	for region, db := range r.pools {
		if err := db.Close(); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("databaserouter: failed to close pool for region %q: %w", region, err)
		}
	}
	return firstErr
}
