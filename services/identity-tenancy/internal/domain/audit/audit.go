package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// Domain Errors
var (
	ErrImmutableAuditLog = errors.New("audit log records are strictly immutable and cannot be updated or deleted")
	ErrInvalidSignature  = errors.New("audit row signature verification failed: chain integrity compromise detected")
)

// Validate AuditTrail checks the structural invariants
func (a *AuditTrail) Validate() error {
	if a.ID == "" {
		return errors.New("audit log ID is required")
	}
	if a.TenantID == "" {
		return errors.New("tenant ID is required")
	}
	if a.EventType == "" {
		return errors.New("event type is required")
	}
	if a.ActorID == "" {
		return errors.New("actor ID is required")
	}
	if a.ActorType == "" {
		return errors.New("actor type is required")
	}
	return nil
}

// CalculateRowSignature computes secure SHA-256 row-chained signature
func (a *AuditTrail) CalculateRowSignature(precedingSignature string) string {
	payload := fmt.Sprintf("%s:%s:%s:%s:%s:%s:%s:%s:%s",
		a.ID,
		a.TenantID,
		a.EventType,
		a.ActorID,
		a.ActorType,
		a.ClientIP,
		a.UserAgent,
		a.PayloadJSON,
		precedingSignature,
	)

	h := sha256.New()
	h.Write([]byte(payload))
	return hex.EncodeToString(h.Sum(nil))
}

// VerifySignature checks the integrity of this audit log row relative to the chain
func (a *AuditTrail) VerifySignature(precedingSignature string) bool {
	expectedSig := a.CalculateRowSignature(precedingSignature)
	return a.RowSignature == expectedSig
}

// Append initializes and chains a new AuditTrail record
func (a *AuditTrail) Append(id, tenantID, eventType, actorID, actorType, ip, ua, payload, precedingSig string) error {
	a.ID = id
	a.TenantID = tenantID
	a.EventType = eventType
	a.ActorID = actorID
	a.ActorType = actorType
	a.ClientIP = ip
	a.UserAgent = ua
	a.PayloadJSON = payload
	a.Timestamp = time.Now().UTC()

	if err := a.Validate(); err != nil {
		return err
	}

	a.RowSignature = a.CalculateRowSignature(precedingSig)
	return nil
}

// Validate Outbox
func (o *Outbox) Validate() error {
	if o.ID == "" {
		return errors.New("outbox ID is required")
	}
	if o.AggregateType == "" {
		return errors.New("aggregate type is required")
	}
	if o.AggregateID == "" {
		return errors.New("aggregate ID is required")
	}
	if o.EventType == "" {
		return errors.New("event type is required")
	}
	if o.PayloadJSON == "" {
		return errors.New("payload JSON is required")
	}
	return nil
}
