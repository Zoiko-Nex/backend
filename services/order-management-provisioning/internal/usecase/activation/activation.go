// Package activation runs the retail order-to-activation saga (approved
// 2026-12-18) for brands whose retail websites submit authorised orders:
//
//	order → payment check → brand route and plan references → SIM reserved
//	→ activation sent once (Integration Ecosystem) → confirmed on provider
//	evidence → provisioning ACTIVATED, SIM ACTIVATED, order ACTIVE
//
// Rules it keeps:
//   - nothing is created unless the payment authorisation covers the order
//     total exactly and the product has the brand's API activation route;
//   - a SIM is reserved atomically (SKIP LOCKED), so concurrent orders never
//     take the same one, and it stays reserved while the outcome is unknown;
//   - the activation is sent under the provisioning id as its idempotency key,
//     so it reaches the provider at most once; the provider-facing transaction
//     id is the gateway's own, never that key;
//   - an activation is confirmed only by the gateway's status read
//     (authoritative evidence), never by the write's answer;
//   - an ambiguous outcome is resolved by reading provider state, never by
//     sending again; it is sent again only when the gateway shows that nothing
//     reached the provider.
package activation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/monthrange"

	"zoikonex/order-management-provisioning/internal/catalogue"
	domain "zoikonex/order-management-provisioning/internal/domain/activation"
	"zoikonex/order-management-provisioning/internal/domain/fulfilmentroute"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	"zoikonex/order-management-provisioning/internal/domain/outbox"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	"zoikonex/order-management-provisioning/internal/domain/sim"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	provUC "zoikonex/order-management-provisioning/internal/usecase/provisioning"
)

// errBlockedReference explains the issue #226 refusal of DXT0001 and DXT0002.
const errBlockedReference = "DXT0001 and DXT0002 are internal SKUs and are never sent as a plan or billing reference"

const (
	actor       = "order-activation-saga"
	serviceType = "MOBILE"
	zeroBrand   = "00000000-0000-0000-0000-000000000000"
)

// Orders is what the saga needs of the order usecase.
type Orders interface {
	CreateOrder(ctx context.Context,
		id, tenantID, brandID, customerID, accountID, subscriberID,
		orderType, catalogVersionID, policyVersionID, jurisdictionCode,
		countryCode, currencyCode, correlationID, traceID string,
	) (*order.Order, error)
	AddOrderItem(ctx context.Context,
		tenantID, itemID, orderID, productID, offerID, catalogVersionID,
		currencyCode, correlationID, traceID string,
		quantity int, amountMinorUnits int64,
	) (*orderitem.OrderItem, error)
	ValidateOrder(ctx context.Context, tenantID, orderID string) error
	ConfirmOrder(ctx context.Context, tenantID, orderID string) error
	StartProvisioning(ctx context.Context, tenantID, orderID string) error
	ActivateOrder(ctx context.Context, tenantID, orderID string) error
	FailOrder(ctx context.Context, tenantID, orderID, reason string) error
}

// Provisioning is what the saga needs of the provisioning usecase.
type Provisioning interface {
	CreateProvisioningRecord(ctx context.Context,
		id, orderID, tenantID, brandID, customerID, accountID, subscriberID,
		productID, networkIdentity, serviceType, jurisdictionCode,
		correlationID, traceID string,
	) (*provisioning.ProvisioningRecord, error)
	FailProvisioning(ctx context.Context, tenantID, provisioningID, reason string) error
}

// Config tunes the confirmation cadence.
type Config struct {
	// Deadline is how long an activation may stay unconfirmed before it
	// requires attention. Longer than the gateway's stale-claim window (15
	// min), so an interrupted request has become OUTCOME_UNKNOWN and been read
	// against provider state at least once first.
	Deadline time.Duration
	// FirstCheck is the delay before the first status read after a send.
	FirstCheck time.Duration
	// MaxBackoff caps the delay between reads.
	MaxBackoff time.Duration
	// AttentionInterval is the cadence of reads once attention is required.
	AttentionInterval time.Duration
	// Lease is how long a claimed activation is held by one worker.
	Lease time.Duration
}

// DefaultConfig is the production cadence.
func DefaultConfig() Config {
	return Config{
		Deadline:          45 * time.Minute,
		FirstCheck:        15 * time.Second,
		MaxBackoff:        5 * time.Minute,
		AttentionInterval: 30 * time.Minute,
		Lease:             2 * time.Minute,
	}
}

// Deps are the saga's collaborators.
type Deps struct {
	Repo         domain.Repository
	Orders       Orders
	Provisioning Provisioning
	Recorder     provUC.APIFulfilmentRecorder
	Routes       fulfilmentroute.Repository
	Outbox       outbox.OutboxRepository
	Tx           pgstore.TxManager
	Gateway      ProviderGateway
	// Carrier reads verified carrier codes from Product Catalogue (issue
	// #230). Without it no new activation is accepted.
	Carrier CarrierCodeSource
	Logger  *slog.Logger
	Config  Config
	Now     func() time.Time
	NewID   func() string
}

// Usecase is the saga.
type Usecase struct{ d Deps }

func New(d Deps) *Usecase {
	if d.Now == nil {
		d.Now = func() time.Time { return time.Now().UTC() }
	}
	if d.NewID == nil {
		d.NewID = uuid.NewString
	}
	if d.Config == (Config{}) {
		d.Config = DefaultConfig()
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	return &Usecase{d: d}
}

// ─── Submission ──────────────────────────────────────────────────────────────

// Item is one priced order line.
type Item struct {
	ProductID   string `json:"product_id"`
	OfferID     string `json:"offer_id,omitempty"`
	Quantity    int    `json:"quantity"`
	AmountMinor int64  `json:"amount_minor_units"`
}

// Payment is the retail PSP authorisation.
type Payment struct {
	Provider               string `json:"provider"`
	AuthorizationReference string `json:"authorization_reference"`
	AmountMinor            int64  `json:"amount_minor_units"`
	Currency               string `json:"currency_code"`
}

// SubmitRequest is one retail activation. Tenant and brand come from the
// verified credential, never from the body.
type SubmitRequest struct {
	TenantID string `json:"-"`
	BrandID  string `json:"-"`

	ExternalOrderReference string                   `json:"external_order_reference"`
	CustomerID             string                   `json:"customer_id"`
	AccountID              string                   `json:"account_id"`
	CatalogVersionID       string                   `json:"catalog_version_id"`
	ProductID              string                   `json:"product_id"`
	Items                  []Item                   `json:"items"`
	SIMType                string                   `json:"sim_type"`
	ICCID                  string                   `json:"iccid,omitempty"`
	PostalCode             string                   `json:"postal_code"`
	EmergencyAddress       *domain.EmergencyAddress `json:"emergency_address,omitempty"`
	Payment                Payment                  `json:"payment"`
	CountryCode            string                   `json:"country_code,omitempty"`
	JurisdictionCode       string                   `json:"jurisdiction_code,omitempty"`

	CorrelationID string `json:"-"`
	TraceID       string `json:"-"`
}

// ValidationError is a request the saga refuses before writing anything.
type ValidationError struct{ Field, Message string }

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

func invalid(field, msg string) error { return &ValidationError{Field: field, Message: msg} }

func (r *SubmitRequest) normalise() {
	r.ExternalOrderReference = strings.TrimSpace(r.ExternalOrderReference)
	r.SIMType = strings.ToUpper(strings.TrimSpace(r.SIMType))
	r.ICCID = digits(r.ICCID)
	r.PostalCode = strings.TrimSpace(r.PostalCode)
	r.Payment.Currency = strings.ToUpper(strings.TrimSpace(r.Payment.Currency))
	r.Payment.Provider = strings.TrimSpace(r.Payment.Provider)
	r.Payment.AuthorizationReference = strings.TrimSpace(r.Payment.AuthorizationReference)
	if r.CountryCode == "" {
		r.CountryCode = "US"
	}
}

func (r *SubmitRequest) validate() error {
	switch {
	case r.ExternalOrderReference == "" || len(r.ExternalOrderReference) > 128:
		return invalid("external_order_reference", "is required (at most 128 characters)")
	case !isUUID(r.CustomerID):
		return invalid("customer_id", "must be a customer id")
	case !isUUID(r.AccountID):
		return invalid("account_id", "must be an account id")
	case strings.TrimSpace(r.CatalogVersionID) == "":
		return invalid("catalog_version_id", "is required")
	case !isUUID(r.ProductID):
		return invalid("product_id", "must be the catalogue product being activated")
	case r.SIMType != sim.TypePhysical && r.SIMType != sim.TypeESIM:
		return invalid("sim_type", "must be PHYSICAL or ESIM")
	case r.ICCID != "" && (len(r.ICCID) < 18 || len(r.ICCID) > 22):
		return invalid("iccid", "must be 18 to 22 digits")
	case len(r.PostalCode) != 5 || digits(r.PostalCode) != r.PostalCode:
		return invalid("postal_code", "must be a five-digit US ZIP code: the number is allocated from it")
	case len(r.Items) == 0:
		return invalid("items", "at least one priced item is required")
	case !isCurrency(r.Payment.Currency):
		return invalid("payment.currency_code", "must be an ISO 4217 code (three letters)")
	case r.Payment.Provider != "" && !isToken(r.Payment.Provider, 64):
		return invalid("payment.provider", "names the PSP: printable, no spaces, at most 64")
	case r.Payment.AuthorizationReference != "" && !isToken(r.Payment.AuthorizationReference, 255):
		return invalid("payment.authorization_reference", "is the PSP's authorisation id: printable, no spaces, at most 255")
	}
	if ea := r.EmergencyAddress; ea != nil {
		if strings.TrimSpace(ea.Street1) == "" || strings.TrimSpace(ea.City) == "" || len(strings.TrimSpace(ea.State)) != 2 ||
			len(ea.PostalCode) != 5 || digits(ea.PostalCode) != ea.PostalCode {
			return invalid("emergency_address", "needs street1, city, a two-letter state and a five-digit postal_code")
		}
	}
	onOrder := false
	for i, it := range r.Items {
		if !isUUID(it.ProductID) || it.Quantity < 1 || it.AmountMinor < 0 {
			return invalid(fmt.Sprintf("items[%d]", i), "needs a product_id, a quantity of at least 1 and a non-negative amount")
		}
		if strings.EqualFold(it.ProductID, r.ProductID) {
			onOrder = true
		}
	}
	if !onOrder {
		return invalid("product_id", "must be one of the items")
	}
	return nil
}

// total is the order total in minor units.
func (r *SubmitRequest) total() (int64, error) {
	var sum int64
	for _, it := range r.Items {
		line := it.AmountMinor * int64(it.Quantity)
		if it.Quantity != 0 && line/int64(it.Quantity) != it.AmountMinor {
			return 0, invalid("items", "amount overflows")
		}
		sum += line
		if sum < 0 {
			return 0, invalid("items", "amount overflows")
		}
	}
	return sum, nil
}

func (r *SubmitRequest) fingerprint() string {
	b, _ := json.Marshal(r)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Submit accepts a retail order for activation. It returns the activation and
// whether this call created it (false: the same order was already submitted).
func (u *Usecase) Submit(ctx context.Context, req SubmitRequest) (*domain.Activation, bool, error) {
	req.normalise()
	if req.BrandID == "" || req.BrandID == zeroBrand {
		return nil, false, domain.ErrBrandRequired
	}
	if err := req.validate(); err != nil {
		return nil, false, err
	}
	fp := req.fingerprint()

	// A resubmitted order is the same activation; a reused reference for a
	// different order is refused.
	if existing, err := u.d.Repo.GetByExternalReference(ctx, req.TenantID, req.BrandID, req.ExternalOrderReference); err != nil {
		return nil, false, err
	} else if existing != nil {
		if existing.RequestFingerprint != fp {
			return nil, false, domain.ErrExternalReferenceConflict
		}
		return existing, false, nil
	}

	// Payment: recorded as given by the brand's PSP, and refused unless it
	// covers the order total exactly. ZoikoNex cannot verify it with the PSP.
	if req.Payment.Provider == "" || req.Payment.AuthorizationReference == "" {
		return nil, false, domain.ErrPaymentMissing
	}
	total, err := req.total()
	if err != nil {
		return nil, false, err
	}
	if req.Payment.AmountMinor != total {
		return nil, false, fmt.Errorf("%w: authorised %d, order total %d", domain.ErrPaymentMismatch, req.Payment.AmountMinor, total)
	}

	// The brand's own route and plan references, server-side.
	policy, err := u.route(ctx, req.TenantID, req.BrandID, req.ProductID)
	if err != nil {
		return nil, false, err
	}
	if !u.d.Gateway.Configured(req.TenantID, req.BrandID) {
		return nil, false, domain.ErrUnavailable
	}
	// Issue #230: the product's verified carrier codes, and the gateway's
	// confirmation that the route resolves to them, before anything is
	// written. Any refusal here leaves no order, provisioning record or SIM
	// reservation behind.
	snap, err := u.verifyCarrierCodes(ctx, req.TenantID, req.BrandID, req.ProductID, policy)
	if err != nil {
		return nil, false, err
	}

	now := u.d.Now()
	a := &domain.Activation{
		ActivationID: u.d.NewID(), TenantID: req.TenantID, BrandID: req.BrandID,
		ExternalOrderReference: req.ExternalOrderReference, RequestFingerprint: fp,
		OrderID: u.d.NewID(), ProvisioningID: u.d.NewID(),
		CustomerID: req.CustomerID, AccountID: req.AccountID, ProductID: req.ProductID, SIMType: req.SIMType,
		PlanReference: policy.PlanReference, BillingReference: policy.BillingReference,
		PostalCode: req.PostalCode, EmergencyAddress: req.EmergencyAddress,
		CarrierVerification: domain.CarrierVerified, ExpectedProviderPlan: snap.plan, ExpectedProviderBillingCode: snap.billing,
		CatalogueMappingFingerprint: snap.fingerprint, CatalogueMappingVerifiedAt: &snap.mappingVerifiedAt,
		CarrierCodesVerifiedAt: &snap.codesVerifiedAt,
		PaymentProvider:        req.Payment.Provider, PaymentAuthorizationRef: req.Payment.AuthorizationReference,
		PaymentAmountMinor: req.Payment.AmountMinor, PaymentCurrency: req.Payment.Currency,
		// The submitter makes the first attempt itself; the worker's first look
		// waits one lease so the two do not race for it.
		Status: domain.StatusSIMReserved, NextCheckAt: now.Add(u.d.Config.Lease), DeadlineAt: now.Add(u.d.Config.Deadline),
		CountryCode: req.CountryCode, JurisdictionCode: req.JurisdictionCode, DataResidencyRegion: "us-east-1",
		CorrelationID: req.CorrelationID, TraceID: req.TraceID, CreatedBy: actorOf(ctx), UpdatedBy: actorOf(ctx),
	}

	err = u.d.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if _, err := u.d.Orders.CreateOrder(ctx, a.OrderID, a.TenantID, a.BrandID, a.CustomerID, a.AccountID, "",
			order.TypeNewService, req.CatalogVersionID, "", a.JurisdictionCode, a.CountryCode, a.PaymentCurrency,
			a.CorrelationID, a.TraceID); err != nil {
			return err
		}
		for _, it := range req.Items {
			if _, err := u.d.Orders.AddOrderItem(ctx, a.TenantID, u.d.NewID(), a.OrderID, it.ProductID, it.OfferID,
				req.CatalogVersionID, a.PaymentCurrency, a.CorrelationID, a.TraceID, it.Quantity, it.AmountMinor); err != nil {
				return err
			}
		}
		for _, step := range []func(context.Context, string, string) error{
			u.d.Orders.ValidateOrder, u.d.Orders.ConfirmOrder, u.d.Orders.StartProvisioning,
		} {
			if err := step(ctx, a.TenantID, a.OrderID); err != nil {
				return err
			}
		}
		if _, err := u.d.Provisioning.CreateProvisioningRecord(ctx, a.ProvisioningID, a.OrderID, a.TenantID, a.BrandID,
			a.CustomerID, a.AccountID, "", a.ProductID, "", serviceType, a.JurisdictionCode, a.CorrelationID, a.TraceID); err != nil {
			return err
		}
		reserved, err := u.d.Repo.ReserveSIM(ctx, domain.SIMReservation{
			TenantID: a.TenantID, BrandID: a.BrandID, SIMType: a.SIMType, ICCID: req.ICCID,
			OrderID: a.OrderID, ProvisioningID: a.ProvisioningID, CustomerID: a.CustomerID, AccountID: a.AccountID,
			Actor: actorOf(ctx),
		})
		if err != nil {
			return err
		}
		a.SIMID, a.ICCID = reserved.SIMID, reserved.ICCID
		if err := u.simEvent(ctx, a, "sim.record.assigned.v1", sim.StatusAssigned, ""); err != nil {
			return err
		}
		if err := u.d.Repo.Create(ctx, a); err != nil {
			return err
		}
		return u.event(ctx, a, domain.EventAccepted)
	})
	if err != nil {
		// A concurrent submission of the same order won the unique reference.
		if existing, rerr := u.d.Repo.GetByExternalReference(ctx, req.TenantID, req.BrandID, req.ExternalOrderReference); rerr == nil && existing != nil {
			if existing.RequestFingerprint != fp {
				return nil, false, domain.ErrExternalReferenceConflict
			}
			return existing, false, nil
		}
		return nil, false, err
	}

	// Send now rather than at the worker's next tick. Best effort: whatever
	// happens here is recorded, and the worker resumes from the record.
	if err := u.Advance(ctx, a.TenantID, a.ActivationID); err != nil {
		u.d.Logger.WarnContext(ctx, "order activation: first attempt deferred to the worker",
			slog.String("activation_id", a.ActivationID), slog.String("error", err.Error()))
	}
	cur, err := u.d.Repo.Get(ctx, a.TenantID, a.ActivationID)
	if err != nil || cur == nil {
		return a, true, nil
	}
	return cur, true, nil
}

// carrierSnapshot is what verifyCarrierCodes established.
type carrierSnapshot struct {
	plan, billing, fingerprint         string
	mappingVerifiedAt, codesVerifiedAt time.Time
}

func validFingerprint(fp string) bool {
	hexPart, ok := strings.CutPrefix(fp, "sha256:")
	if !ok || len(hexPart) != 64 {
		return false
	}
	for _, r := range hexPart {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// verifyCarrierCodes reads the product's verified carrier and billing codes
// from Product Catalogue with Order Management's own brand credential, then
// asks the gateway, read-only, whether the route's canonical references
// resolve to exactly those codes (issue #230). Only MATCH passes. Nothing is
// written by either call.
func (u *Usecase) verifyCarrierCodes(ctx context.Context, tenantID, brandID, productID string, policy *fulfilmentroute.Policy) (*carrierSnapshot, error) {
	if u.d.Carrier == nil || !u.d.Carrier.Configured(tenantID, brandID) {
		return nil, fmt.Errorf("%w: no catalogue credential is configured for this brand", domain.ErrCarrierVerificationUnavailable)
	}
	codes, err := u.d.Carrier.VerifiedCarrierCodes(ctx, tenantID, brandID, productID)
	if err != nil {
		return nil, err
	}
	// The answer must be about this product of this brand, and complete.
	if codes == nil || !strings.EqualFold(codes.ProductID, productID) || !strings.EqualFold(codes.BrandID, brandID) ||
		codes.CarrierMappingState != "VERIFIED" ||
		strings.TrimSpace(codes.CarrierCode) == "" || strings.TrimSpace(codes.BillingCode) == "" ||
		catalogue.IsBlockedManualReference(codes.CarrierCode) || catalogue.IsBlockedManualReference(codes.BillingCode) ||
		!validFingerprint(codes.MappingFingerprint) || codes.MappingVerifiedAt.IsZero() {
		return nil, domain.ErrCarrierCodesNotVerified
	}
	res, err := u.d.Gateway.ValidateActivationMapping(ctx, tenantID, brandID, MappingCheck{
		PlanReference: policy.PlanReference, BillingReference: policy.BillingReference,
		ExpectedProviderPlan: codes.CarrierCode, ExpectedProviderBillingCode: codes.BillingCode,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrCarrierVerificationUnavailable, err)
	}
	switch res.Result {
	case MappingMatch:
	case MappingMismatch, MappingUnmapped:
		return nil, domain.ErrProviderMappingMismatch
	case MappingBillingUnverifiable:
		return nil, domain.ErrProviderBillingUnverifiable
	default:
		return nil, fmt.Errorf("%w: unknown mapping validation result %q", domain.ErrCarrierVerificationUnavailable, res.Result)
	}
	return &carrierSnapshot{
		plan: codes.CarrierCode, billing: codes.BillingCode, fingerprint: codes.MappingFingerprint,
		mappingVerifiedAt: codes.MappingVerifiedAt.UTC(), codesVerifiedAt: u.d.Now(),
	}, nil
}

func (u *Usecase) route(ctx context.Context, tenantID, brandID, productID string) (*fulfilmentroute.Policy, error) {
	enrolled, err := u.d.Routes.IsEnrolled(ctx, tenantID, brandID)
	if err != nil {
		return nil, err
	}
	if !enrolled {
		return nil, fmt.Errorf("%w: the brand is not enrolled in product routing", domain.ErrPlanMapping)
	}
	p, err := u.d.Routes.GetActive(ctx, tenantID, brandID, productID)
	if err != nil {
		return nil, err
	}
	if p == nil || p.FulfilmentRoute != provisioning.RouteAPI ||
		strings.TrimSpace(p.PlanReference) == "" || strings.TrimSpace(p.BillingReference) == "" {
		return nil, domain.ErrPlanMapping
	}
	// Issue #226: DXT0001 and DXT0002 are internal SKUs, never carrier plan
	// or billing references. A route carrying one was entered by hand.
	if catalogue.IsBlockedManualReference(p.PlanReference) || catalogue.IsBlockedManualReference(p.BillingReference) {
		return nil, fmt.Errorf("%w: %s", domain.ErrPlanMapping, errBlockedReference)
	}
	return p, nil
}

// PlanReference is what the carrier calls one of the brand's plans.
func (u *Usecase) PlanReference(ctx context.Context, tenantID, brandID, productID string) (string, error) {
	p, err := u.route(ctx, tenantID, brandID, productID)
	if err != nil {
		return "", err
	}
	return p.PlanReference, nil
}

// Get returns an activation of the tenant, restricted to the caller's brand
// when the caller is brand-scoped.
func (u *Usecase) Get(ctx context.Context, tenantID, brandID, activationID string) (*domain.Activation, error) {
	if !isUUID(activationID) {
		return nil, domain.ErrNotFound
	}
	a, err := u.d.Repo.Get(ctx, tenantID, activationID)
	if err != nil {
		return nil, err
	}
	if a == nil || (brandID != "" && brandID != zeroBrand && !strings.EqualFold(a.BrandID, brandID)) {
		return nil, domain.ErrNotFound
	}
	return a, nil
}

// GetByExternalReference finds the brand's activation by its retail order
// reference — the recovery path for a website that lost the response.
func (u *Usecase) GetByExternalReference(ctx context.Context, tenantID, brandID, ref string) (*domain.Activation, error) {
	if brandID == "" || brandID == zeroBrand {
		return nil, domain.ErrBrandRequired
	}
	a, err := u.d.Repo.GetByExternalReference(ctx, tenantID, brandID, strings.TrimSpace(ref))
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, domain.ErrNotFound
	}
	return a, nil
}

// ─── The saga step ───────────────────────────────────────────────────────────

// ProcessDue advances up to limit due activations. It is the confirmation
// worker's tick, safe to run on every replica at once.
func (u *Usecase) ProcessDue(ctx context.Context, limit int) (int, error) {
	due, err := u.d.Repo.ClaimDue(ctx, u.d.Now(), u.d.Config.Lease, limit)
	if err != nil {
		return 0, err
	}
	for _, a := range due {
		if err := u.Advance(ctx, a.TenantID, a.ActivationID); err != nil {
			u.d.Logger.WarnContext(ctx, "order activation step failed; it will be retried",
				slog.String("activation_id", a.ActivationID), slog.String("tenant_id", a.TenantID),
				slog.String("error", err.Error()))
		}
	}
	return len(due), nil
}

// Advance moves one activation as far as the provider's evidence allows.
func (u *Usecase) Advance(ctx context.Context, tenantID, activationID string) error {
	a, err := u.d.Repo.Get(ctx, tenantID, activationID)
	if err != nil {
		return err
	}
	if a == nil {
		return domain.ErrNotFound
	}
	if a.Terminal() {
		return nil
	}
	ctx = withTenant(ctx, a)

	st, err := u.d.Gateway.ActivationStatus(ctx, a.TenantID, a.BrandID, a.ProvisioningID, a.ICCID)
	if err != nil {
		return u.reschedule(ctx, a, nil, "status read failed: "+err.Error())
	}

	if a.Status == domain.StatusSIMReserved && st.Status == domain.ProviderNotSent {
		return u.send(ctx, a)
	}
	return u.apply(ctx, a, st)
}

// send sends the activation. Called only when the gateway reports that
// nothing has reached the provider under this activation's key.
func (u *Usecase) send(ctx context.Context, a *domain.Activation) error {
	// Issue #226: never send an internal SKU as a plan or billing reference,
	// including for an activation accepted before this check existed. Nothing
	// is sent, so the SIM stays eligible.
	if catalogue.IsBlockedManualReference(a.PlanReference) || catalogue.IsBlockedManualReference(a.BillingReference) {
		return u.fail(ctx, a, domain.FailurePlanMappingInvalid, errBlockedReference, "", true)
	}
	req := ActivationRequest{
		IdempotencyKey: a.ProvisioningID, ICCID: a.ICCID,
		PlanReference: a.PlanReference, BillingReference: a.BillingReference,
		PostalCode: a.PostalCode, EmergencyAddress: a.EmergencyAddress, CorrelationID: a.CorrelationID,
	}
	// Issue #230: a VERIFIED activation is sent with its stored snapshot, and
	// the gateway refuses it before dispatch if its mappings now resolve to
	// anything else. A GRANDFATHERED one (accepted before migration 000016)
	// is sent as it was accepted. Anything else is refused: nothing is sent,
	// so the SIM stays eligible.
	switch a.CarrierVerification {
	case domain.CarrierVerified:
		if strings.TrimSpace(a.ExpectedProviderPlan) == "" || strings.TrimSpace(a.ExpectedProviderBillingCode) == "" ||
			catalogue.IsBlockedManualReference(a.ExpectedProviderPlan) || catalogue.IsBlockedManualReference(a.ExpectedProviderBillingCode) {
			return u.fail(ctx, a, domain.FailureCarrierCodeMismatch, "the activation's verified carrier snapshot is incomplete", "", true)
		}
		req.ExpectedProviderPlan, req.ExpectedProviderBillingCode = a.ExpectedProviderPlan, a.ExpectedProviderBillingCode
	case domain.CarrierGrandfathered:
	default:
		return u.fail(ctx, a, domain.FailureCarrierCodeMismatch, "the activation has no carrier verification", "", true)
	}
	acc, err := u.d.Gateway.ActivateSIM(ctx, a.TenantID, a.BrandID, req)
	if err == nil {
		return u.submitted(ctx, a, &ProviderStatus{Status: domain.ProviderPending,
			ProviderTransactionID: acc.ProviderReference, InvocationID: acc.InvocationID})
	}
	// The answer is lost or refused: the gateway's record says whether it
	// reached the provider.
	st, serr := u.d.Gateway.ActivationStatus(ctx, a.TenantID, a.BrandID, a.ProvisioningID, a.ICCID)
	if serr != nil {
		return u.reschedule(ctx, a, nil, "activation send failed and its status could not be read: "+err.Error())
	}
	if st.Status != domain.ProviderNotSent {
		return u.apply(ctx, a, st)
	}
	if GatewayCode(err) == GatewayInvalidRequest {
		// Refused before dispatch for a reason a retry cannot change. Nothing
		// reached the provider, so the SIM is still eligible.
		code := domain.FailureRequestInvalid
		switch {
		case gatewayReason(err) == GatewayReasonProviderCodeMismatch || gatewayReason(err) == GatewayReasonBillingCodeUnverifiable:
			// Issue #230: the gateway's mappings no longer resolve to the
			// verified codes, or cannot be verified at all.
			code = domain.FailureCarrierCodeMismatch
		case strings.Contains(strings.ToLower(err.Error()), "mapping"):
			code = domain.FailurePlanMappingInvalid
		}
		return u.fail(ctx, a, code, err.Error(), "", true)
	}
	return u.reschedule(ctx, a, nil, "activation not sent: "+err.Error())
}

// apply acts on the provider's status.
func (u *Usecase) apply(ctx context.Context, a *domain.Activation, st *ProviderStatus) error {
	switch st.Status {
	case domain.ProviderConfirmed:
		if strings.TrimSpace(st.MSISDN) == "" {
			// Confirmed, but the number is not known yet: read again.
			return u.reschedule(ctx, a, st, "confirmed; waiting for the provider to report the number")
		}
		return u.complete(ctx, a, st)
	case domain.ProviderRejected:
		// Definite. The provider's refusal may concern the SIM itself, so it
		// is not offered again until re-verified.
		return u.fail(ctx, a, domain.FailureProviderRejected,
			"the provider refused the activation ("+st.ProviderResultCode+")", st.ProviderResultCode, false)
	case domain.ProviderNotSent:
		if dispatched(a) {
			// The gateway once reported this activation sent; now it reports no
			// record of it. That is not evidence that nothing was sent, so it
			// is never sent again: people must reconcile it.
			return u.attention(ctx, a, st,
				"the provider gateway no longer reports an activation it previously acknowledged; not re-sent")
		}
		// Seen only in flight, and the gateway now says nothing reached the
		// provider (refused before dispatch, claim released). Safe to send.
		return u.transition(ctx, a, func(cur *domain.Activation) (string, error) {
			cur.Status = domain.StatusSIMReserved
			cur.ProviderStatus = st.Status
			cur.NextCheckAt = u.d.Now()
			return "", nil
		})
	default:
		if a.Status == domain.StatusSIMReserved {
			return u.submitted(ctx, a, st)
		}
		return u.reschedule(ctx, a, st, st.Detail)
	}
}

// dispatched reports whether the gateway has acknowledged that this
// activation reached, or may have reached, the provider.
func dispatched(a *domain.Activation) bool {
	if a.ProviderTransactionID != "" {
		return true
	}
	switch a.ProviderStatus {
	case domain.ProviderPending, domain.ProviderOutcomeUnknown, domain.ProviderConfirmed, domain.ProviderRejected:
		return true
	}
	return false
}

// attention moves the activation to REQUIRES_ATTENTION now (once), keeping its
// SIM reserved, and keeps reading at the attention interval.
func (u *Usecase) attention(ctx context.Context, a *domain.Activation, st *ProviderStatus, detail string) error {
	return u.transition(ctx, a, func(cur *domain.Activation) (string, error) {
		now := u.d.Now()
		cur.Checks++
		cur.FailureReason = Truncate(detail, 500)
		cur.NextCheckAt = now.Add(u.d.Config.AttentionInterval)
		if cur.Status == domain.StatusRequiresAttention {
			return "", nil
		}
		cur.Status = domain.StatusRequiresAttention
		return domain.EventAttentionRequired, nil
	})
}

// submitted records that the activation reached (or may have reached) the
// provider, and starts the provisioning record.
func (u *Usecase) submitted(ctx context.Context, a *domain.Activation, st *ProviderStatus) error {
	return u.transition(ctx, a, func(cur *domain.Activation) (string, error) {
		if err := u.d.Recorder.RecordAPIFulfilment(ctx, cur.TenantID, cur.ProvisioningID, provUC.APIFulfilmentResult{
			Outcome: provUC.APIOutcomeAccepted, SupplierReference: st.ProviderTransactionID,
		}); err != nil {
			return "", err
		}
		now := u.d.Now()
		cur.Status = domain.StatusSubmitted
		cur.ProviderStatus = st.Status
		if st.ProviderTransactionID != "" {
			cur.ProviderTransactionID = st.ProviderTransactionID
		}
		cur.SubmittedAt = &now
		cur.NextCheckAt = now.Add(u.d.Config.FirstCheck)
		return domain.EventSubmitted, nil
	})
}

// complete applies a confirmed activation: provisioning ACTIVATED, SIM
// ACTIVATED with its number, order ACTIVE — one transaction.
func (u *Usecase) complete(ctx context.Context, a *domain.Activation, st *ProviderStatus) error {
	return u.transition(ctx, a, func(cur *domain.Activation) (string, error) {
		ref := firstNonEmpty(st.ProviderTransactionID, cur.ProviderTransactionID, st.InvocationID)
		if ref == "" {
			return "", errors.New("a confirmed activation carries no provider reference")
		}
		if err := u.d.Recorder.RecordAPIFulfilment(ctx, cur.TenantID, cur.ProvisioningID, provUC.APIFulfilmentResult{
			Outcome: provUC.APIOutcomeCompleted, SupplierReference: ref, NetworkIdentity: st.MSISDN,
		}); err != nil {
			return "", err
		}
		if err := u.d.Repo.ActivateSIM(ctx, cur.TenantID, cur.SIMID, st.MSISDN, ref, actorOf(ctx)); err != nil {
			return "", err
		}
		cur.MSISDN = st.MSISDN
		if err := u.simEvent(ctx, cur, "sim.record.activated.v1", sim.StatusActivated, ""); err != nil {
			return "", err
		}
		if err := u.d.Orders.ActivateOrder(ctx, cur.TenantID, cur.OrderID); err != nil {
			return "", err
		}
		now := u.d.Now()
		cur.Status = domain.StatusActive
		cur.ProviderStatus = st.Status
		cur.ProviderTransactionID = ref
		cur.ConfirmedBy = st.ConfirmedBy
		cur.ConfirmedAt = &now
		cur.FailureReason = ""
		if cur.SubmittedAt == nil {
			cur.SubmittedAt = &now
		}
		return domain.EventActivated, nil
	})
}

// fail ends the activation: provisioning FAILED, SIM back to inventory, order
// FAILED — one transaction. Only for a definite outcome: nothing was applied.
func (u *Usecase) fail(ctx context.Context, a *domain.Activation, code, reason, resultCode string, keepVerified bool) error {
	return u.transition(ctx, a, func(cur *domain.Activation) (string, error) {
		if err := u.d.Provisioning.FailProvisioning(ctx, cur.TenantID, cur.ProvisioningID, code); err != nil {
			return "", err
		}
		if cur.SIMID != "" {
			if err := u.d.Repo.ReleaseSIM(ctx, cur.TenantID, cur.SIMID, keepVerified, actorOf(ctx)); err != nil {
				return "", err
			}
			why := "activation failed: " + code
			if !keepVerified {
				why += "; re-verify before reuse"
			}
			if err := u.simEvent(ctx, cur, "sim.record.released.v1", sim.StatusInventory, why); err != nil {
				return "", err
			}
		}
		if err := u.d.Orders.FailOrder(ctx, cur.TenantID, cur.OrderID, code); err != nil {
			return "", err
		}
		cur.Status = domain.StatusFailed
		cur.FailureCode = code
		cur.FailureReason = Truncate(reason, 500)
		cur.ProviderResultCode = resultCode
		if resultCode != "" {
			cur.ProviderStatus = domain.ProviderRejected
		}
		return domain.EventFailed, nil
	})
}

// reschedule records the latest status and when to read again; past the
// deadline the activation requires attention, once.
func (u *Usecase) reschedule(ctx context.Context, a *domain.Activation, st *ProviderStatus, detail string) error {
	return u.transition(ctx, a, func(cur *domain.Activation) (string, error) {
		now := u.d.Now()
		cur.Checks++
		if st != nil {
			cur.ProviderStatus = st.Status
			if st.ProviderTransactionID != "" {
				cur.ProviderTransactionID = st.ProviderTransactionID
			}
			if st.ProviderResultCode != "" {
				cur.ProviderResultCode = st.ProviderResultCode
			}
		}
		cur.FailureReason = Truncate(detail, 500)
		event := ""
		if cur.Status != domain.StatusRequiresAttention && now.After(cur.DeadlineAt) {
			cur.Status = domain.StatusRequiresAttention
			event = domain.EventAttentionRequired
		}
		if cur.Status == domain.StatusRequiresAttention {
			cur.NextCheckAt = now.Add(u.d.Config.AttentionInterval)
		} else {
			cur.NextCheckAt = now.Add(Backoff(u.d.Config.FirstCheck, u.d.Config.MaxBackoff, cur.Checks))
		}
		return event, nil
	})
}

// transition re-reads the activation under lock, applies change, and writes it
// with its event in one transaction. A record that moved on meanwhile (another
// worker, a terminal state) is left alone.
func (u *Usecase) transition(ctx context.Context, a *domain.Activation, change func(cur *domain.Activation) (string, error)) error {
	return u.d.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		cur, err := u.d.Repo.GetForUpdate(ctx, a.TenantID, a.ActivationID)
		if err != nil {
			return err
		}
		if cur == nil {
			return domain.ErrNotFound
		}
		if cur.Terminal() || cur.Version != a.Version {
			return nil
		}
		event, err := change(cur)
		if err != nil {
			return err
		}
		cur.UpdatedBy = actorOf(ctx)
		if err := u.d.Repo.Update(ctx, cur); err != nil {
			return err
		}
		*a = *cur
		if event == "" {
			return nil
		}
		return u.event(ctx, cur, event)
	})
}

// ─── SIM inventory ───────────────────────────────────────────────────────────

// ImportResult reports a staged import.
type ImportResult struct {
	Added       int      `json:"added"`
	AlreadyHeld []string `json:"already_held"`
	// OtherTenant lists the ICCIDs refused because another tenant, or another
	// brand of this tenant, holds them (which one is not disclosed). The JSON
	// name is kept for existing clients.
	OtherTenant  []string `json:"refused_held_by_another_tenant"`
	BatchRef     string   `json:"batch_reference"`
	Verification string   `json:"provider_verification"`
}

// ImportSIMs stages an approved carrier export for the brand. Every SIM
// arrives UNVERIFIED and is never reserved until verified; an ICCID the tenant
// already holds is left exactly as it is (synchronise, never recreate); an
// ICCID another tenant, or another brand of the tenant, holds is refused.
func (u *Usecase) ImportSIMs(ctx context.Context, tenantID, brandID, batchRef, jurisdiction string, sims []domain.InventorySIM) (*ImportResult, error) {
	if brandID == "" || brandID == zeroBrand {
		return nil, domain.ErrBrandRequired
	}
	batchRef = strings.TrimSpace(batchRef)
	if batchRef == "" {
		return nil, invalid("batch_reference", "names the approved carrier export; it is required")
	}
	if len(sims) == 0 || len(sims) > 5000 {
		return nil, invalid("sims", "between 1 and 5000 SIMs per import")
	}
	seen := map[string]bool{}
	for i := range sims {
		sims[i].ICCID = digits(sims[i].ICCID)
		sims[i].SIMType = strings.ToUpper(strings.TrimSpace(sims[i].SIMType))
		if len(sims[i].ICCID) < 18 || len(sims[i].ICCID) > 22 {
			return nil, invalid(fmt.Sprintf("sims[%d].iccid", i), "must be 18 to 22 digits")
		}
		if sims[i].SIMType != sim.TypePhysical && sims[i].SIMType != sim.TypeESIM {
			return nil, invalid(fmt.Sprintf("sims[%d].sim_type", i), "must be PHYSICAL or ESIM")
		}
		if seen[sims[i].ICCID] {
			return nil, invalid(fmt.Sprintf("sims[%d].iccid", i), "appears twice in the import")
		}
		seen[sims[i].ICCID] = true
	}
	out := &ImportResult{BatchRef: batchRef, Verification: domain.SIMUnverified, AlreadyHeld: []string{}, OtherTenant: []string{}}
	err := u.d.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		// The database holds each ICCID for one record (migration 000011): a
		// concurrent import of the same ICCID, by any tenant or brand, waits for
		// this one and then finds it, or this one waits and finds the other.
		res, err := u.d.Repo.ImportSIMs(ctx, tenantID, brandID, batchRef, jurisdiction, actorOf(ctx), sims)
		if err != nil {
			return err
		}
		out.Added = res.Added
		if res.AlreadyHeld != nil {
			out.AlreadyHeld = res.AlreadyHeld
		}
		if res.HeldElsewhere != nil {
			out.OtherTenant = res.HeldElsewhere
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// VerificationResult reports recorded verifications.
type VerificationResult struct {
	Recorded int      `json:"recorded"`
	NotFound []string `json:"not_found_or_not_in_inventory"`
}

// RecordVerifications records the carrier check of the brand's INVENTORY
// SIMs. Each needs its evidence reference.
func (u *Usecase) RecordVerifications(ctx context.Context, tenantID, brandID string, vs []domain.SIMVerification) (*VerificationResult, error) {
	if brandID == "" || brandID == zeroBrand {
		return nil, domain.ErrBrandRequired
	}
	if len(vs) == 0 || len(vs) > 5000 {
		return nil, invalid("verifications", "between 1 and 5000 per request")
	}
	for i := range vs {
		vs[i].ICCID = digits(vs[i].ICCID)
		vs[i].Result = strings.ToUpper(strings.TrimSpace(vs[i].Result))
		vs[i].Reference = strings.TrimSpace(vs[i].Reference)
		if vs[i].ICCID == "" || (vs[i].Result != domain.SIMVerified && vs[i].Result != domain.SIMRejected) {
			return nil, invalid(fmt.Sprintf("verifications[%d]", i), "needs an iccid and a result of VERIFIED or REJECTED")
		}
		if vs[i].Reference == "" {
			return nil, invalid(fmt.Sprintf("verifications[%d].evidence_reference", i), "is required: a verification without evidence is not one")
		}
	}
	out := &VerificationResult{NotFound: []string{}}
	err := u.d.Tx.WithinTransaction(ctx, func(ctx context.Context) error {
		for _, v := range vs {
			ok, err := u.d.Repo.VerifySIM(ctx, tenantID, brandID, v, actorOf(ctx))
			if err != nil {
				return err
			}
			if ok {
				out.Recorded++
			} else {
				out.NotFound = append(out.NotFound, v.ICCID)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Figures counts a brand's orders and new lines per month, both months named as
// YYYY-MM and included.
func (u *Usecase) Figures(ctx context.Context, tenantID, brandID, from, to string) (*domain.Figures, error) {
	start, end, err := monthrange.Parse(from, to)
	if err != nil {
		return nil, invalid("months", err.Error())
	}
	return u.d.Repo.Figures(ctx, tenantID, brandID, start, end)
}

// InventorySummary counts the brand's SIMs.
func (u *Usecase) InventorySummary(ctx context.Context, tenantID, brandID string) ([]domain.InventorySummary, error) {
	if brandID == "" || brandID == zeroBrand {
		return nil, domain.ErrBrandRequired
	}
	return u.d.Repo.InventorySummary(ctx, tenantID, brandID)
}

// ─── helpers ─────────────────────────────────────────────────────────────────

func (u *Usecase) event(ctx context.Context, a *domain.Activation, eventType string) error {
	payload, _ := json.Marshal(a.NewEvent(eventType))
	return u.d.Outbox.Create(ctx, &outbox.Outbox{
		AggregateType: "OrderActivation", AggregateID: a.ActivationID,
		EventType: eventType, PayloadJSON: string(payload), Status: "PENDING",
	})
}

func (u *Usecase) simEvent(ctx context.Context, a *domain.Activation, eventType, status, reason string) error {
	payload, _ := json.Marshal(&sim.SIMEvent{
		SIMID: a.SIMID, TenantID: a.TenantID, BrandID: a.BrandID, ICCID: a.ICCID, MSISDN: a.MSISDN,
		SIMType: a.SIMType, Status: status, EventType: eventType, DataResidencyRegion: a.DataResidencyRegion,
		JurisdictionCode: a.JurisdictionCode, CausationID: a.ActivationID, CorrelationID: a.CorrelationID,
		Reason: reason, Timestamp: u.d.Now(),
	})
	return u.d.Outbox.Create(ctx, &outbox.Outbox{
		AggregateType: "SIMRecord", AggregateID: a.SIMID,
		EventType: eventType, PayloadJSON: string(payload), Status: "PENDING",
	})
}

func withTenant(ctx context.Context, a *domain.Activation) context.Context {
	if pgstore.GetTenantID(ctx) == "" {
		ctx = context.WithValue(ctx, pgstore.TenantIDKey, a.TenantID)
	}
	if pgstore.GetBrandID(ctx) == "" {
		ctx = context.WithValue(ctx, pgstore.BrandIDKey, a.BrandID)
	}
	return ctx
}

func actorOf(ctx context.Context) string {
	if a := pgstore.GetActorID(ctx); a != "" {
		return a
	}
	return actor
}

// Backoff doubles first with every check, up to max.
func Backoff(first, max time.Duration, checks int) time.Duration {
	d := first
	for i := 1; i < checks && d < max; i++ {
		d *= 2
	}
	if d > max {
		d = max
	}
	return d
}

func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isUUID(s string) bool {
	_, err := uuid.Parse(strings.TrimSpace(s))
	return err == nil
}

func isCurrency(s string) bool {
	if len(s) != 3 {
		return false
	}
	for _, r := range s {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// isToken: 1..max printable ASCII characters without spaces.
func isToken(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for _, r := range s {
		if r <= ' ' || r > '~' {
			return false
		}
	}
	return true
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// Truncate cuts s to n characters.
func Truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// ActiveLister is implemented by the PostgreSQL activation repository.
type ActiveLister interface {
	ListActive(ctx context.Context, tenantID, afterID string, limit int) ([]*domain.Activation, error)
}

// ErrActiveListUnavailable: the repository cannot page active activations.
var ErrActiveListUnavailable = errors.New("listing active activations is not available")

// ActiveLines pages through the tenant's ACTIVE activations: the live lines
// ZoikoNex bills, with the plan they are billed on.
func (u *Usecase) ActiveLines(ctx context.Context, tenantID, cursor string, limit int) ([]*domain.Activation, string, error) {
	lister, ok := u.d.Repo.(ActiveLister)
	if !ok {
		return nil, "", ErrActiveListUnavailable
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	list, err := lister.ListActive(ctx, tenantID, strings.TrimSpace(cursor), limit)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(list) == limit {
		next = list[len(list)-1].ActivationID
	}
	return list, next, nil
}
