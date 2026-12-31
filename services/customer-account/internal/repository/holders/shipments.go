package holders

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"zoikonex/customer-account/internal/domain/record"
)

// parcel is a shipment as ordering answers it, with the whole SIM number.
type parcel struct {
	record.Shipment
	ICCID string `json:"iccid"`
}

func (p parcel) masked() record.Shipment {
	if p.ICCID != "" {
		p.SIM = maskICCID(p.ICCID)
	}
	return p.Shipment
}

func (c Client) shipments(ctx context.Context, tenantID, customerID string) ([]record.Shipment, error) {
	var in struct {
		Shipments []parcel `json:"shipments"`
	}
	if err := c.Orders.Do(ctx, http.MethodGet, tenantID, customerRecord(customerID)+"/shipments", nil, &in); err != nil {
		return nil, err
	}
	out := make([]record.Shipment, 0, len(in.Shipments))
	for _, p := range in.Shipments {
		out = append(out, p.masked())
	}
	return out, nil
}

func (c Client) RequestShipment(ctx context.Context, tenantID, customerID string, r record.ShipmentRequest) error {
	return lineError(c.Orders.Do(ctx, http.MethodPost, tenantID, customerRecord(customerID)+"/shipments", r, nil))
}

func (c Client) Shipment(ctx context.Context, tenantID, customerID, shipmentID string) (*record.Shipment, error) {
	var p parcel
	err := lineError(c.Orders.Do(ctx, http.MethodGet, tenantID, customerRecord(customerID)+"/shipments/"+url.PathEscape(shipmentID), nil, &p))
	if errors.Is(err, record.ErrNoLine) { // the same refusal, about a parcel
		err = record.ErrNoShipment
	}
	s := p.masked()
	return &s, err
}
