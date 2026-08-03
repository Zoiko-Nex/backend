package audit

import (
	"context"
	"time"

	"zoikonex/identity-tenancy/internal/domain/audit"
)

// fakeAuditTrailRepo is an in-memory stand-in for audit.AuditTrailRepository.
// Trails are kept in insertion order so List can return "the latest" as index 0,
// matching how the usecase looks up the preceding signature.
type fakeAuditTrailRepo struct {
	trails    []audit.AuditTrail
	createErr error
	listErr   error
}

func (f *fakeAuditTrailRepo) Create(ctx context.Context, log *audit.AuditTrail) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.trails = append([]audit.AuditTrail{*log}, f.trails...)
	return nil
}

func (f *fakeAuditTrailRepo) CreateChained(ctx context.Context, tenantID string, build func(precedingSig string) (*audit.AuditTrail, error)) (*audit.AuditTrail, error) {
	if f.createErr != nil {
		return nil, f.createErr
	}
	precedingSig := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	for _, tr := range f.trails { // f.trails is newest-first (see Create)
		if tr.TenantID == tenantID {
			precedingSig = tr.RowSignature
			break
		}
	}
	log, err := build(precedingSig)
	if err != nil {
		return nil, err
	}
	f.trails = append([]audit.AuditTrail{*log}, f.trails...)
	return log, nil
}

func (f *fakeAuditTrailRepo) List(ctx context.Context, tenantID, actorID, eventType string, startTime, endTime time.Time, limit int, cursor string) ([]audit.AuditTrail, string, error) {
	if f.listErr != nil {
		return nil, "", f.listErr
	}
	var out []audit.AuditTrail
	for _, tr := range f.trails {
		if tenantID != "" && tr.TenantID != tenantID {
			continue
		}
		out = append(out, tr)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, "", nil
}

// fakeOutboxRepo is an in-memory stand-in for audit.OutboxRepository.
type fakeOutboxRepo struct {
	messages     []audit.Outbox
	createErr    error
	getPendErr   error
	markProcErr  error
	markedIDs    []string
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *audit.Outbox) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.messages = append(f.messages, *msg)
	return nil
}

func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]audit.Outbox, error) {
	if f.getPendErr != nil {
		return nil, f.getPendErr
	}
	if limit > 0 && limit < len(f.messages) {
		return f.messages[:limit], nil
	}
	return f.messages, nil
}

func (f *fakeOutboxRepo) MarkProcessed(ctx context.Context, id string) error {
	if f.markProcErr != nil {
		return f.markProcErr
	}
	f.markedIDs = append(f.markedIDs, id)
	return nil
}
