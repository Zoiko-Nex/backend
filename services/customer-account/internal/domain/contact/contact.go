package contact

import (
	"errors"
	"time"
)

var ErrInvalidContactType = errors.New("invalid contact type")

const (
	TypeEmail    = "EMAIL"
	TypeMobile   = "MOBILE"
	TypePhone    = "PHONE"
	TypeWhatsapp = "WHATSAPP"
)

var validContactTypes = map[string]bool{
	TypeEmail: true, TypeMobile: true, TypePhone: true, TypeWhatsapp: true,
}

type ContactMethod struct {
	ContactMethodID       string
	PartyID               string
	ContactType           string
	ContactValue          string
	IsPrimary             bool
	IsVerified            bool
	VerificationTimestamp *time.Time
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

type ContactEvent struct {
	ContactMethodID string    `json:"contact_method_id"`
	PartyID         string    `json:"party_id"`
	TenantID        string    `json:"tenant_id"`
	EventType       string    `json:"event_type"`
	Timestamp       time.Time `json:"timestamp"`
}

func (c *ContactMethod) Validate() error {
	if c.PartyID == "" {
		return errors.New("party ID is required")
	}
	if !validContactTypes[c.ContactType] {
		return ErrInvalidContactType
	}
	if c.ContactValue == "" {
		return errors.New("contact value is required")
	}
	return nil
}

func (c *ContactMethod) Add(id, partyID, contactType, contactValue string, isPrimary bool) (*ContactEvent, error) {
	c.ContactMethodID = id
	c.PartyID = partyID
	c.ContactType = contactType
	c.ContactValue = contactValue
	c.IsPrimary = isPrimary
	c.IsVerified = false
	c.CreatedAt = time.Now().UTC()
	c.UpdatedAt = time.Now().UTC()

	if err := c.Validate(); err != nil {
		return nil, err
	}

	return &ContactEvent{ContactMethodID: c.ContactMethodID, PartyID: c.PartyID, EventType: "ContactAdded", Timestamp: c.CreatedAt}, nil
}
