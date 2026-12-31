package contact

import (
	"context"

	"github.com/zoiko/zoikonex/packages/platform/piivault"

	dom "zoikonex/customer-account/internal/domain/contact"
	"zoikonex/customer-account/internal/domain/record"
)

// Shipments keeps the SIM cards sent to customers. holders.Client implements it.
type Shipments interface {
	RequestShipment(ctx context.Context, tenantID, customerID string, r record.ShipmentRequest) error
	Shipment(ctx context.Context, tenantID, customerID, shipmentID string) (*record.Shipment, error)
}

// SetShipments turns on sending SIM cards (closure item 27).
func (i *Identity) SetShipments(s Shipments) { i.shipments = s }

// address answers the customer's address, if it is still kept.
func (i *Identity) address(ctx context.Context, h *dom.Holder, id string) (*dom.Address, error) {
	all, err := i.repo.ListAddresses(ctx, h)
	if err != nil {
		return nil, err
	}
	for n, a := range all {
		if a.ID == id && a.Status == dom.StatusActive {
			return &all[n], nil
		}
	}
	return nil, record.ErrNoAddress
}

// SendSIM asks ordering for a SIM card to be sent to a saved address.
func (i *Identity) SendSIM(ctx context.Context, who Who, r record.ShipmentRequest) error {
	if i.shipments == nil {
		return record.ErrLineService
	}
	c, err := i.openCheck(ctx, who)
	if err != nil {
		return err
	}
	if err := r.Allow(c); err != nil {
		return err
	}
	if err := i.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) error {
		a, err := i.address(ctx, h, r.AddressID)
		if err != nil {
			return err
		}
		r.BrandID, r.Area, r.Country = h.BrandID, record.Area(a.State, a.PostalCode, a.CountryCode), a.CountryCode
		return nil
	}); err != nil {
		return err
	}
	r.CheckID, r.CheckMethod, r.Actor = c.ID, c.Method, who.Actor
	return i.shipments.RequestShipment(ctx, who.TenantID, who.CustomerID, r)
}

// ShippingLabel answers the name and address for a parcel that waits to be
// packed. Who read it is recorded before it is answered.
func (i *Identity) ShippingLabel(ctx context.Context, who Who, shipmentID string) (*record.Label, error) {
	if i.shipments == nil || i.vault == nil {
		return nil, record.ErrLineService
	}
	s, err := i.shipments.Shipment(ctx, who.TenantID, who.CustomerID, shipmentID)
	if err != nil {
		return nil, err
	}
	if s.Status != record.ToPack {
		return nil, record.ErrNotToPack
	}
	var a *dom.Address
	var token string
	if err := i.inTx(ctx, who, func(ctx context.Context, h *dom.Holder) (err error) {
		if h.Erased {
			return dom.ErrErased
		}
		if a, err = i.address(ctx, h, s.AddressID); err != nil {
			return err
		}
		if token, err = i.checks.NameToken(ctx, who.TenantID, who.CustomerID); err != nil {
			return err
		}
		_, err = i.record(ctx, h, "CustomerAddress", a.ID, "customer.address.read_for_shipment.v1", who.Actor, map[string]any{"shipment_id": shipmentID})
		return err
	}); err != nil {
		return nil, err
	}
	name, err := i.name(ctx, who.TenantID, token)
	if err != nil {
		return nil, err
	}
	f, err := i.vault.Read(ctx, who.TenantID, a.Token, piivault.PurposeCustomerCare)
	if err != nil {
		return nil, err
	}
	return &record.Label{Name: name, Line1: f["address_line_1"], Line2: f["address_line_2"], City: f["city"], State: a.State,
		PostalCode: a.PostalCode, Country: a.CountryCode}, nil
}
