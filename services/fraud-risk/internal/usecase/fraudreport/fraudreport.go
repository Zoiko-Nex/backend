// Package fraudreport takes public fraud reports and shows them to staff.
package fraudreport

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/piivault"

	"zoikonex/fraud-risk/internal/domain/fraudcase"
	dom "zoikonex/fraud-risk/internal/domain/fraudreport"
)

const (
	perSource = 5
	perForm   = 60
	window    = time.Hour
)

// Vault keeps the reporter's details. piivault.Client implements it.
type Vault interface {
	Store(ctx context.Context, tenantID, brandID, subjectID string, fields map[string]string) (string, error)
	Read(ctx context.Context, tenantID, token, purpose string) (map[string]string, error)
}

// Cases opens fraud cases. The fraud case usecase implements it.
type Cases interface {
	OpenCase(ctx context.Context, tenantID, brandID, caseType, description string, riskScore int, customerID, subscriberID, accountID, reportChannel string) (*fraudcase.FraudCase, error)
}

type Tx interface {
	WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error
}

type Service struct {
	repo  dom.Repository
	cases Cases
	tx    Tx
	vault Vault // nil: no report can be taken
	now   func() time.Time

	mu   sync.Mutex
	sent map[string][]time.Time
}

func New(repo dom.Repository, cases Cases, tx Tx, vault Vault) *Service {
	return &Service{repo: repo, cases: cases, tx: tx, vault: vault, now: time.Now, sent: map[string][]time.Time{}}
}

// PublicForm is what anybody may see. Not accepting: the page shows only how
// to reach the brand.
type PublicForm struct {
	BrandName string `json:"brand_name"`
	HelpPhone string `json:"help_phone,omitempty"`
	HelpEmail string `json:"help_email,omitempty"`
	Accepting bool   `json:"accepting"`
}

func (s *Service) PublicForm(ctx context.Context, formID string) (*PublicForm, error) {
	f, err := s.repo.OpenForm(ctx, formID)
	if err != nil {
		return nil, err
	}
	return &PublicForm{BrandName: f.BrandName, HelpPhone: f.HelpPhone, HelpEmail: f.HelpEmail, Accepting: s.vault != nil}, nil
}

// Submit opens a case for the report and returns its reference. source is the
// sender's address, "" when it is not known.
func (s *Service) Submit(ctx context.Context, formID, source string, in dom.Submission) (string, error) {
	f, err := s.repo.OpenForm(ctx, formID)
	if err != nil {
		return "", err
	}
	if err := in.Check(s.now()); err != nil {
		return "", err
	}
	if ref, err := s.repo.Sent(ctx, f.TenantID, f.FormID, in.SubmissionID); ref != "" || err != nil {
		return ref, err
	}
	if s.vault == nil {
		return "", dom.ErrUnavailable
	}
	if !s.allow(f.FormID, source) {
		return "", dom.ErrTooMany
	}
	r := &dom.Report{TenantID: f.TenantID, FormID: f.FormID, SubmissionID: in.SubmissionID, Reference: "FR-" + rand.Text()[:10],
		Kind: in.Kind, HappenedOn: in.HappenedOn, DocumentsWanted: in.DocumentsWanted}
	contact := map[string]string{"legal_name": in.Name}
	if in.Phone != "" {
		contact["phone"] = in.Phone
	}
	if in.Email != "" {
		contact["email"] = in.Email
	}
	if r.ContactToken, err = s.vault.Store(ctx, f.TenantID, f.BrandID, in.SubmissionID, contact); err != nil {
		return "", fmt.Errorf("%w: %v", dom.ErrUnavailable, err)
	}
	if in.Line != "" {
		if r.LineToken, err = s.vault.Store(ctx, f.TenantID, f.BrandID, in.SubmissionID, map[string]string{"phone": in.Line}); err != nil {
			return "", fmt.Errorf("%w: %v", dom.ErrUnavailable, err)
		}
	}
	caseType, description, score := in.Case()
	err = s.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := s.cases.OpenCase(ctx, f.TenantID, f.BrandID, caseType, description, score, "", "", "", fraudcase.ReportChannelCustomer)
		if err != nil {
			return err
		}
		r.CaseID = c.ID
		return s.repo.Create(ctx, r)
	})
	if errors.Is(err, dom.ErrDuplicate) {
		return s.repo.Sent(ctx, f.TenantID, f.FormID, in.SubmissionID)
	}
	return r.Reference, err
}

// allow counts a sending against its source and its form. The counts are in
// memory: they only slow a flood down, and no address is stored.
func (s *Service) allow(formID, source string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for k, times := range s.sent {
		for len(times) > 0 && now.Sub(times[0]) >= window {
			times = times[1:]
		}
		if s.sent[k] = times; len(times) == 0 {
			delete(s.sent, k)
		}
	}
	form, from := "form "+formID, "from "+source
	if len(s.sent[form]) >= perForm || (source != "" && len(s.sent[from]) >= perSource) {
		return false
	}
	s.sent[form] = append(s.sent[form], now)
	if source != "" {
		s.sent[from] = append(s.sent[from], now)
	}
	return true
}

func (s *Service) Forms(ctx context.Context, tenantID string) ([]dom.Form, error) {
	return s.repo.Forms(ctx, tenantID)
}

func (s *Service) PutForm(ctx context.Context, f *dom.Form) error {
	if err := f.Check(); err != nil {
		return err
	}
	return s.repo.PutForm(ctx, f)
}

func (s *Service) Report(ctx context.Context, tenantID, caseID string) (*dom.Report, error) {
	return s.repo.Get(ctx, tenantID, caseID)
}

// Contact shows how to reach the reporter. Who looked is written first.
func (s *Service) Contact(ctx context.Context, tenantID, caseID, actor string) (*dom.Contact, error) {
	r, err := s.repo.Get(ctx, tenantID, caseID)
	if err != nil {
		return nil, err
	}
	if s.vault == nil {
		return nil, dom.ErrUnavailable
	}
	if err := s.repo.RecordView(ctx, tenantID, caseID, actor); err != nil {
		return nil, err
	}
	who, err := s.vault.Read(ctx, tenantID, r.ContactToken, piivault.PurposeCustomerCare)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", dom.ErrUnavailable, err)
	}
	c := &dom.Contact{Name: who["legal_name"], Phone: who["phone"], Email: who["email"]}
	if r.LineToken != "" {
		line, err := s.vault.Read(ctx, tenantID, r.LineToken, piivault.PurposeCustomerCare)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", dom.ErrUnavailable, err)
		}
		c.Line = line["phone"]
	}
	return c, nil
}

func (s *Service) GiveDocuments(ctx context.Context, tenantID, caseID, actor string) error {
	if _, err := s.repo.Get(ctx, tenantID, caseID); err != nil {
		return err
	}
	return s.repo.GiveDocuments(ctx, tenantID, caseID, actor)
}
