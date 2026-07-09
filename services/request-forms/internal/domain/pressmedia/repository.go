package pressmedia

import "context"

// Repository is the persistence contract for the PressInquiry aggregate.
type Repository interface {
	// Create persists a new submission. It is called before the admin
	// notification is attempted so that data is never lost on a mail failure.
	Create(ctx context.Context, p *PressInquiry) error
	// UpdateMailStatus writes the mail_status / mail_error / mailed_at fields
	// after the notification attempt resolves.
	UpdateMailStatus(ctx context.Context, p *PressInquiry) error
	GetByID(ctx context.Context, id string) (*PressInquiry, error)
	List(ctx context.Context, mailStatus string, limit int) ([]PressInquiry, error)
}
