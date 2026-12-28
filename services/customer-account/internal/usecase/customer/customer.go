package customer

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"zoikonex/customer-account/internal/domain/customer"
	"zoikonex/customer-account/internal/domain/outbox"
	"zoikonex/customer-account/internal/repository/kyc"
	"zoikonex/customer-account/internal/repository/postgres"
	"zoikonex/customer-account/internal/usecase/contact"
)

// KYCCaseReader returns the customer's most recent KYC case
// (kyc.ErrNoCase when there is none). Implemented by kyc.Client.
type KYCCaseReader interface {
	LatestCase(ctx context.Context, customerID string) (*kyc.Case, error)
}

var (
	// ErrKYCCheckUnavailable: no KYC reader is configured or the KYC service
	// could not be asked. Activation fails closed rather than assume approval.
	ErrKYCCheckUnavailable = errors.New("KYC status could not be checked; activation refused")
	// ErrKYCNotApproved: the customer's latest KYC case is missing, not
	// APPROVED, or its approval has expired.
	ErrKYCNotApproved = errors.New("customer has no current approved KYC case")
)

// Option configures optional collaborators of the customer usecase.
type Option func(*customerUsecase)

// WithKYCReader enables activation. Without it every activation is refused.
func WithKYCReader(r KYCCaseReader) Option {
	return func(u *customerUsecase) { u.kyc = r }
}

// DetailsEraser destroys the customer's personal details, in the vault and here,
// and returns the Evidence Ledger id of the erasure. reference is the caller's
// own evidence id, if any. contact.Usecase implements it.
type DetailsEraser interface {
	Erase(ctx context.Context, who contact.Who, reference string) (evidenceID string, err error)
}

// WithDetailsEraser enables erasure. Without it every erasure is refused, so a
// customer is never marked erased while the details still exist.
func WithDetailsEraser(e DetailsEraser) Option {
	return func(u *customerUsecase) { u.eraser = e }
}

// CreateCustomerInput carries everything needed to create a Customer in DRAFT.
type CreateCustomerInput struct {
	ID           string
	PartyID      string
	TenantID     string
	BrandID      string
	CustomerType string
	Segment      string

	DataResidencyRegion string
	JurisdictionCode    string

	CausationID   string
	CorrelationID string
	TraceID       string
	SourceSystem  string
	CreatedBy     string
}

type CustomerUsecase interface {
	CreateCustomer(ctx context.Context, in CreateCustomerInput) (*customer.Customer, error)
	GetCustomer(ctx context.Context, tenantID, customerID string) (*customer.Customer, error)
	ListCustomers(ctx context.Context, tenantID string) ([]customer.Customer, error)
	SubmitForKYC(ctx context.Context, tenantID, customerID, causationID, updatedBy string) error
	ActivateCustomer(ctx context.Context, tenantID, customerID, evidenceID, causationID, updatedBy string) error
	SuspendCustomer(ctx context.Context, tenantID, customerID, reason, causationID, updatedBy string) error
	TerminateCustomer(ctx context.Context, tenantID, customerID, reason, evidenceID, causationID, updatedBy string) error
	EraseCustomer(ctx context.Context, tenantID, customerID, erasureKeyID, evidenceID, causationID, updatedBy string) error
}

type customerUsecase struct {
	repo       customer.CustomerRepository
	outboxRepo outbox.OutboxRepository
	txManager  postgres.TxManager
	kyc        KYCCaseReader
	eraser     DetailsEraser
	now        func() time.Time
}

func NewCustomerUsecase(repo customer.CustomerRepository, outboxRepo outbox.OutboxRepository, txManager postgres.TxManager, opts ...Option) CustomerUsecase {
	u := &customerUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager, now: time.Now}
	for _, o := range opts {
		o(u)
	}
	return u
}

func (u *customerUsecase) CreateCustomer(ctx context.Context, in CreateCustomerInput) (*customer.Customer, error) {
	var created *customer.Customer
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c := &customer.Customer{}
		event, err := c.Create(
			in.ID, in.PartyID, in.TenantID, in.BrandID, in.CustomerType, in.Segment,
			in.DataResidencyRegion, in.JurisdictionCode,
			in.CausationID, in.CorrelationID, in.TraceID, in.SourceSystem, in.CreatedBy,
		)
		if err != nil {
			return err
		}
		if err := u.repo.Create(ctx, c); err != nil {
			return err
		}
		if err := u.publish(ctx, c.CustomerID, event); err != nil {
			return err
		}
		created = c
		return nil
	})
	return created, err
}

func (u *customerUsecase) GetCustomer(ctx context.Context, tenantID, customerID string) (*customer.Customer, error) {
	c, err := u.repo.GetByID(ctx, tenantID, customerID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("customer not found")
	}
	return c, nil
}

func (u *customerUsecase) ListCustomers(ctx context.Context, tenantID string) ([]customer.Customer, error) {
	return u.repo.List(ctx, tenantID)
}

func (u *customerUsecase) SubmitForKYC(ctx context.Context, tenantID, customerID, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, customerID, func(c *customer.Customer) (*customer.CustomerEvent, error) {
		return c.SubmitForKYC(causationID, updatedBy)
	})
}

// ActivateCustomer moves a customer to ACTIVE only when the KYC service holds a
// current APPROVED case for them. The approved case ID becomes the activation's
// evidence. Previously activation simply declared KYC approved, with an empty
// evidence ID, whatever the KYC service said (audit B9). The evidenceID
// argument is kept for interface compatibility; the KYC case ID takes its place
// unless a caller supplied one explicitly.
func (u *customerUsecase) ActivateCustomer(ctx context.Context, tenantID, customerID, evidenceID, causationID, updatedBy string) error {
	caseID, err := u.approvedKYCCase(ctx, customerID)
	if err != nil {
		return err
	}
	if evidenceID == "" {
		evidenceID = caseID
	}
	return u.mutate(ctx, tenantID, customerID, func(c *customer.Customer) (*customer.CustomerEvent, error) {
		return c.Activate(causationID, evidenceID, updatedBy)
	})
}

func (u *customerUsecase) approvedKYCCase(ctx context.Context, customerID string) (string, error) {
	if u.kyc == nil {
		return "", ErrKYCCheckUnavailable
	}
	kc, err := u.kyc.LatestCase(ctx, customerID)
	if errors.Is(err, kyc.ErrNoCase) {
		return "", ErrKYCNotApproved
	}
	if err != nil {
		return "", errors.Join(ErrKYCCheckUnavailable, err)
	}
	if kc.Status != "APPROVED" || kc.CaseID == "" {
		return "", ErrKYCNotApproved
	}
	if kc.ExpiresAt != nil && !kc.ExpiresAt.After(u.now()) {
		return "", ErrKYCNotApproved
	}
	return kc.CaseID, nil
}

func (u *customerUsecase) SuspendCustomer(ctx context.Context, tenantID, customerID, reason, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, customerID, func(c *customer.Customer) (*customer.CustomerEvent, error) {
		return c.Suspend(reason, causationID, updatedBy)
	})
}

func (u *customerUsecase) TerminateCustomer(ctx context.Context, tenantID, customerID, reason, evidenceID, causationID, updatedBy string) error {
	return u.mutate(ctx, tenantID, customerID, func(c *customer.Customer) (*customer.CustomerEvent, error) {
		return c.Terminate(reason, causationID, evidenceID, updatedBy)
	})
}

func (u *customerUsecase) EraseCustomer(ctx context.Context, tenantID, customerID, erasureKeyID, evidenceID, causationID, updatedBy string) error {
	if u.eraser == nil {
		return contact.ErrVaultUnavailable
	}
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		evidenceID, err := u.eraser.Erase(ctx, contact.Who{TenantID: tenantID, CustomerID: customerID, Actor: updatedBy}, evidenceID)
		if err != nil {
			return err
		}
		c, err := u.repo.GetByID(ctx, tenantID, customerID)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("customer not found")
		}

		if c.LifecycleStatus != customer.StatusTerminated {
			event, err := c.Terminate("PII Erasure Request", causationID, evidenceID, updatedBy)
			if err != nil {
				return err
			}
			if err := u.publish(ctx, c.CustomerID, event); err != nil {
				return err
			}
		}

		c.PIIErasureKeyID = erasureKeyID
		now := time.Now().UTC()
		c.ErasedAt = &now
		c.ErasedBy = updatedBy
		c.CausationID = causationID
		c.EvidenceID = evidenceID

		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}

		erasedEvent := &customer.CustomerEvent{
			CustomerID:          c.CustomerID,
			PartyID:             c.PartyID,
			TenantID:            c.TenantID,
			BrandID:             c.BrandID,
			EventType:           "customer.customer.erased.v1",
			LifecycleStatus:     c.LifecycleStatus,
			DataResidencyRegion: c.DataResidencyRegion,
			JurisdictionCode:    c.JurisdictionCode,
			CausationID:         causationID,
			Reason:              "Crypto-shredded PII",
			Timestamp:           now,
		}

		return u.publish(ctx, c.CustomerID, erasedEvent)
	})
}

func (u *customerUsecase) mutate(ctx context.Context, tenantID, customerID string, apply func(*customer.Customer) (*customer.CustomerEvent, error)) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repo.GetByID(ctx, tenantID, customerID)
		if err != nil {
			return err
		}
		if c == nil {
			return errors.New("customer not found")
		}
		event, err := apply(c)
		if err != nil {
			return err
		}
		if err := u.repo.Update(ctx, c); err != nil {
			return err
		}
		return u.publish(ctx, c.CustomerID, event)
	})
}

func (u *customerUsecase) publish(ctx context.Context, customerID string, event *customer.CustomerEvent) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return u.outboxRepo.Create(ctx, &outbox.Outbox{
		AggregateType: "Customer",
		AggregateID:   customerID,
		EventType:     event.EventType,
		PayloadJSON:   string(payload),
		Status:        "PENDING",
	})
}
