package rating

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/domain/rating"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/repository/catalogue"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/repository/customeraccount"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/repository/postgres"
)

type RatingUsecase interface {
	CreateBalanceAccount(ctx context.Context, tenantID, brandID, subscriberID, accountID, customerID, currencyCode string, initialBalance int64) (*rating.BalanceAccount, error)
	ReservePrepaid(ctx context.Context, tenantID, subscriberID, idempotencyKey, currencyCode string, amount int64, causationID, correlationID, traceID string) (*rating.OCSReservation, error)
	DebitPrepaid(ctx context.Context, tenantID, reservationID string, amount int64, evidenceID, causationID, correlationID string) error
	RatePostpaidUsage(ctx context.Context, req *RatePostpaidInput) (*rating.RatedCharge, error)
	// ExpireStaleReservations releases funds held by reservations whose window has
	// passed (OCS reservation timeout). Returns the number expired. Run periodically.
	ExpireStaleReservations(ctx context.Context, limit int) (int, error)

	// Reads. The service was write-only over HTTP: an operator could open a
	// balance account and debit it but had no way to see the result, which made
	// every charging action unverifiable from outside the database. Both are
	// lookups by a known identifier rather than list queries — OCS balances are
	// per-subscriber by nature and there is no supporting index for a scan.
	GetBalanceAccount(ctx context.Context, tenantID, subscriberID string) (*rating.BalanceAccount, error)
	GetReservation(ctx context.Context, tenantID, reservationID string) (*rating.OCSReservation, error)
}

type RatePostpaidInput struct {
	TenantID          string
	BrandID           string
	NormalisedUsageID string
	RawRecordID       string
	SubscriberID      string
	AccountID         string
	CustomerID        string
	ProductID         string
	CatalogVersionID  string
	CurrencyCode      string
	UsageType         string
	Quantity          string
	QuantityUnit      string
	UsageOccurredAt   time.Time
	BillCycleID       string
	EvidenceID        string
	CausationID       string
	CorrelationID     string
	TraceID           string
}

type ratingUsecase struct {
	repo      postgres.RatingRepository
	txManager postgres.TxManager
	catalogue catalogue.Client
	accounts  customeraccount.Client
}

func NewRatingUsecase(repo postgres.RatingRepository, txManager postgres.TxManager, catalogueClient catalogue.Client, accounts customeraccount.Client) RatingUsecase {
	return &ratingUsecase{
		repo:      repo,
		txManager: txManager,
		catalogue: catalogueClient,
		accounts:  accounts,
	}
}

var (
	// ErrLookupUnavailable: the catalogue or customer-account could not be read.
	ErrLookupUnavailable = errors.New("could not read the catalogue or the account")
	// ErrLookupForbidden: the catalogue or customer-account refused the caller.
	// Pricing reads both with the caller's own token, so rating:write is not enough:
	// the caller also needs customer and catalogue read access.
	ErrLookupForbidden = errors.New("your role cannot read the account or the catalogue; postpaid rating also needs customer and catalogue read access")
	// ErrNotFound: the product or account does not exist for this tenant, or
	// the account belongs to another customer.
	ErrNotFound = errors.New("product or account not found")
	// ErrUnpriceable: the product or account lacks what rating needs (tax
	// category, jurisdiction or region). Nothing is assumed in its place.
	ErrUnpriceable = errors.New("usage cannot be priced")
)

// postpaidPrice is everything a rated charge takes from other domains.
type postpaidPrice struct {
	amount       int64
	ruleID       string
	taxCategory  string
	jurisdiction string
	region       string
}

// pricePostpaid computes the charge from the catalogue: the product's
// USAGE_BASED price rule in force at the usage time, in the account's
// jurisdiction. The caller never supplies the amount.
func (u *ratingUsecase) pricePostpaid(ctx context.Context, req *RatePostpaidInput) (*postpaidPrice, error) {
	if u.catalogue == nil || u.accounts == nil {
		return nil, fmt.Errorf("%w: no catalogue or customer-account client configured", ErrLookupUnavailable)
	}
	account, err := u.accounts.GetAccount(ctx, req.AccountID)
	switch {
	case errors.Is(err, customeraccount.ErrAccountNotFound):
		return nil, fmt.Errorf("%w: account %s", ErrNotFound, req.AccountID)
	case errors.Is(err, customeraccount.ErrLookupForbidden):
		return nil, fmt.Errorf("%w: %v", ErrLookupForbidden, err)
	case err != nil:
		return nil, fmt.Errorf("%w: %v", ErrLookupUnavailable, err)
	}
	if req.CustomerID != "" && account.CustomerID != "" && !strings.EqualFold(account.CustomerID, req.CustomerID) {
		return nil, fmt.Errorf("%w: account %s belongs to another customer", ErrNotFound, req.AccountID)
	}
	jurisdiction := strings.ToUpper(strings.TrimSpace(account.JurisdictionCode))
	region := strings.TrimSpace(account.DataResidencyRegion)
	if jurisdiction == "" || region == "" {
		return nil, fmt.Errorf("%w: account %s has no jurisdiction or region", ErrUnpriceable, req.AccountID)
	}

	product, err := u.catalogue.GetProduct(ctx, req.ProductID)
	switch {
	case errors.Is(err, catalogue.ErrProductNotFound):
		return nil, fmt.Errorf("%w: product %s", ErrNotFound, req.ProductID)
	case errors.Is(err, catalogue.ErrLookupForbidden):
		return nil, fmt.Errorf("%w: %v", ErrLookupForbidden, err)
	case err != nil:
		return nil, fmt.Errorf("%w: %v", ErrLookupUnavailable, err)
	}
	if strings.TrimSpace(product.TaxCategory) == "" {
		return nil, fmt.Errorf("%w: product %s has no tax category", ErrUnpriceable, req.ProductID)
	}
	rules, err := u.catalogue.ListPriceRules(ctx, req.ProductID)
	if errors.Is(err, catalogue.ErrLookupForbidden) {
		return nil, fmt.Errorf("%w: %v", ErrLookupForbidden, err)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrLookupUnavailable, err)
	}
	rule, err := selectPriceRule(rules, req.CurrencyCode, jurisdiction, req.UsageOccurredAt)
	if err != nil {
		return nil, err
	}
	amount, err := computeCharge(rule, req.Quantity, req.QuantityUnit)
	if err != nil {
		return nil, err
	}
	return &postpaidPrice{amount: amount, ruleID: rule.ID, taxCategory: product.TaxCategory, jurisdiction: jurisdiction, region: region}, nil
}

// ErrInvalidInput is returned when a required identifier is missing or not a
// valid UUID. The delivery layer maps it to HTTP 400 (not 500) — the underlying
// columns are UUID NOT NULL, so an empty string would otherwise surface as an
// opaque Postgres "invalid input syntax for type uuid" 500.
var ErrInvalidInput = errors.New("invalid input")

const nilUUID = "00000000-0000-0000-0000-000000000000"

func (u *ratingUsecase) CreateBalanceAccount(ctx context.Context, tenantID, brandID, subscriberID, accountID, customerID, currencyCode string, initialBalance int64) (*rating.BalanceAccount, error) {
	// UUID NOT NULL columns reject ""; validate up front and 400 clearly.
	for name, v := range map[string]string{
		"tenant_id": tenantID, "subscriber_id": subscriberID,
		"account_id": accountID, "customer_id": customerID,
	} {
		if _, err := uuid.Parse(v); err != nil {
			return nil, fmt.Errorf("%w: %s must be a valid uuid", ErrInvalidInput, name)
		}
	}
	if currencyCode == "" {
		return nil, fmt.Errorf("%w: currency_code is required", ErrInvalidInput)
	}
	// brand_id is optional — fall back to the table's nil-UUID default.
	if brandID == "" {
		brandID = nilUUID
	} else if _, err := uuid.Parse(brandID); err != nil {
		return nil, fmt.Errorf("%w: brand_id must be a valid uuid", ErrInvalidInput)
	}

	ba := &rating.BalanceAccount{
		BalanceAccountID:    uuid.NewString(),
		TenantID:            tenantID,
		BrandID:             brandID,
		DataResidencyRegion: "us-east-1",
		SubscriberID:        subscriberID,
		AccountID:           accountID,
		CustomerID:          customerID,
		BalanceMinorUnits:   initialBalance,
		ReservedMinorUnits:  0,
		CurrencyCode:        currencyCode,
		Status:              "ACTIVE",
	}

	if err := u.repo.CreateBalanceAccount(ctx, ba); err != nil {
		return nil, err
	}
	return ba, nil
}

// maxVersionConflictAttempts bounds how many times a prepaid transaction is
// re-run after losing an optimistic-lock race on the balance account.
const maxVersionConflictAttempts = 5

// withVersionConflictRetry runs fn in a transaction and re-runs it from scratch
// when it fails with rating.ErrVersionConflict. Concurrent reserves/debits
// against one subscriber's balance account are normal OCS traffic (several
// sessions share a balance); without a retry the loser of the race fails a
// legitimate charge. Each attempt is a fresh transaction that re-reads the
// balance, so the version check still prevents lost updates (ZN-ADR-004).
// Must not be called from inside an outer transaction: the retry relies on the
// failed attempt having been rolled back.
func (u *ratingUsecase) withVersionConflictRetry(ctx context.Context, fn func(ctx context.Context) error) error {
	var err error
	for attempt := 0; attempt < maxVersionConflictAttempts; attempt++ {
		err = u.txManager.WithinTransaction(ctx, fn)
		if !errors.Is(err, rating.ErrVersionConflict) || ctx.Err() != nil {
			return err
		}
	}
	return err
}

func (u *ratingUsecase) ReservePrepaid(ctx context.Context, tenantID, subscriberID, idempotencyKey, currencyCode string, amount int64, causationID, correlationID, traceID string) (*rating.OCSReservation, error) {
	var reservation *rating.OCSReservation

	err := u.withVersionConflictRetry(ctx, func(ctx context.Context) error {
		// 1. Idempotency Check
		existing, err := u.repo.GetOCSReservationByIdempotencyKey(ctx, tenantID, idempotencyKey)
		if err != nil {
			return err
		}
		if existing != nil {
			reservation = existing
			return nil
		}

		// 2. Fetch Balance Account
		ba, err := u.repo.GetBalanceAccount(ctx, tenantID, subscriberID)
		if err != nil {
			return err
		}
		if ba == nil {
			return errors.New("balance account not found for subscriber")
		}
		if ba.Status != "ACTIVE" {
			return fmt.Errorf("balance account is not active: status is %s", ba.Status)
		}

		// 3. Balance Check
		if ba.AvailableMinorUnits() < amount {
			return errors.New("insufficient available balance")
		}

		// 4. Update Balance Account (Lock reserved amount)
		ba.ReservedMinorUnits += amount
		if err := u.repo.UpdateBalanceAccount(ctx, ba); err != nil {
			return err
		}

		// 5. Create Reservation Aggregate
		res := &rating.OCSReservation{}
		_, err = res.Request(
			uuid.NewString(), tenantID, ba.BrandID, ba.BalanceAccountID, subscriberID, ba.AccountID, ba.CustomerID,
			"", "", idempotencyKey, currencyCode, "HALF_UP",
			ba.DataResidencyRegion, ba.JurisdictionCode,
			causationID, correlationID, traceID, "rating-charging", "system", amount,
		)
		if err != nil {
			return err
		}

		// Transition requested -> reserved
		expiry := time.Now().UTC().Add(10 * time.Minute)
		reservedEvent, err := res.Reserve(expiry, causationID, "system")
		if err != nil {
			return err
		}

		if err := u.repo.CreateOCSReservation(ctx, res); err != nil {
			return err
		}

		// 6. Write to Outbox
		payload, err := json.Marshal(reservedEvent)
		if err != nil {
			return err
		}

		if err := u.repo.CreateOutbox(ctx, "OCSReservation", res.ReservationID, reservedEvent.EventType, string(payload), tenantID, ba.BrandID); err != nil {
			return err
		}

		// Auto-authorise: this deployment charges on a single reserve→authorise→debit
		// call rather than a separate network authorisation callback. When a real OCS
		// Gy/Ro authorisation signal is wired, move this transition to that path and
		// keep ReservePrepaid at RESERVED. Failing to authorise here must abort the
		// whole reservation (roll back the tx) — we no longer swallow the error.
		authEvent, err := res.Authorise(causationID, "system")
		if err != nil {
			return fmt.Errorf("authorise reservation %s: %w", res.ReservationID, err)
		}
		if err := u.repo.UpdateOCSReservation(ctx, res); err != nil {
			return err
		}
		payloadAuth, err := json.Marshal(authEvent)
		if err != nil {
			return err
		}
		if err := u.repo.CreateOutbox(ctx, "OCSReservation", res.ReservationID, authEvent.EventType, string(payloadAuth), tenantID, ba.BrandID); err != nil {
			return err
		}

		reservation = res
		return nil
	})

	return reservation, err
}

func (u *ratingUsecase) DebitPrepaid(ctx context.Context, tenantID, reservationID string, amount int64, evidenceID, causationID, correlationID string) error {
	return u.withVersionConflictRetry(ctx, func(ctx context.Context) error {
		// 1. Fetch Reservation
		res, err := u.repo.GetOCSReservation(ctx, tenantID, reservationID)
		if err != nil {
			return err
		}
		if res == nil {
			return errors.New("reservation not found")
		}

		// 2. Fetch Balance Account
		ba, err := u.repo.GetBalanceAccount(ctx, tenantID, res.SubscriberID)
		if err != nil {
			return err
		}
		if ba == nil {
			return errors.New("balance account not found")
		}

		// A debit may never exceed what was reserved for this session. Overspend is
		// a charging-integrity fault: reject it (and evidence it) rather than let
		// money leak. (ZN-ADR-011 / CLAUDE.md §8 OCS.)
		if amount < 0 {
			return errors.New("debit amount must be non-negative")
		}
		if amount > res.ReservedMinorUnits {
			return fmt.Errorf("debit %d exceeds reserved amount %d for reservation %s",
				amount, res.ReservedMinorUnits, reservationID)
		}

		// 3. Apply Debit transition on aggregate
		event, err := res.Debit(amount, evidenceID, causationID, "system")
		if err != nil {
			return err
		}

		// 4. Update balances on account: release the full reservation hold, then
		// debit the actual consumed amount from the real balance. The balance must
		// never be driven negative — that would mean we authorised more than we
		// held, which is a bug, not a state to silently clamp to zero.
		ba.ReservedMinorUnits -= res.ReservedMinorUnits
		if ba.ReservedMinorUnits < 0 {
			return fmt.Errorf("reserved balance would go negative for account %s (data integrity fault)", ba.BalanceAccountID)
		}
		ba.BalanceMinorUnits -= amount
		if ba.BalanceMinorUnits < 0 {
			return fmt.Errorf("available balance would go negative for account %s (debit %d exceeds balance; reservation invariant violated)", ba.BalanceAccountID, amount)
		}

		if err := u.repo.UpdateBalanceAccount(ctx, ba); err != nil {
			return err
		}

		if err := u.repo.UpdateOCSReservation(ctx, res); err != nil {
			return err
		}

		// 5. Write to Outbox
		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		return u.repo.CreateOutbox(ctx, "OCSReservation", res.ReservationID, event.EventType, string(payload), tenantID, res.BrandID)
	})
}

// ExpireStaleReservations finds reservations whose window has passed and releases
// their held funds back to the balance account, transitioning them to TIMED_OUT.
// Without this, a reserve that never receives a matching debit would lock the
// reserved funds forever (CLAUDE.md §8 OCS: reservation release on timeout).
// Each reservation is processed in its own transaction so one failure cannot
// block the rest of the sweep.
func (u *ratingUsecase) ExpireStaleReservations(ctx context.Context, limit int) (int, error) {
	expired, err := u.repo.ListExpiredReservations(ctx, limit)
	if err != nil {
		return 0, err
	}

	count := 0
	for _, res := range expired {
		// Only RESERVED reservations can transition to TIMED_OUT (the OCS state
		// machine). An expired-but-AUTHORISED reservation is a distinct anomaly:
		// skip it here so it surfaces on the next sweep / monitoring rather than
		// silently mutating an authorised hold.
		if res.Status != rating.OCSStatusReserved {
			continue
		}
		r := res
		txErr := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
			ba, err := u.repo.GetBalanceAccount(ctx, r.TenantID, r.SubscriberID)
			if err != nil {
				return err
			}
			if ba == nil {
				return fmt.Errorf("balance account not found for expired reservation %s", r.ReservationID)
			}

			event, err := r.Expire(r.CausationID, "system")
			if err != nil {
				return err
			}

			// Release the hold. Guard against underflow (would indicate corruption).
			ba.ReservedMinorUnits -= r.ReservedMinorUnits
			if ba.ReservedMinorUnits < 0 {
				return fmt.Errorf("reserved balance would go negative releasing reservation %s (data integrity fault)", r.ReservationID)
			}
			if err := u.repo.UpdateBalanceAccount(ctx, ba); err != nil {
				return err
			}
			if err := u.repo.UpdateOCSReservation(ctx, r); err != nil {
				return err
			}
			payload, err := json.Marshal(event)
			if err != nil {
				return err
			}
			return u.repo.CreateOutbox(ctx, "OCSReservation", r.ReservationID, event.EventType, string(payload), r.TenantID, r.BrandID)
		})
		if txErr != nil {
			return count, fmt.Errorf("expiring reservation %s: %w", r.ReservationID, txErr)
		}
		count++
	}
	return count, nil
}

func (u *ratingUsecase) RatePostpaidUsage(ctx context.Context, req *RatePostpaidInput) (*rating.RatedCharge, error) {
	var ratedCharge *rating.RatedCharge

	if req.UsageOccurredAt.IsZero() {
		return nil, ErrMissingUsageTime
	}
	price, err := u.pricePostpaid(ctx, req)
	if err != nil {
		return nil, err
	}

	err = u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		// 1. Append Rated Charge line (Class A, append-only)
		rc, event, err := rating.AppendRatedCharge(
			uuid.NewString(), req.TenantID, req.BrandID, req.NormalisedUsageID, req.RawRecordID,
			req.SubscriberID, req.AccountID, req.CustomerID, req.ProductID,
			req.CatalogVersionID, price.ruleID, req.CurrencyCode, "HALF_UP",
			req.UsageType, req.QuantityUnit, price.taxCategory, "",
			price.region, price.jurisdiction, req.EvidenceID, req.CausationID, req.CorrelationID, req.TraceID, "rating-charging",
			price.amount, req.Quantity, req.UsageOccurredAt,
		)
		if err != nil {
			return err
		}

		// 2. Accumulate to open postpaid cycle (Class B)
		acc, err := u.repo.GetAccumulation(ctx, req.TenantID, req.BillCycleID, req.AccountID)
		if err != nil {
			return err
		}

		if acc == nil {
			// Create a new accumulation record
			acc = &postgres.Accumulation{
				AccumulationID:        uuid.NewString(),
				TenantID:              req.TenantID,
				BrandID:               req.BrandID,
				DataResidencyRegion:   price.region,
				AccountID:             req.AccountID,
				CustomerID:            req.CustomerID,
				BillCycleID:           req.BillCycleID,
				TotalAmountMinorUnits: price.amount,
				CurrencyCode:          req.CurrencyCode,
				ChargeCount:           1,
				Status:                "OPEN",
				CycleStartAt:          req.UsageOccurredAt.AddDate(0, 0, -req.UsageOccurredAt.Day()+1), // dynamic start of month
				CorrelationID:         req.CorrelationID,
			}
			if err := u.repo.CreateAccumulation(ctx, acc); err != nil {
				return err
			}
		} else {
			// Update existing accumulation
			acc.TotalAmountMinorUnits += price.amount
			acc.ChargeCount++
			if err := u.repo.UpdateAccumulation(ctx, acc); err != nil {
				return err
			}
		}

		// Link accumulation to rated charge
		rc.BillCycleID = req.BillCycleID
		rc.BillCycleAccumulationID = acc.AccumulationID

		if err := u.repo.CreateRatedCharge(ctx, rc); err != nil {
			return err
		}

		// 3. Write Outbox
		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		if err := u.repo.CreateOutbox(ctx, "RatedCharge", rc.RatedChargeID, event.EventType, string(payload), req.TenantID, req.BrandID); err != nil {
			return err
		}

		ratedCharge = rc
		return nil
	})

	return ratedCharge, err
}

// GetBalanceAccount returns a subscriber's prepaid balance, or nil when the
// subscriber has none. A missing account is not an error here — the handler
// decides that a lookup miss is a 404.
func (u *ratingUsecase) GetBalanceAccount(ctx context.Context, tenantID, subscriberID string) (*rating.BalanceAccount, error) {
	if tenantID == "" || subscriberID == "" {
		return nil, fmt.Errorf("%w: tenant_id and subscriber_id are required", ErrInvalidInput)
	}
	return u.repo.GetBalanceAccount(ctx, tenantID, subscriberID)
}

// GetReservation returns one OCS reservation so the outcome of a reserve/debit
// cycle can be inspected.
func (u *ratingUsecase) GetReservation(ctx context.Context, tenantID, reservationID string) (*rating.OCSReservation, error) {
	if tenantID == "" || reservationID == "" {
		return nil, fmt.Errorf("%w: tenant_id and reservation_id are required", ErrInvalidInput)
	}
	return u.repo.GetOCSReservation(ctx, tenantID, reservationID)
}
