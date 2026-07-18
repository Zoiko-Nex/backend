package contactus

import (
	"context"
	"fmt"
	"log/slog"

	domain "zoikonex/request-forms/internal/domain/contactus"
)

// Usecase orchestrates the contact-us inquiry submission flow.
type Usecase interface {
	Submit(ctx context.Context, req SubmitRequest) (*domain.ContactInquiry, error)
	Get(ctx context.Context, id string) (*domain.ContactInquiry, error)
	List(ctx context.Context, mailStatus string, limit int) ([]domain.ContactInquiry, error)
}

// SubmitRequest carries the inputs for a new contact-us inquiry.
type SubmitRequest struct {
	ContactUsID   string
	InquiryType   string
	FullName      string
	WorkEmail     string
	Country       string
	Message       string
	Consent       bool
	SourcePage    string
	CorrelationID string
}

type usecase struct {
	repo       domain.Repository
	mailer     domain.Mailer
	adminEmail string
	logger     *slog.Logger
}

// NewUsecase wires the contact-us usecase.
func NewUsecase(repo domain.Repository, mailer domain.Mailer, adminEmail string, logger *slog.Logger) Usecase {
	return &usecase{repo: repo, mailer: mailer, adminEmail: adminEmail, logger: logger}
}

// Submit validates and persists the submission, then attempts to notify the
// admin. The save happens first: a mail failure never discards the data. On a
// failed send the record is updated to mail_status = NOT_SENT with the reason.
func (u *usecase) Submit(ctx context.Context, req SubmitRequest) (*domain.ContactInquiry, error) {
	c, err := domain.New(
		req.ContactUsID, req.InquiryType, req.FullName, req.WorkEmail,
		req.Country, req.Message, req.Consent, req.SourcePage, req.CorrelationID,
	)
	if err != nil {
		return nil, err
	}

	// 1) Persist first — the submission must survive a mail failure.
	if err := u.repo.Create(ctx, c); err != nil {
		return nil, err
	}

	// 2) Notify the admin. A failure is captured on the record, not returned:
	//    the caller still gets a 201 with mail_status telling them what happened.
	if mailErr := u.mailer.Send(ctx, domain.Notification{
		To:      u.adminEmail,
		Subject: fmt.Sprintf("New contact inquiry — %s (%s)", c.FullName, c.InquiryTypeLabel()),
		Body:    buildAdminBody(c),
	}); mailErr != nil {
		u.logger.ErrorContext(ctx, "contact inquiry admin notification failed",
			slog.String("contact_us_id", c.ContactUsID),
			slog.String("error", mailErr.Error()),
		)
		c.MarkMailFailed(mailErr.Error())
	} else {
		c.MarkMailSent()
	}

	// 3) Persist the outcome (SENT or NOT_SENT + reason).
	if err := u.repo.UpdateMailStatus(ctx, c); err != nil {
		// The submission itself is safe; only the status write failed. Log and
		// still return the created inquiry.
		u.logger.ErrorContext(ctx, "failed to persist mail status",
			slog.String("contact_us_id", c.ContactUsID),
			slog.String("error", err.Error()),
		)
	}

	return c, nil
}

func (u *usecase) Get(ctx context.Context, id string) (*domain.ContactInquiry, error) {
	return u.repo.GetByID(ctx, id)
}

func (u *usecase) List(ctx context.Context, mailStatus string, limit int) ([]domain.ContactInquiry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return u.repo.List(ctx, mailStatus, limit)
}

func buildAdminBody(c *domain.ContactInquiry) string {
	return fmt.Sprintf(
		"A new contact inquiry was submitted on ZoikoNex.\n\n"+
			"Inquiry type:   %s\n"+
			"Full name:      %s\n"+
			"Work email:     %s\n"+
			"Country/region: %s\n\n"+
			"Message:\n%s\n\n"+
			"Submitted at:   %s UTC\n"+
			"Inquiry ID:     %s\n",
		c.InquiryTypeLabel(), c.FullName, c.WorkEmail, c.Country,
		c.Message, c.CreatedAt.Format("2006-01-02 15:04:05"), c.ContactUsID,
	)
}
