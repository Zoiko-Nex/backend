package shipment_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	"zoikonex/order-management-provisioning/internal/domain/activation"
	dom "zoikonex/order-management-provisioning/internal/domain/shipment"
	pgstore "zoikonex/order-management-provisioning/internal/repository/postgres"
	uc "zoikonex/order-management-provisioning/internal/usecase/shipment"
)

type ledger struct {
	evidenceclient.NoOpClient
	down bool
}

func (l *ledger) Append(context.Context, *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	if l.down {
		return nil, errors.New("down")
	}
	return &evidenceclient.AppendResponse{EvidenceID: uuid.NewString()}, nil
}

func TestDBASIMIsSentAndFollowed(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ev := &ledger{}
	u := uc.New(uc.Deps{Repo: pgstore.NewShipmentRepository(pool), Custody: pgstore.NewCustodyRepository(pool), Evidence: ev,
		Outbox: pgstore.NewOutboxRepository(pool), Tx: pgstore.NewTxManager(pool)})
	tenant, brand, customer := uuid.NewString(), uuid.NewString(), uuid.NewString()
	prefix := fmt.Sprintf("8901240197%08d", rand.Intn(100000000))
	card := func(n, verification string) string {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, sim_type, status, provider_verification,
			custody_state) VALUES ($1, $2, $3, 'PHYSICAL', 'INVENTORY', $4, 'IN_STOCK')`, tenant, brand, prefix+n, verification); err != nil {
			t.Fatal(err)
		}
		return prefix + n
	}
	custody := func(iccid string) (s string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT custody_state FROM ordering.sim_records WHERE iccid = $1`, iccid).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	ask := func(who string) *dom.Shipment {
		t.Helper()
		in := uc.Request{TenantID: tenant, CustomerID: who, BrandID: brand, RequestKey: uuid.NewString(), AddressID: uuid.NewString(), Area: "NY 10010",
			Country: "US", Reason: "lost the old card", CheckID: uuid.NewString(), CheckMethod: "EMAIL_CODE", Actor: "agent"}
		s, err := u.Request(ctx, in)
		if err != nil || s.Status != dom.ToPack {
			t.Fatalf("%+v, %v", s, err)
		}
		if again, err := u.Request(ctx, in); err != nil || again.ID != s.ID {
			t.Fatalf("asked twice: %+v, %v", again, err)
		}
		in.AddressID = uuid.NewString()
		if _, err := u.Request(ctx, in); !errors.Is(err, dom.ErrConflict) {
			t.Fatalf("one key, two addresses: %v", err)
		}
		return s
	}
	move := func(s *dom.Shipment, m uc.Move) (*dom.Shipment, error) {
		m.Version, m.Actor = s.Version, "packer"
		if m.To == dom.Sent && m.Courier == "" {
			m.Courier, m.Tracking = "USPS", "T1"
		}
		return u.Move(ctx, tenant, brand, s.ID, m)
	}

	good, unchecked, spare := card("01", "VERIFIED"), card("02", "UNVERIFIED"), card("03", "VERIFIED")
	s := ask(customer)
	for name, iccid := range map[string]string{"not checked with the carrier": unchecked, "not in stock": prefix + "99"} {
		if _, err := move(s, uc.Move{To: dom.Sent, ICCID: iccid}); !errors.Is(err, dom.ErrConflict) {
			t.Errorf("%s: %v", name, err)
		}
	}
	ev.down = true
	if _, err := move(s, uc.Move{To: dom.Sent, ICCID: good}); !errors.Is(err, evidenceclient.ErrUnavailable) || custody(good) != "IN_STOCK" {
		t.Errorf("without evidence: %v, the SIM is %s", err, custody(good))
	}
	ev.down = false
	if _, err := move(s, uc.Move{To: dom.Delivered}); !errors.Is(err, dom.ErrConflict) {
		t.Errorf("delivered before it was sent: %v", err)
	}
	old := *s
	if s, err = move(s, uc.Move{To: dom.Sent, ICCID: good}); err != nil || s.SIMID == "" || custody(good) != "DISPATCHED" {
		t.Fatalf("%+v, %v", s, err)
	}
	if _, err := move(&old, uc.Move{To: dom.Cancelled, Note: "x"}); !errors.Is(err, dom.ErrStale) {
		t.Errorf("an old page: %v", err)
	}
	if _, err := move(ask(uuid.NewString()), uc.Move{To: dom.Sent, ICCID: good}); !errors.Is(err, dom.ErrConflict) {
		t.Errorf("one SIM in two parcels: %v", err)
	}
	if _, err := u.Move(ctx, tenant, uuid.NewString(), s.ID, uc.Move{To: dom.Delivered, Version: s.Version, Actor: "x"}); !errors.Is(err, dom.ErrNotFound) {
		t.Errorf("another brand: %v", err)
	}

	// The SIM goes on the line of the customer it was sent to, and on no other.
	reserve := func(who string) error {
		_, err := pgstore.NewActivationRepository(pool).ReserveSIM(ctx, activation.SIMReservation{TenantID: tenant, BrandID: brand, SIMType: "PHYSICAL",
			ICCID: good, OrderID: uuid.NewString(), ProvisioningID: uuid.NewString(), CustomerID: who, AccountID: uuid.NewString(), Actor: "test"})
		return err
	}
	if err := reserve(uuid.NewString()); !errors.Is(err, activation.ErrSIMNotAvailable) {
		t.Errorf("another customer took it: %v", err)
	}
	if err := reserve(customer); err != nil {
		t.Errorf("the customer it was sent to: %v", err)
	}
	if s, err = move(s, uc.Move{To: dom.Delivered}); err != nil || custody(good) != "WITH_CUSTOMER" {
		t.Fatalf("%+v, %v", s, err)
	}

	back := ask(customer)
	if back, err = move(back, uc.Move{To: dom.Sent, ICCID: spare}); err != nil {
		t.Fatal(err)
	}
	if _, err = move(back, uc.Move{To: dom.Returned}); !errors.Is(err, dom.ErrInvalid) {
		t.Errorf("returned without saying why: %v", err)
	}
	if _, err = move(back, uc.Move{To: dom.Returned, Note: "nobody home"}); err != nil || custody(spare) != "RETURNED" {
		t.Errorf("returned: %v, the SIM is %s", err, custody(spare))
	}
	if list, err := u.List(ctx, tenant, brand, dom.ToPack); err != nil || len(list) != 1 {
		t.Errorf("to pack: %+v, %v", list, err)
	}
	if list, err := u.ByCustomer(ctx, tenant, customer); err != nil || len(list) != 2 {
		t.Errorf("customer's: %+v, %v", list, err)
	}
	if _, err := u.Get(ctx, tenant, uuid.NewString(), s.ID); !errors.Is(err, dom.ErrNotFound) {
		t.Errorf("another customer reads it: %v", err)
	}
}
