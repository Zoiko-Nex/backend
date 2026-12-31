// Package brandsetup proposes, approves and shows the setup of a brand.
package brandsetup

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"zoikonex/identity-tenancy/internal/domain/audit"
	dom "zoikonex/identity-tenancy/internal/domain/brandsetup"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

type AuditLog interface {
	CreateAuditTrail(ctx context.Context, id, tenantID, eventType, actorID, actorType, ip, ua, payload string) (*audit.AuditTrail, error)
}

// Who is acting. A super admin of the platform approves alone.
type Who struct {
	TenantID   string
	Actor      string
	SuperAdmin bool
}

type Usecase struct {
	repo   dom.Repository
	outbox audit.OutboxRepository
	audit  AuditLog
	tx     postgres.TxManager
}

func New(repo dom.Repository, outbox audit.OutboxRepository, log AuditLog, tx postgres.TxManager) *Usecase {
	return &Usecase{repo: repo, outbox: outbox, audit: log, tx: tx}
}

// View is a brand's setup. Missing is about what is in force.
type View struct {
	InForce  *dom.Setup  `json:"in_force"`
	Proposed *dom.Setup  `json:"proposed"`
	Earlier  []dom.Setup `json:"earlier"`
	Missing  []string    `json:"missing"`
	Rule     dom.Rule    `json:"rule"`
	Selling  Selling     `json:"selling"`
}

// Selling is the brand's choice and what is not ready today, chosen or not.
type Selling struct {
	dom.SellingRule
	NotReady []string `json:"not_ready"`
}

func (u *Usecase) View(ctx context.Context, tenantID, brandID string) (*View, error) {
	v := &View{Earlier: []dom.Setup{}}
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.Lock(ctx, tenantID, brandID); err != nil {
			return err
		}
		list, err := u.repo.List(ctx, tenantID, brandID)
		if err != nil {
			return err
		}
		for i := range list {
			switch list[i].Status {
			case dom.Approved:
				v.InForce = &list[i]
			case dom.Proposed:
				v.Proposed = &list[i]
			default:
				v.Earlier = append(v.Earlier, list[i])
			}
		}
		v.Selling.NotReady = dom.NotReady(onceApproved(list), time.Now())
		if v.Selling.SellingRule, err = u.repo.SellingRule(ctx, tenantID, brandID); err != nil {
			return err
		}
		v.Rule, err = u.repo.Rule(ctx, tenantID)
		return err
	})
	if err != nil {
		return nil, err
	}
	now := dom.Content{}
	if v.InForce != nil {
		now = v.InForce.Content
	}
	v.Missing = now.Missing()
	return v, nil
}

// Terms is what a customer of the brand can agree to today.
func (u *Usecase) Terms(ctx context.Context, tenantID, brandID string) (dom.Terms, error) {
	list, err := u.repo.List(ctx, tenantID, brandID)
	if err != nil {
		return dom.Terms{}, err
	}
	return dom.TermsOn(onceApproved(list), time.Now()), nil
}

// CanSell says whether the brand may make a new sale now.
func (u *Usecase) CanSell(ctx context.Context, tenantID, brandID string) (bool, error) {
	rule, err := u.repo.SellingRule(ctx, tenantID, brandID)
	if err != nil || !rule.SetupRequired {
		return err == nil, err
	}
	list, err := u.repo.List(ctx, tenantID, brandID)
	if err != nil {
		return false, err
	}
	return len(dom.NotReady(onceApproved(list), time.Now())) == 0, nil
}

func (u *Usecase) SetSelling(ctx context.Context, who Who, brandID string, setupRequired bool, reason string) error {
	if reason = strings.TrimSpace(reason); reason == "" {
		return dom.Invalid("a reason is needed")
	}
	return u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.Lock(ctx, who.TenantID, brandID); err != nil {
			return err
		}
		if err := u.repo.PutSellingRule(ctx, who.TenantID, brandID, dom.SellingRule{SetupRequired: setupRequired, Reason: reason, UpdatedBy: who.Actor}); err != nil {
			return err
		}
		body, err := json.Marshal(map[string]any{"tenant_id": who.TenantID, "brand_id": brandID, "setup_required": setupRequired, "reason": reason, "actor_id": who.Actor})
		if err != nil {
			return err
		}
		if err := u.outbox.Create(ctx, &audit.Outbox{AggregateType: "Brand", AggregateID: brandID, EventType: "identity.brand_selling_rule.changed.v1", PayloadJSON: string(body), Status: "PENDING"}); err != nil {
			return err
		}
		_, err = u.audit.CreateAuditTrail(ctx, uuid.NewString(), who.TenantID, "BRAND_SELLING_RULE_CHANGED", who.Actor, "User", "", "", string(body))
		return err
	})
}

func onceApproved(list []dom.Setup) []dom.Setup {
	return slices.DeleteFunc(slices.Clone(list), func(s dom.Setup) bool { return s.Status != dom.Approved && s.Status != dom.Replaced })
}

func (u *Usecase) Propose(ctx context.Context, who Who, brandID string, c dom.Content, reason string) (*dom.Setup, error) {
	if err := c.Check(); err != nil {
		return nil, err
	}
	if reason = strings.TrimSpace(reason); reason == "" {
		return nil, dom.Invalid("a reason is needed")
	}
	s := &dom.Setup{ID: uuid.NewString(), TenantID: who.TenantID, BrandID: brandID, Version: 1, Status: dom.Proposed,
		Content: c, Reason: reason, ProposedBy: who.Actor, ProposedAt: time.Now().UTC()}
	return s, u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.Lock(ctx, who.TenantID, brandID); err != nil {
			return err
		}
		list, err := u.repo.List(ctx, who.TenantID, brandID)
		if err != nil {
			return err
		}
		for _, old := range list {
			if old.Status == dom.Proposed {
				return dom.ErrOpenProposal
			}
			s.Version = max(s.Version, old.Version+1)
		}
		if err := u.repo.Create(ctx, s); err != nil {
			return err
		}
		return u.record(ctx, who, "identity.brand_setup.proposed.v1", "BRAND_SETUP_PROPOSED", s)
	})
}

func (u *Usecase) Decide(ctx context.Context, who Who, brandID, setupID string, approve bool, note string) (*dom.Setup, error) {
	if note = strings.TrimSpace(note); !approve && note == "" {
		return nil, dom.Invalid("say why it is rejected")
	}
	var s *dom.Setup
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.Lock(ctx, who.TenantID, brandID); err != nil {
			return err
		}
		list, err := u.repo.List(ctx, who.TenantID, brandID)
		if err != nil {
			return err
		}
		var old *dom.Setup
		for i := range list {
			if list[i].ID == setupID {
				s = &list[i]
			}
			if list[i].Status == dom.Approved {
				old = &list[i]
			}
		}
		if s == nil {
			return dom.ErrNotFound
		}
		if s.Status != dom.Proposed {
			return dom.ErrDecided
		}
		now := time.Now().UTC()
		s.Status, s.DecidedBy, s.DecidedAt, s.DecisionNote = dom.Rejected, who.Actor, &now, note
		if !approve {
			if err := u.repo.Decide(ctx, s); err != nil {
				return err
			}
			return u.record(ctx, who, "identity.brand_setup.rejected.v1", "BRAND_SETUP_REJECTED", s)
		}
		rule, err := u.repo.Rule(ctx, who.TenantID)
		if err != nil {
			return err
		}
		if rule.SecondPerson && !who.SuperAdmin && who.Actor == s.ProposedBy {
			return dom.ErrSecondPerson
		}
		if old != nil {
			old.Status = dom.Replaced
			if err := u.repo.Decide(ctx, old); err != nil {
				return err
			}
		}
		s.Status = dom.Approved
		if err := u.repo.Decide(ctx, s); err != nil {
			return err
		}
		return u.record(ctx, who, "identity.brand_setup.approved.v1", "BRAND_SETUP_APPROVED", s)
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (u *Usecase) SetRule(ctx context.Context, who Who, secondPerson bool, reason string) error {
	if reason = strings.TrimSpace(reason); reason == "" {
		return dom.Invalid("a reason is needed")
	}
	return u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := u.repo.PutRule(ctx, who.TenantID, dom.Rule{SecondPerson: secondPerson, Reason: reason, UpdatedBy: who.Actor}); err != nil {
			return err
		}
		body, err := json.Marshal(map[string]any{"second_person_required": secondPerson, "reason": reason})
		if err != nil {
			return err
		}
		_, err = u.audit.CreateAuditTrail(ctx, uuid.NewString(), who.TenantID, "BRAND_SETUP_RULE_CHANGED", who.Actor, "User", "", "", string(body))
		return err
	})
}

// record writes the event and the audit entry in the caller's transaction.
func (u *Usecase) record(ctx context.Context, who Who, event, entry string, s *dom.Setup) error {
	body, err := json.Marshal(map[string]any{"setup_id": s.ID, "tenant_id": s.TenantID, "brand_id": s.BrandID, "version": s.Version,
		"content": s.Content, "reason": s.Reason, "note": s.DecisionNote, "proposed_by": s.ProposedBy, "actor_id": who.Actor})
	if err != nil {
		return err
	}
	if err := u.outbox.Create(ctx, &audit.Outbox{AggregateType: "BrandSetup", AggregateID: s.ID, EventType: event, PayloadJSON: string(body), Status: "PENDING"}); err != nil {
		return err
	}
	_, err = u.audit.CreateAuditTrail(ctx, uuid.NewString(), who.TenantID, entry, who.Actor, "User", "", "", string(body))
	return err
}
