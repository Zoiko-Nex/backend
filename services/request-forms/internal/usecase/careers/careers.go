package careers

import (
	"context"
	"fmt"
	"log/slog"

	domain "zoikonex/request-forms/internal/domain/careers"
)

// Usecase orchestrates the career application submission flow.
type Usecase interface {
	Submit(ctx context.Context, req SubmitRequest) (*domain.CareerApplication, error)
	Get(ctx context.Context, id string) (*domain.CareerApplication, error)
	GetResume(ctx context.Context, id string) (data []byte, filename, contentType string, ok bool, err error)
	List(ctx context.Context, mailStatus string, limit int) ([]domain.CareerApplication, error)
}

// SubmitRequest carries the inputs for a new career application. ResumeData is
// the already-decoded résumé bytes (the HTTP layer decodes the base64 payload).
type SubmitRequest struct {
	CareerApplicationID string
	FullName            string
	Email               string
	Phone               string
	LinkedInURL         string
	PortfolioURL        string
	Experience          string
	Motivation          string
	Role                string
	ResumeFilename      string
	ResumeContentType   string
	ResumeData          []byte
	Consent             bool
	SourcePage          string
	CorrelationID       string
}

type usecase struct {
	repo       domain.Repository
	mailer     domain.Mailer
	adminEmail string
	logger     *slog.Logger
}

// NewUsecase wires the careers usecase.
func NewUsecase(repo domain.Repository, mailer domain.Mailer, adminEmail string, logger *slog.Logger) Usecase {
	return &usecase{repo: repo, mailer: mailer, adminEmail: adminEmail, logger: logger}
}

// Submit validates and persists the application (résumé included), then attempts
// to notify the admin. The save happens first: a mail failure never discards the
// data. On a failed send the record is updated to mail_status = NOT_SENT.
func (u *usecase) Submit(ctx context.Context, req SubmitRequest) (*domain.CareerApplication, error) {
	c, err := domain.New(domain.NewInput{
		CareerApplicationID: req.CareerApplicationID,
		FullName:            req.FullName,
		Email:               req.Email,
		Phone:               req.Phone,
		LinkedInURL:         req.LinkedInURL,
		PortfolioURL:        req.PortfolioURL,
		Experience:          req.Experience,
		Motivation:          req.Motivation,
		Role:                req.Role,
		ResumeFilename:      req.ResumeFilename,
		ResumeContentType:   req.ResumeContentType,
		ResumeData:          req.ResumeData,
		Consent:             req.Consent,
		SourcePage:          req.SourcePage,
		CorrelationID:       req.CorrelationID,
	})
	if err != nil {
		return nil, err
	}

	// 1) Persist first — the application must survive a mail failure.
	if err := u.repo.Create(ctx, c); err != nil {
		return nil, err
	}

	// 2) Notify the admin. A failure is captured on the record, not returned.
	if mailErr := u.mailer.Send(ctx, domain.Notification{
		To:      u.adminEmail,
		Subject: fmt.Sprintf("New career application — %s", c.FullName),
		Body:    buildAdminBody(c),
	}); mailErr != nil {
		u.logger.ErrorContext(ctx, "career application admin notification failed",
			slog.String("career_application_id", c.CareerApplicationID),
			slog.String("error", mailErr.Error()),
		)
		c.MarkMailFailed(mailErr.Error())
	} else {
		c.MarkMailSent()
	}

	// 3) Persist the outcome (SENT or NOT_SENT + reason).
	if err := u.repo.UpdateMailStatus(ctx, c); err != nil {
		u.logger.ErrorContext(ctx, "failed to persist mail status",
			slog.String("career_application_id", c.CareerApplicationID),
			slog.String("error", err.Error()),
		)
	}

	return c, nil
}

func (u *usecase) Get(ctx context.Context, id string) (*domain.CareerApplication, error) {
	return u.repo.GetByID(ctx, id)
}

func (u *usecase) GetResume(ctx context.Context, id string) (data []byte, filename, contentType string, ok bool, err error) {
	return u.repo.GetResume(ctx, id)
}

func (u *usecase) List(ctx context.Context, mailStatus string, limit int) ([]domain.CareerApplication, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return u.repo.List(ctx, mailStatus, limit)
}

func buildAdminBody(c *domain.CareerApplication) string {
	val := func(s string) string {
		if s == "" {
			return "(not provided)"
		}
		return s
	}
	return fmt.Sprintf(
		"A new career application was submitted on ZoikoNex.\n\n"+
			"Role applied for: %s\n"+
			"Full name:      %s\n"+
			"Email:          %s\n"+
			"Phone:          %s\n"+
			"LinkedIn:       %s\n"+
			"GitHub/Portfolio: %s\n\n"+
			"Experience:\n%s\n\n"+
			"Motivation:\n%s\n\n"+
			"Résumé:         %s (%s, %d bytes) — stored in request_forms.career_applications\n\n"+
			"Submitted at:   %s UTC\n"+
			"Application ID: %s\n",
		val(c.Role),
		c.FullName, c.Email, val(c.Phone), val(c.LinkedInURL), val(c.PortfolioURL),
		val(c.Experience), val(c.Motivation),
		c.ResumeFilename, c.ResumeContentType, c.ResumeSize,
		c.CreatedAt.Format("2006-01-02 15:04:05"), c.CareerApplicationID,
	)
}
