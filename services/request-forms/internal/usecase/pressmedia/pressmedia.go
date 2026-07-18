package pressmedia

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	domain "zoikonex/request-forms/internal/domain/pressmedia"
)

// Usecase orchestrates the press / media inquiry submission flow.
type Usecase interface {
	Submit(ctx context.Context, req SubmitRequest) (*domain.PressInquiry, error)
	Get(ctx context.Context, id string) (*domain.PressInquiry, error)
	List(ctx context.Context, mailStatus string, limit int) ([]domain.PressInquiry, error)
}

// SubmitRequest carries the inputs for a new press / media inquiry.
type SubmitRequest struct {
	PressInquiryID string
	FullName       string
	Organization   string
	InquiryType    string
	Deadline       time.Time
	Details        string
	SourcePage     string
	CorrelationID  string
}

type usecase struct {
	repo       domain.Repository
	mailer     domain.Mailer
	adminEmail string
	logger     *slog.Logger
}

// NewUsecase wires the press-media usecase.
func NewUsecase(repo domain.Repository, mailer domain.Mailer, adminEmail string, logger *slog.Logger) Usecase {
	return &usecase{repo: repo, mailer: mailer, adminEmail: adminEmail, logger: logger}
}

// Submit validates and persists the submission, then attempts to notify the
// admin. The save happens first: a mail failure never discards the data. On a
// failed send the record is updated to mail_status = NOT_SENT with the reason.
func (u *usecase) Submit(ctx context.Context, req SubmitRequest) (*domain.PressInquiry, error) {
	p, err := domain.New(
		req.PressInquiryID, req.FullName, req.Organization, req.InquiryType,
		req.Deadline, req.Details, req.SourcePage, req.CorrelationID,
	)
	if err != nil {
		return nil, err
	}

	// 1) Persist first — the submission must survive a mail failure.
	if err := u.repo.Create(ctx, p); err != nil {
		return nil, err
	}

	// 2) Notify the admin. A failure is captured on the record, not returned:
	//    the caller still gets a 201 with mail_status telling them what happened.
	if mailErr := u.mailer.Send(ctx, domain.Notification{
		To:      u.adminEmail,
		Subject: fmt.Sprintf("New media inquiry — %s (%s)", displayOrg(p.Organization), p.InquiryType),
		Body:    buildAdminBody(p),
	}); mailErr != nil {
		u.logger.ErrorContext(ctx, "press media inquiry admin notification failed",
			slog.String("press_inquiry_id", p.PressInquiryID),
			slog.String("error", mailErr.Error()),
		)
		p.MarkMailFailed(mailErr.Error())
	} else {
		p.MarkMailSent()
	}

	// 3) Persist the outcome (SENT or NOT_SENT + reason).
	if err := u.repo.UpdateMailStatus(ctx, p); err != nil {
		// The submission itself is safe; only the status write failed. Log and
		// still return the created inquiry.
		u.logger.ErrorContext(ctx, "failed to persist mail status",
			slog.String("press_inquiry_id", p.PressInquiryID),
			slog.String("error", err.Error()),
		)
	}

	return p, nil
}

func (u *usecase) Get(ctx context.Context, id string) (*domain.PressInquiry, error) {
	return u.repo.GetByID(ctx, id)
}

func (u *usecase) List(ctx context.Context, mailStatus string, limit int) ([]domain.PressInquiry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return u.repo.List(ctx, mailStatus, limit)
}

func displayOrg(org string) string {
	if org == "" {
		return "(no organization)"
	}
	return org
}

func buildAdminBody(p *domain.PressInquiry) string {
	org := p.Organization
	if org == "" {
		org = "(not provided)"
	}
	return fmt.Sprintf(
		"A new press / media inquiry was submitted on ZoikoNex.\n\n"+
			"Full name:      %s\n"+
			"Organization:   %s\n"+
			"Inquiry type:   %s\n"+
			"Deadline (UTC): %s\n\n"+
			"Inquiry details:\n%s\n\n"+
			"Submitted at:   %s UTC\n"+
			"Inquiry ID:     %s\n",
		p.FullName, org, p.InquiryType,
		p.Deadline.Format("2006-01-02 15:04:05"), p.Details,
		p.CreatedAt.Format("2006-01-02 15:04:05"), p.PressInquiryID,
	)
}
