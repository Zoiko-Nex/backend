// Package fulfilmentroute is the product-level fulfilment routing policy
// (issue #70). For a brand enrolled in the policy, the server decides whether a
// product is fulfilled through a provider API or through the manual fulfilment
// queue, from the tenant, brand and product. The caller of provisioning does
// not choose.
//
// Brands that are not enrolled keep the behaviour they had before the policy
// existed. Product IDs and their classifications are tenant configuration
// registered per environment; none are built into the code.
package fulfilmentroute

import (
	"context"
	"errors"
)

// Policy statuses. A policy is never edited; a different decision retires it
// and registers a new one.
const (
	StatusActive  = "ACTIVE"
	StatusRetired = "RETIRED"
)

var (
	// ErrProductNotClassified: the brand is enrolled and the product has no
	// active route. Provisioning is refused rather than defaulted.
	ErrProductNotClassified = errors.New("product has no fulfilment route registered for this brand: provisioning is refused until it is classified")
	// ErrProductRequired: the brand is enrolled and no product_id was given.
	ErrProductRequired = errors.New("product_id is required: the fulfilment route is resolved from the product")
	// ErrProductNotOnOrder: the product is not one of the order's items, so it
	// cannot be used to select the route for that order.
	ErrProductNotOnOrder = errors.New("product_id is not an item of the order")
	// ErrRoutingConflict: the caller supplied a fulfilment_route or
	// supplier_code that differs from the registered route.
	ErrRoutingConflict = errors.New("fulfilment_route and supplier_code are set by the product's registered route and cannot be overridden")
	// ErrRoutingUnavailable: the policy, or a dependency it needs, is not
	// configured, so an enrolled brand cannot be routed. Fail closed.
	ErrRoutingUnavailable = errors.New("product fulfilment routing is not available: provisioning for this brand is refused")
	// ErrInvalidPolicy: the registered route is not one the service can act
	// on (e.g. a manual task type the queue does not support). Configuration
	// error; nothing is written.
	ErrInvalidPolicy = errors.New("the product's registered fulfilment route is invalid")
)

// Policy is the registered fulfilment route of one product for one tenant and
// brand.
type Policy struct {
	PolicyID        string
	TenantID        string
	BrandID         string
	ProductID       string
	FulfilmentRoute string // provisioning.RouteAPI or provisioning.RouteManual
	SupplierCode    string // required for MANUAL; optional for API
	ManualTaskType  string // MANUAL only: the manual queue task type to open
	// PlanReference and BillingReference are the canonical references an
	// API-routed mobile product activates on (migration 000008). The
	// Integration Ecosystem maps them to the provider's codes from its
	// registered mappings. Empty: the product cannot be activated through the
	// retail order activation flow.
	PlanReference    string
	BillingReference string
	Status           string
	Version          int
}

// Repository reads the policy. Every method is tenant-scoped: another tenant's
// rows are never returned.
type Repository interface {
	// IsEnrolled reports whether the brand has a live enrolment.
	IsEnrolled(ctx context.Context, tenantID, brandID string) (bool, error)
	// GetActive returns the ACTIVE policy of the product for the tenant and
	// brand, or (nil, nil) if there is none.
	GetActive(ctx context.Context, tenantID, brandID, productID string) (*Policy, error)
}
