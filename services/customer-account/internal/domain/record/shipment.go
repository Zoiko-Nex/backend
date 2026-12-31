package record

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrNoAddress  = errors.New("this address is not kept for the customer any more; ask for the SIM again with the new address")
	ErrNotToPack  = errors.New("this parcel is not waiting to be packed, so its address is not shown")
	ErrNoShipment = errors.New("the customer has no such parcel")
)

// Shipment is a SIM card sent to the customer. Ordering keeps it.
type Shipment struct {
	ID          string    `json:"shipment_id"`
	AddressID   string    `json:"address_id"`
	Area        string    `json:"area"`
	Reason      string    `json:"reason"`
	SIM         string    `json:"masked_iccid"`
	Courier     string    `json:"courier,omitempty"`
	Tracking    string    `json:"tracking_number,omitempty"`
	Note        string    `json:"note,omitempty"`
	Status      string    `json:"status"`
	RequestedAt time.Time `json:"requested_at"`
}

// ToPack is the status in which a parcel's address may be read.
const ToPack = "TO_PACK"

// Address is where a SIM can be sent, by its area only.
type Address struct {
	ID   string `json:"address_id"`
	Type string `json:"address_type"`
	Area string `json:"area"`
}

// ShipmentRequest asks for a SIM card to be sent to a saved address.
type ShipmentRequest struct {
	BrandID     string `json:"brand_id"`
	RequestKey  string `json:"request_key"`
	AddressID   string `json:"address_id"`
	Area        string `json:"area"`
	Country     string `json:"country_code"`
	Reason      string `json:"reason"`
	CheckID     string `json:"check_id"`
	CheckMethod string `json:"check_method"`
	Actor       string `json:"actor"`
}

// Allow refuses a request that is not complete, or made without the customer: a
// SIM card sent to the wrong person can take the line.
func (r *ShipmentRequest) Allow(c *Check) (err error) {
	if c.Method == WithoutCustomer {
		return ErrNeedsCustomer
	}
	if r.RequestKey == "" || r.AddressID == "" {
		return fmt.Errorf("%w: choose the address", ErrInvalid)
	}
	r.Reason, err = CleanReason(r.Reason)
	return err
}

// Label is what goes on a parcel.
type Label struct {
	Name       string `json:"name"`
	Line1      string `json:"address_line_1"`
	Line2      string `json:"address_line_2,omitempty"`
	City       string `json:"city"`
	State      string `json:"state,omitempty"`
	PostalCode string `json:"postal_code,omitempty"`
	Country    string `json:"country_code"`
}

// Area is the part of an address that may be shown to anybody who works on it.
func Area(state, postalCode, country string) string {
	return strings.Join(strings.Fields(state+" "+postalCode+" "+country), " ")
}
