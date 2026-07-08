package demorequest

import (
	"context"
	"fmt"
	"log/slog"

	domain "zoikonex/request-forms/internal/domain/demorequest"
)

// Usecase orchestrates the request-forms submission flow.
type Usecase interface {
	Submit(ctx context.Context, req SubmitRequest) (*domain.DemoRequest, error)
	Get(ctx context.Context, id string) (*domain.DemoRequest, error)
	List(ctx context.Context, mailStatus string, limit int) ([]domain.DemoRequest, error)
}

// SubmitRequest carries the inputs for a new demo request.
type SubmitRequest struct {
	DemoRequestID       string
	FullName            string
	WorkEmail           string
	Organization        string
	JobTitle            string
	Country             string
	OperatorType        string
	ProjectRequirements string
	SourcePage          string
	CorrelationID       string
}

type usecase struct {
	repo       domain.Repository
	mailer     domain.Mailer
	adminEmail string
	logger     *slog.Logger
}

// NewUsecase wires the request-forms usecase.
func NewUsecase(repo domain.Repository, mailer domain.Mailer, adminEmail string, logger *slog.Logger) Usecase {
	return &usecase{repo: repo, mailer: mailer, adminEmail: adminEmail, logger: logger}
}

// Submit validates and persists the submission, then attempts to notify the
// admin. The save happens first: a mail failure never discards the data. On a
// failed send the record is updated to mail_status = NOT_SENT with the reason.
func (u *usecase) Submit(ctx context.Context, req SubmitRequest) (*domain.DemoRequest, error) {
	d, err := domain.New(
		req.DemoRequestID, req.FullName, req.WorkEmail, req.Organization,
		req.JobTitle, req.Country, req.OperatorType, req.ProjectRequirements,
		req.SourcePage, req.CorrelationID,
	)
	if err != nil {
		return nil, err
	}

	// 1) Persist first — the submission must survive a mail failure.
	if err := u.repo.Create(ctx, d); err != nil {
		return nil, err
	}

	// 2) Notify the admin. A failure is captured on the record, not returned:
	//    the caller still gets a 201 with mail_status telling them what happened.
	if mailErr := u.mailer.Send(ctx, domain.Notification{
		To:      u.adminEmail,
		Subject: fmt.Sprintf("New demo request — %s (%s)", d.Organization, d.OperatorType),
		Body:    buildAdminBody(d),
	}); mailErr != nil {
		u.logger.ErrorContext(ctx, "demo request admin notification failed",
			slog.String("demo_request_id", d.DemoRequestID),
			slog.String("error", mailErr.Error()),
		)
		d.MarkMailFailed(mailErr.Error())
	} else {
		d.MarkMailSent()
	}

	// 3) Persist the outcome (SENT or NOT_SENT + reason).
	if err := u.repo.UpdateMailStatus(ctx, d); err != nil {
		// The submission itself is safe; only the status write failed. Log and
		// still return the created request.
		u.logger.ErrorContext(ctx, "failed to persist mail status",
			slog.String("demo_request_id", d.DemoRequestID),
			slog.String("error", err.Error()),
		)
	}

	return d, nil
}

func (u *usecase) Get(ctx context.Context, id string) (*domain.DemoRequest, error) {
	return u.repo.GetByID(ctx, id)
}

func (u *usecase) List(ctx context.Context, mailStatus string, limit int) ([]domain.DemoRequest, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return u.repo.List(ctx, mailStatus, limit)
}

func buildAdminBody(d *domain.DemoRequest) string {
	jobTitle := d.JobTitle
	if jobTitle == "" {
		jobTitle = "(not provided)"
	}
	project := d.ProjectRequirements
	if project == "" {
		project = "(none provided)"
	}
	return fmt.Sprintf(
		"A new demo request was submitted on ZoikoNex.\n\n"+
			"Full name:      %s\n"+
			"Work email:     %s\n"+
			"Organization:   %s\n"+
			"Job title:      %s\n"+
			"Country/market: %s\n"+
			"Operator type:  %s\n\n"+
			"Project requirements:\n%s\n\n"+
			"Submitted at:   %s UTC\n"+
			"Request ID:     %s\n",
		d.FullName, d.WorkEmail, d.Organization, jobTitle,
		d.Country, d.OperatorType, project,
		d.CreatedAt.Format("2006-01-02 15:04:05"), d.DemoRequestID,
	)
}
