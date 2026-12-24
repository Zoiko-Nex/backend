package providergateway

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// FIXED_BROADBAND through the canonical gateway (issue #69, stage 3).
//
// What is dispatched:
//
//   - broadband.address.search, broadband.line.availability: reads.
//   - broadband.appointment.search: dispatched as a read, but the operation
//     spec marks it not auto-retry-safe, and the provider's interpreter treats
//     it as effectful, so it is attempted once and never dead-lettered.
//   - broadband.address.register, broadband.appointment.book,
//     broadband.order.submit: writes. Refused unless the gateway was built
//     WithBroadbandWrites with a SiteContactResolver. Each requires an
//     idempotency key (validated before dispatch, and refused by the
//     invocation gateway if it has no key store) and is attempted once.
//   - broadband.offering.qualify: refused always. The supplier has not said
//     whether qualification creates a lasting record.
//
// Writes and qualification are dispatched only through this gateway: the
// provider's DispatchPolicy refuses them on the raw invoke route, whatever
// their certification.
//
// An order additionally needs its site contact resolved upstream of the
// adapter. It is refused, before any connector is resolved or anything is
// sent, if the contact cannot be resolved or is incomplete.

// Broadband is the canonical fixed-broadband port. It is implemented by the
// same gateway as Usecase, and kept separate so adding it changes no existing
// consumer of Usecase.
type Broadband interface {
	SearchAddresses(ctx context.Context, req *pc.AddressSearchRequest) (*Result, error)
	CheckLineAvailability(ctx context.Context, req *pc.LineAvailabilityRequest) (*Result, error)
	QualifyOffering(ctx context.Context, req *pc.OfferingQualifyRequest) (*Result, error)
	SearchAppointments(ctx context.Context, req *pc.AppointmentSearchRequest) (*Result, error)
	RegisterAddress(ctx context.Context, req *pc.AddressRegisterRequest) (*Result, error)
	BookAppointment(ctx context.Context, req *pc.AppointmentBookRequest) (*Result, error)
	SubmitOrder(ctx context.Context, req *pc.OrderSubmitRequest) (*Result, error)
}

var _ Broadband = (*usecase)(nil)

// AsBroadband returns the broadband port of a gateway built by NewUsecase.
func AsBroadband(u Usecase) (Broadband, bool) {
	b, ok := u.(Broadband)
	return b, ok
}

// WithBroadbandWrites enables the FIXED_BROADBAND writes: address
// registration, appointment booking and order submission.
//
// It requires a site contact resolver. With nil contacts it enables nothing:
// every write stays refused, and NewUsecase logs the misconfiguration. Fail
// closed, so writes cannot be switched on without the resolver an order
// depends on.
//
// Enabling this is a decision about live supplier effects (a registered
// address, a held engineer slot, a placed order), so it is an explicit option
// rather than a default.
func WithBroadbandWrites(contacts pc.SiteContactResolver) Option {
	return func(u *usecase) {
		if contacts == nil {
			u.broadbandWrites, u.contacts = false, nil
			u.broadbandWritesRefused = true
			return
		}
		u.broadbandWrites = true
		u.contacts = contacts
	}
}

// BroadbandWritesEnabled reports whether a gateway built by NewUsecase will
// dispatch broadband writes. For startup checks and tests.
func BroadbandWritesEnabled(u Usecase) bool {
	g, ok := u.(*usecase)
	return ok && g.broadbandWrites && g.contacts != nil
}

// broadbandDispatchable is the gateway's FIXED_BROADBAND guard. It runs before
// any connector is resolved.
func (u *usecase) broadbandDispatchable(op pc.Operation) error {
	spec, ok := pc.BroadbandSpec(op)
	switch {
	case !ok:
		return pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("%s is not exposed through the canonical gateway", op), "", "")
	case spec.IsRead():
		return nil
	case spec.SideEffect == pc.SideEffectWrite && u.broadbandWrites:
		return nil
	case spec.SideEffect == pc.SideEffectWrite:
		return pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("%s is not exposed through the canonical gateway: broadband writes are not enabled on this deployment", op), "", "")
	default:
		return pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("%s is not exposed through the canonical gateway: the supplier has not confirmed whether it has a side effect", op), "", "")
	}
}

// expect verifies the adapter returned the canonical type for an operation.
func expect[T any](what string) func(any) error {
	return func(resp any) error {
		if _, ok := resp.(T); !ok {
			return pc.NewError(pc.ErrCodeUnmapped,
				fmt.Sprintf("adapter returned %T for %s", resp, what), "", "")
		}
		return nil
	}
}

func requireBody(present bool, what string) error {
	if !present {
		return pc.NewError(pc.ErrCodeInvalidRequest, what+" requires a request body", "", "")
	}
	return nil
}

func (u *usecase) SearchAddresses(ctx context.Context, req *pc.AddressSearchRequest) (*Result, error) {
	if err := requireBody(req != nil, "an address search"); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return u.dispatch(ctx, pc.OpBroadbandAddressSearch, req, expect[*pc.AddressSearchResponse]("an address search"))
}

func (u *usecase) CheckLineAvailability(ctx context.Context, req *pc.LineAvailabilityRequest) (*Result, error) {
	if err := requireBody(req != nil, "a line availability check"); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return u.dispatch(ctx, pc.OpBroadbandLineAvailability, req, expect[*pc.LineAvailabilityResponse]("a line availability check"))
}

// QualifyOffering is refused by the guard until the supplier confirms whether
// qualification has a side effect. It is a method so the refusal is explicit
// and tested, rather than an absent path someone wires around.
func (u *usecase) QualifyOffering(ctx context.Context, req *pc.OfferingQualifyRequest) (*Result, error) {
	if err := requireBody(req != nil, "an offering qualification"); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return u.dispatch(ctx, pc.OpBroadbandOfferingQualify, req, expect[*pc.OfferingQualifyResponse]("an offering qualification"))
}

func (u *usecase) SearchAppointments(ctx context.Context, req *pc.AppointmentSearchRequest) (*Result, error) {
	if err := requireBody(req != nil, "an appointment search"); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return u.dispatch(ctx, pc.OpBroadbandAppointmentSearch, req, expect[*pc.AppointmentSearchResponse]("an appointment search"))
}

func (u *usecase) RegisterAddress(ctx context.Context, req *pc.AddressRegisterRequest) (*Result, error) {
	if err := requireBody(req != nil, "an address registration"); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return u.dispatch(ctx, pc.OpBroadbandAddressRegister, req, expect[*pc.AddressRegisterResponse]("an address registration"))
}

func (u *usecase) BookAppointment(ctx context.Context, req *pc.AppointmentBookRequest) (*Result, error) {
	if err := requireBody(req != nil, "an appointment booking"); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return u.dispatch(ctx, pc.OpBroadbandAppointmentBook, req, expect[*pc.AppointmentBookingResult]("an appointment booking"))
}

// SubmitOrder places a broadband order.
//
// Refusals, in order, all before any connector is resolved or anything sent:
// an invalid request; writes not enabled; no contact resolver; a contact that
// cannot be resolved; a resolved contact missing any field the supplier needs.
func (u *usecase) SubmitOrder(ctx context.Context, req *pc.OrderSubmitRequest) (*Result, error) {
	if err := requireBody(req != nil, "an order submission"); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	if err := u.broadbandDispatchable(pc.OpBroadbandOrderSubmit); err != nil {
		return nil, err
	}
	if u.contacts == nil {
		return nil, pc.NewError(pc.ErrCodeUnsupported,
			"broadband.order.submit is not available: no site contact resolver is configured, and an order is never sent with an invented contact", "", "")
	}

	ref := strings.TrimSpace(req.CustomerContactRef)
	contact, err := u.contacts.ResolveSiteContact(ctx, ref)
	if err != nil {
		// The resolver's error text is not logged or returned: it is the one
		// place contact values could leak from. The reference is opaque.
		u.logger.WarnContext(ctx, "site contact resolution failed; order not sent",
			slog.String("tenant_id", tenantFrom(ctx)),
			slog.String("customer_contact_ref", ref))
		return nil, pc.NewError(pc.ErrCodeInvalidRequest,
			"the site contact for customer_contact_ref could not be resolved; the order was not sent", "", "")
	}
	if err := contact.Validate(); err != nil {
		return nil, err
	}

	result, err := u.dispatch(ctx, pc.OpBroadbandOrderSubmit,
		&pc.OrderSubmission{Request: req, Contact: contact},
		expect[*pc.OrderSubmitResponse]("an order submission"))
	if err != nil {
		return nil, err
	}
	// The provider echoes our order reference. An answer naming another
	// reference, or none, may be about another order: it is not reported as
	// this order's outcome. The provider may still have placed this order, so
	// the outcome is unknown. The interpreter has already declined to record
	// the provider's order id for it, so no notification is matched to it.
	if resp, _ := result.Response.(*pc.OrderSubmitResponse); resp == nil ||
		strings.TrimSpace(resp.OrderReference) != strings.TrimSpace(req.OrderReference) {
		u.logger.WarnContext(ctx, "order answer does not echo the order reference; outcome unknown",
			slog.String("tenant_id", tenantFrom(ctx)),
			slog.String("invocation_id", result.InvocationID))
		return nil, pc.NewError(pc.ErrCodeOutcomeUnknown,
			"the provider's answer does not carry this order's reference, so it cannot be taken as this order's outcome; the order may have been placed, so reconcile with the provider before repeating it", "", "")
	}
	return result, nil
}
