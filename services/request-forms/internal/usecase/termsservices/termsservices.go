package termsservices

import (
	"context"
	"fmt"
	"log/slog"

	domain "zoikonex/request-forms/internal/domain/termsservices"
)

// Usecase orchestrates the terms-and-services review request submission flow.
type Usecase interface {
	Submit(ctx context.Context, req SubmitRequest) (*domain.TermsRequest, error)
	Get(ctx context.Context, id string) (*domain.TermsRequest, error)
	List(ctx context.Context, mailStatus string, limit int) ([]domain.TermsRequest, error)
}

// SubmitRequest carries the inputs for a new terms-and-services review request.
type SubmitRequest struct {
	TermsServiceID string
	Company        string
	Role           string
	Email          string
	CompanyType    string
	LaunchMarket   string
	ReviewNeed     string
	Timeline       string
	Message        string
	Consent        bool
	SourcePage     string
	CorrelationID  string
}

type usecase struct {
	repo       domain.Repository
	mailer     domain.Mailer
	adminEmail string
	logger     *slog.Logger
}

// NewUsecase wires the terms-and-services usecase.
func NewUsecase(repo domain.Repository, mailer domain.Mailer, adminEmail string, logger *slog.Logger) Usecase {
	return &usecase{repo: repo, mailer: mailer, adminEmail: adminEmail, logger: logger}
}

// Submit validates and persists the submission, then attempts to notify the
// admin. The save happens first: a mail failure never discards the data. On a
// failed send the record is updated to mail_status = NOT_SENT with the reason.
func (u *usecase) Submit(ctx context.Context, req SubmitRequest) (*domain.TermsRequest, error) {
	t, err := domain.New(
		req.TermsServiceID, req.Company, req.Role, req.Email,
		req.CompanyType, req.LaunchMarket, req.ReviewNeed, req.Timeline,
		req.Message, req.Consent, req.SourcePage, req.CorrelationID,
	)
	if err != nil {
		return nil, err
	}

	// 1) Persist first — the submission must survive a mail failure.
	if err := u.repo.Create(ctx, t); err != nil {
		return nil, err
	}

	// 2) Notify the admin. A failure is captured on the record, not returned:
	//    the caller still gets a 201 with mail_status telling them what happened.
	if mailErr := u.mailer.Send(ctx, domain.Notification{
		To:      u.adminEmail,
		Subject: fmt.Sprintf("New terms review request — %s (%s)", t.Company, t.ReviewNeedLabel()),
		Body:    buildAdminBody(t),
	}); mailErr != nil {
		u.logger.ErrorContext(ctx, "terms review admin notification failed",
			slog.String("terms_service_id", t.TermsServiceID),
			slog.String("error", mailErr.Error()),
		)
		t.MarkMailFailed(mailErr.Error())
	} else {
		t.MarkMailSent()
	}

	// 3) Persist the outcome (SENT or NOT_SENT + reason).
	if err := u.repo.UpdateMailStatus(ctx, t); err != nil {
		// The submission itself is safe; only the status write failed. Log and
		// still return the created request.
		u.logger.ErrorContext(ctx, "failed to persist mail status",
			slog.String("terms_service_id", t.TermsServiceID),
			slog.String("error", err.Error()),
		)
	}

	return t, nil
}

func (u *usecase) Get(ctx context.Context, id string) (*domain.TermsRequest, error) {
	return u.repo.GetByID(ctx, id)
}

func (u *usecase) List(ctx context.Context, mailStatus string, limit int) ([]domain.TermsRequest, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return u.repo.List(ctx, mailStatus, limit)
}

func buildAdminBody(t *domain.TermsRequest) string {
	launchMarket := t.LaunchMarket
	if launchMarket == "" {
		launchMarket = "—"
	}
	timeline := t.TimelineLabel()
	if timeline == "" {
		timeline = "—"
	}
	message := t.Message
	if message == "" {
		message = "—"
	}
	return fmt.Sprintf(
		"A new terms & services review request was submitted on ZoikoNex.\n\n"+
			"Company:        %s\n"+
			"Role:           %s\n"+
			"Work email:     %s\n"+
			"Company type:   %s\n"+
			"Launch market:  %s\n"+
			"Review need:    %s\n"+
			"Timeline:       %s\n\n"+
			"Message:\n%s\n\n"+
			"Submitted at:   %s UTC\n"+
			"Request ID:     %s\n",
		t.Company, t.Role, t.Email, t.CompanyTypeLabel(), launchMarket,
		t.ReviewNeedLabel(), timeline, message,
		t.CreatedAt.Format("2006-01-02 15:04:05"), t.TermsServiceID,
	)
}
