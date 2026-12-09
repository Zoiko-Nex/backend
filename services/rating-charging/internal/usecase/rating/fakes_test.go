package rating

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/zoiko/zoikonex/services/rating-charging/internal/domain/rating"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/repository/postgres"
)

// fakeTxManager runs the callback directly with no real transaction
// semantics — sufficient for exercising usecase orchestration logic in
// isolation from a database. It optionally emulates rollback-on-error by
// snapshotting fakeRatingRepository state, matching the real pgxTxManager's
// guarantee that a failed step leaves no partial state change behind.
//
// Transactions are serialised: rollback restores a whole-repo snapshot, so two
// overlapping fake transactions would let one's rollback erase the other's
// committed writes — a lost update a real database never produces.
type fakeTxManager struct {
	repo *fakeRatingRepository
	mu   sync.Mutex
}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	if f.repo == nil {
		return fn(ctx)
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	snapshot := f.repo.snapshot()
	if err := fn(ctx); err != nil {
		f.repo.restore(snapshot)
		return err
	}
	return nil
}

// fakeRatingRepository is an in-memory stand-in for postgres.RatingRepository.
// It implements just enough behavior (including optimistic-lock version
// checking, mirroring the real Postgres repo) to exercise usecase-level
// orchestration, idempotency and error paths without a database.
type fakeRatingRepository struct {
	mu sync.Mutex

	// keyed by tenantID+"/"+subscriberID
	balancesBySubscriber map[string]*rating.BalanceAccount
	// keyed by tenantID+"/"+balanceAccountID
	balancesByID map[string]*rating.BalanceAccount

	// keyed by tenantID+"/"+reservationID
	reservations map[string]*rating.OCSReservation
	// keyed by tenantID+"/"+idempotencyKey
	reservationsByIdemKey map[string]*rating.OCSReservation

	ratedCharges []*rating.RatedCharge

	// keyed by tenantID+"/"+billCycleID+"/"+accountID
	accumulations map[string]*postgres.Accumulation

	outbox []outboxEntry

	// error injection hooks
	getBalanceErr     error
	updateBalanceErr  error
	getReservationErr error
	// updateBalanceConflicts makes the next N UpdateBalanceAccount calls fail
	// with rating.ErrVersionConflict, as if a concurrent writer won the race.
	updateBalanceConflicts int

	updateBalanceCalls int
}

type outboxEntry struct {
	AggregateType string
	AggregateID   string
	EventType     string
	Payload       string
	TenantID      string
	BrandID       string
}

type repoSnapshot struct {
	balancesBySubscriber  map[string]*rating.BalanceAccount
	balancesByID          map[string]*rating.BalanceAccount
	reservations          map[string]*rating.OCSReservation
	reservationsByIdemKey map[string]*rating.OCSReservation
	ratedCharges          []*rating.RatedCharge
	accumulations         map[string]*postgres.Accumulation
	outbox                []outboxEntry
}

func newFakeRatingRepository() *fakeRatingRepository {
	return &fakeRatingRepository{
		balancesBySubscriber:  map[string]*rating.BalanceAccount{},
		balancesByID:          map[string]*rating.BalanceAccount{},
		reservations:          map[string]*rating.OCSReservation{},
		reservationsByIdemKey: map[string]*rating.OCSReservation{},
		accumulations:         map[string]*postgres.Accumulation{},
	}
}

func rkey(parts ...string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "/"
		}
		out += p
	}
	return out
}

func (f *fakeRatingRepository) snapshot() repoSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()

	cp := repoSnapshot{
		balancesBySubscriber:  make(map[string]*rating.BalanceAccount, len(f.balancesBySubscriber)),
		balancesByID:          make(map[string]*rating.BalanceAccount, len(f.balancesByID)),
		reservations:          make(map[string]*rating.OCSReservation, len(f.reservations)),
		reservationsByIdemKey: make(map[string]*rating.OCSReservation, len(f.reservationsByIdemKey)),
		accumulations:         make(map[string]*postgres.Accumulation, len(f.accumulations)),
		ratedCharges:          append([]*rating.RatedCharge{}, f.ratedCharges...),
		outbox:                append([]outboxEntry{}, f.outbox...),
	}
	for k, v := range f.balancesBySubscriber {
		cpv := *v
		cp.balancesBySubscriber[k] = &cpv
	}
	for k, v := range f.balancesByID {
		cpv := *v
		cp.balancesByID[k] = &cpv
	}
	for k, v := range f.reservations {
		cpv := *v
		cp.reservations[k] = &cpv
	}
	for k, v := range f.reservationsByIdemKey {
		cpv := *v
		cp.reservationsByIdemKey[k] = &cpv
	}
	for k, v := range f.accumulations {
		cpv := *v
		cp.accumulations[k] = &cpv
	}
	return cp
}

func (f *fakeRatingRepository) restore(s repoSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.balancesBySubscriber = s.balancesBySubscriber
	f.balancesByID = s.balancesByID
	f.reservations = s.reservations
	f.reservationsByIdemKey = s.reservationsByIdemKey
	f.accumulations = s.accumulations
	f.ratedCharges = s.ratedCharges
	f.outbox = s.outbox
}

func (f *fakeRatingRepository) seedBalanceAccount(ba *rating.BalanceAccount) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *ba
	f.balancesBySubscriber[rkey(ba.TenantID, ba.SubscriberID)] = &cp
	cp2 := *ba
	f.balancesByID[rkey(ba.TenantID, ba.BalanceAccountID)] = &cp2
}

func (f *fakeRatingRepository) GetBalanceAccount(ctx context.Context, tenantID, subscriberID string) (*rating.BalanceAccount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getBalanceErr != nil {
		return nil, f.getBalanceErr
	}
	ba, ok := f.balancesBySubscriber[rkey(tenantID, subscriberID)]
	if !ok {
		return nil, nil
	}
	cp := *ba
	return &cp, nil
}

func (f *fakeRatingRepository) CreateBalanceAccount(ctx context.Context, ba *rating.BalanceAccount) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	ba.Version = 1
	cp := *ba
	f.balancesBySubscriber[rkey(ba.TenantID, ba.SubscriberID)] = &cp
	cp2 := *ba
	f.balancesByID[rkey(ba.TenantID, ba.BalanceAccountID)] = &cp2
	return nil
}

// UpdateBalanceAccount mirrors the production repo's optimistic-lock
// behaviour: version is bumped on every successful update.
func (f *fakeRatingRepository) UpdateBalanceAccount(ctx context.Context, ba *rating.BalanceAccount) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updateBalanceCalls++
	if f.updateBalanceErr != nil {
		return f.updateBalanceErr
	}
	if f.updateBalanceConflicts > 0 {
		f.updateBalanceConflicts--
		return rating.ErrVersionConflict
	}
	existing, ok := f.balancesByID[rkey(ba.TenantID, ba.BalanceAccountID)]
	if !ok {
		return errors.New("fake: balance account not found for update")
	}
	if existing.Version != ba.Version {
		return rating.ErrVersionConflict
	}
	cp := *ba
	cp.Version = existing.Version + 1
	f.balancesByID[rkey(ba.TenantID, ba.BalanceAccountID)] = &cp
	cp2 := cp
	f.balancesBySubscriber[rkey(ba.TenantID, ba.SubscriberID)] = &cp2
	ba.Version = cp.Version
	return nil
}

func (f *fakeRatingRepository) CreateOCSReservation(ctx context.Context, res *rating.OCSReservation) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *res
	f.reservations[rkey(res.TenantID, res.ReservationID)] = &cp
	cp2 := *res
	f.reservationsByIdemKey[rkey(res.TenantID, res.IdempotencyKey)] = &cp2
	return nil
}

func (f *fakeRatingRepository) UpdateOCSReservation(ctx context.Context, res *rating.OCSReservation) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.reservations[rkey(res.TenantID, res.ReservationID)]; !ok {
		return errors.New("fake: reservation not found for update")
	}
	cp := *res
	f.reservations[rkey(res.TenantID, res.ReservationID)] = &cp
	cp2 := *res
	f.reservationsByIdemKey[rkey(res.TenantID, res.IdempotencyKey)] = &cp2
	return nil
}

func (f *fakeRatingRepository) GetOCSReservation(ctx context.Context, tenantID, reservationID string) (*rating.OCSReservation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getReservationErr != nil {
		return nil, f.getReservationErr
	}
	res, ok := f.reservations[rkey(tenantID, reservationID)]
	if !ok {
		return nil, nil
	}
	cp := *res
	return &cp, nil
}

func (f *fakeRatingRepository) GetOCSReservationByIdempotencyKey(ctx context.Context, tenantID, key string) (*rating.OCSReservation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	res, ok := f.reservationsByIdemKey[rkey(tenantID, key)]
	if !ok {
		return nil, nil
	}
	cp := *res
	return &cp, nil
}

func (f *fakeRatingRepository) ListExpiredReservations(ctx context.Context, limit int) ([]*rating.OCSReservation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*rating.OCSReservation
	for _, res := range f.reservations {
		if (res.Status == rating.OCSStatusReserved || res.Status == rating.OCSStatusAuthorised) &&
			res.ExpiresAt != nil && res.ExpiresAt.Before(time.Now().UTC()) {
			cp := *res
			out = append(out, &cp)
		}
		if len(out) >= limit && limit > 0 {
			break
		}
	}
	return out, nil
}

func (f *fakeRatingRepository) CreateRatedCharge(ctx context.Context, rc *rating.RatedCharge) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *rc
	f.ratedCharges = append(f.ratedCharges, &cp)
	return nil
}

func (f *fakeRatingRepository) GetAccumulation(ctx context.Context, tenantID, billCycleID, accountID string) (*postgres.Accumulation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	acc, ok := f.accumulations[rkey(tenantID, billCycleID, accountID)]
	if !ok {
		return nil, nil
	}
	cp := *acc
	return &cp, nil
}

func (f *fakeRatingRepository) CreateAccumulation(ctx context.Context, acc *postgres.Accumulation) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *acc
	f.accumulations[rkey(acc.TenantID, acc.BillCycleID, acc.AccountID)] = &cp
	return nil
}

func (f *fakeRatingRepository) UpdateAccumulation(ctx context.Context, acc *postgres.Accumulation) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.accumulations[rkey(acc.TenantID, acc.BillCycleID, acc.AccountID)]; !ok {
		return errors.New("fake: accumulation not found for update")
	}
	cp := *acc
	f.accumulations[rkey(acc.TenantID, acc.BillCycleID, acc.AccountID)] = &cp
	return nil
}

func (f *fakeRatingRepository) CreateOutbox(ctx context.Context, aggregateType, aggregateID, eventType, payloadJSON, tenantID, brandID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.outbox = append(f.outbox, outboxEntry{
		AggregateType: aggregateType,
		AggregateID:   aggregateID,
		EventType:     eventType,
		Payload:       payloadJSON,
		TenantID:      tenantID,
		BrandID:       brandID,
	})
	return nil
}

func (f *fakeRatingRepository) GetPending(ctx context.Context, limit int) ([]postgres.OutboxMessage, error) {
	return nil, nil
}

func (f *fakeRatingRepository) MarkProcessed(ctx context.Context, id string) error {
	return nil
}

func (f *fakeRatingRepository) outboxCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.outbox)
}

func (f *fakeRatingRepository) balanceForSubscriber(tenantID, subscriberID string) *rating.BalanceAccount {
	f.mu.Lock()
	defer f.mu.Unlock()
	ba, ok := f.balancesBySubscriber[rkey(tenantID, subscriberID)]
	if !ok {
		return nil
	}
	cp := *ba
	return &cp
}
