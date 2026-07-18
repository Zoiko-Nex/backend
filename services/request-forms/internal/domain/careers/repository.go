package careers

import "context"

// Repository is the persistence contract for the CareerApplication aggregate.
type Repository interface {
	// Create persists a new application (résumé bytes included). It is called
	// before the admin notification is attempted so that data is never lost on
	// a mail failure.
	Create(ctx context.Context, c *CareerApplication) error
	// UpdateMailStatus writes the mail_status / mail_error / mailed_at fields
	// after the notification attempt resolves.
	UpdateMailStatus(ctx context.Context, c *CareerApplication) error
	// GetByID returns application metadata (résumé bytes are omitted).
	GetByID(ctx context.Context, id string) (*CareerApplication, error)
	// GetResume returns the stored résumé bytes plus its filename and content
	// type, for download. Returns ok=false when the application does not exist.
	GetResume(ctx context.Context, id string) (data []byte, filename, contentType string, ok bool, err error)
	// List returns application metadata (résumé bytes are omitted).
	List(ctx context.Context, mailStatus string, limit int) ([]CareerApplication, error)
}
