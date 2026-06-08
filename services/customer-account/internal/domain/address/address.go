package address

import (
	"errors"
	"time"
)

var ErrInvalidAddressType = errors.New("invalid address type")

const (
	TypeBilling     = "BILLING"
	TypeShipping    = "SHIPPING"
	TypeBusiness    = "BUSINESS"
	TypeResidential = "RESIDENTIAL"
)

var validAddressTypes = map[string]bool{
	TypeBilling: true, TypeShipping: true, TypeBusiness: true, TypeResidential: true,
}

type Address struct {
	AddressID    string
	PartyID      string
	AddressType  string
	CountryCode  string
	State        string
	City         string
	PostalCode   string
	AddressLine1 string
	AddressLine2 string
	IsPrimary    bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type AddressEvent struct {
	AddressID string    `json:"address_id"`
	PartyID   string    `json:"party_id"`
	TenantID  string    `json:"tenant_id"`
	EventType string    `json:"event_type"`
	Timestamp time.Time `json:"timestamp"`
}

func (a *Address) Validate() error {
	if a.PartyID == "" {
		return errors.New("party ID is required")
	}
	if !validAddressTypes[a.AddressType] {
		return ErrInvalidAddressType
	}
	if a.CountryCode == "" {
		return errors.New("country code is required")
	}
	if a.AddressLine1 == "" {
		return errors.New("address line 1 is required")
	}
	return nil
}

func (a *Address) Add(id, partyID, addressType, countryCode, state, city, postalCode, line1, line2 string, isPrimary bool) (*AddressEvent, error) {
	a.AddressID = id
	a.PartyID = partyID
	a.AddressType = addressType
	a.CountryCode = countryCode
	a.State = state
	a.City = city
	a.PostalCode = postalCode
	a.AddressLine1 = line1
	a.AddressLine2 = line2
	a.IsPrimary = isPrimary
	a.CreatedAt = time.Now().UTC()
	a.UpdatedAt = time.Now().UTC()

	if err := a.Validate(); err != nil {
		return nil, err
	}

	return &AddressEvent{AddressID: a.AddressID, PartyID: a.PartyID, EventType: "AddressAdded", Timestamp: a.CreatedAt}, nil
}
