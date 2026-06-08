package relationship

import (
	"errors"
	"time"
)

var ErrInvalidRelationshipType = errors.New("invalid relationship type")

const (
	TypeParent   = "PARENT"
	TypeChild    = "CHILD"
	TypePartner  = "PARTNER"
	TypeReseller = "RESELLER"
	TypeEmployee = "EMPLOYEE"
)

var validRelationshipTypes = map[string]bool{
	TypeParent: true, TypeChild: true, TypePartner: true, TypeReseller: true, TypeEmployee: true,
}

type CustomerRelationship struct {
	RelationshipID   string
	SourceCustomerID string
	TargetCustomerID string
	RelationshipType string
	CreatedAt        time.Time
}

func (r *CustomerRelationship) Validate() error {
	if r.SourceCustomerID == "" || r.TargetCustomerID == "" {
		return errors.New("source and target customer IDs are required")
	}
	if r.SourceCustomerID == r.TargetCustomerID {
		return errors.New("a customer cannot have a relationship with itself")
	}
	if !validRelationshipTypes[r.RelationshipType] {
		return ErrInvalidRelationshipType
	}
	return nil
}

func (r *CustomerRelationship) Create(id, sourceCustomerID, targetCustomerID, relationshipType string) error {
	r.RelationshipID = id
	r.SourceCustomerID = sourceCustomerID
	r.TargetCustomerID = targetCustomerID
	r.RelationshipType = relationshipType
	r.CreatedAt = time.Now().UTC()
	return r.Validate()
}
