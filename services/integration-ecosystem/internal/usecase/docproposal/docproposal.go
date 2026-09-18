// Package docproposal sequences AI-assisted documentation analysis and the
// human review that follows it.
//
// Two rules hold the whole thing together, and both are enforced here rather
// than left to the UI:
//
//	Nothing is registered that a reviewer did not name. Apply takes an explicit
//	list of item ids; there is no "apply all" parameter, because the difference
//	between reviewing fifty operations and clicking one button should be visible
//	in the API, not just in the interface.
//
//	Nothing arrives certified. Applied operations enter the capability matrix
//	UNCERTIFIED, exactly like an adapter-seeded one. A model reading a document
//	is not a gate exercised against the provider, and certification means only
//	that.
package docproposal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	dom "zoikonex/integration-ecosystem/internal/domain/docproposal"
	capabilityUC "zoikonex/integration-ecosystem/internal/usecase/capability"
)

// Connectors is the slice of the connector usecase this package needs.
type Connectors interface {
	GetConnector(ctx context.Context, id string) (*ConnectorRef, error)
}

// ConnectorRef is the minimum this package needs to know about a connector.
type ConnectorRef struct {
	ConnectorID  string
	TenantID     string
	ProviderName string
	BaseURL      string
}

type Usecase interface {
	Analyse(ctx context.Context, in AnalyseRequest) (*dom.Proposal, error)
	Get(ctx context.Context, proposalID string) (*dom.Proposal, error)
	List(ctx context.Context, connectorID string) ([]dom.Proposal, error)
	Apply(ctx context.Context, proposalID string, itemIDs []string, reviewer string) (*ApplyResult, error)
	Discard(ctx context.Context, proposalID, reviewer string) error
}

type AnalyseRequest struct {
	ConnectorID string
	Document    string
	SubmittedBy string
}

// ApplyResult reports what landed and what did not. Failures are per-operation
// and non-fatal: one rejected operation (a duplicate name, say) should not
// discard the reviewer's other nineteen decisions.
type ApplyResult struct {
	Registered []string          `json:"registered"`
	Failed     map[string]string `json:"failed,omitempty"`
}

type usecase struct {
	repo       dom.Repository
	analyser   dom.Analyser
	capability capabilityUC.Usecase
	connectors Connectors
	now        func() time.Time
}

func NewUsecase(repo dom.Repository, analyser dom.Analyser, capability capabilityUC.Usecase, connectors Connectors) Usecase {
	return &usecase{
		repo:       repo,
		analyser:   analyser,
		capability: capability,
		connectors: connectors,
		now:        func() time.Time { return time.Now().UTC() },
	}
}

func (u *usecase) Analyse(ctx context.Context, in AnalyseRequest) (*dom.Proposal, error) {
	if u.analyser == nil {
		return nil, dom.ErrAnalyserDisabled
	}
	doc := strings.TrimSpace(in.Document)
	if doc == "" {
		return nil, dom.ErrDocumentEmpty
	}
	if len(doc) > dom.MaxDocumentBytes {
		return nil, dom.ErrDocumentTooLarge
	}

	conn, err := u.connectors.GetConnector(ctx, in.ConnectorID)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, capabilityUC.ErrConnectorNotFound
	}

	result, err := u.analyser.Analyse(ctx, dom.AnalyseInput{
		ProviderName: conn.ProviderName,
		BaseURL:      conn.BaseURL,
		Document:     doc,
	})
	if err != nil {
		return nil, err
	}

	digest := sha256.Sum256([]byte(doc))
	p := &dom.Proposal{
		ConnectorID:    conn.ConnectorID,
		TenantID:       conn.TenantID,
		DocumentDigest: hex.EncodeToString(digest[:]),
		DocumentBytes:  len(doc),
		Model:          u.analyser.ModelID(),
		AnalysedAt:     u.now(),
		DetectedAuth:   result.DetectedAuth,
		DetectedBase:   result.DetectedBaseURL,
		Summary:        result.Summary,
		State:          dom.StateDraft,
		CreatedBy:      in.SubmittedBy,
	}

	// A structurally invalid operation is dropped rather than shown. A reviewer
	// cannot meaningfully approve an entry with no method or a path that does
	// not start with "/", and presenting one invites approving it anyway.
	for i := range result.Operations {
		op := result.Operations[i]
		if err := op.Validate(); err != nil {
			continue
		}
		// Recomputed here rather than trusted from the adapter layer, so the
		// derivation holds no matter which analyser produced the reading.
		op.IsRetryable = dom.RetryableFor(op.Effect)
		p.Operations = append(p.Operations, op)
	}

	if err := u.repo.Create(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

func (u *usecase) Get(ctx context.Context, proposalID string) (*dom.Proposal, error) {
	p, err := u.repo.GetByID(ctx, proposalID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, dom.ErrProposalNotFound
	}
	return p, nil
}

func (u *usecase) List(ctx context.Context, connectorID string) ([]dom.Proposal, error) {
	return u.repo.ListByConnector(ctx, connectorID)
}

// Apply registers the operations a reviewer selected, and only those.
func (u *usecase) Apply(ctx context.Context, proposalID string, itemIDs []string, reviewer string) (*ApplyResult, error) {
	p, err := u.Get(ctx, proposalID)
	if err != nil {
		return nil, err
	}
	if err := p.CanReview(); err != nil {
		return nil, err
	}
	if len(itemIDs) == 0 {
		return nil, dom.ErrNothingSelected
	}

	// Every named id must belong to this proposal. Without this, a caller could
	// name an id from another tenant's proposal and have it registered against
	// this connector.
	byID := make(map[string]*dom.ProposedOperation, len(p.Operations))
	for i := range p.Operations {
		byID[p.Operations[i].ItemID] = &p.Operations[i]
	}
	for _, id := range itemIDs {
		if _, ok := byID[id]; !ok {
			return nil, dom.ErrUnknownOperations
		}
	}

	out := &ApplyResult{Failed: map[string]string{}}
	var applied []string

	for _, id := range itemIDs {
		op := byID[id]
		_, err := u.capability.Register(ctx, capabilityUC.RegisterRequest{
			ConnectorID:   p.ConnectorID,
			TenantID:      p.TenantID,
			OperationName: op.OperationName,
			HTTPMethod:    op.HTTPMethod,
			PathTemplate:  op.PathTemplate,
			// Derived from the effect class the reviewer saw, never from a
			// field the model could set directly.
			IsRetryable: dom.RetryableFor(op.Effect),
			Description: describe(op),
		})
		if err != nil {
			// Recorded and skipped. A duplicate operation name is the common
			// case and is not a reason to abandon the rest of the review.
			out.Failed[op.OperationName] = err.Error()
			continue
		}
		applied = append(applied, id)
		out.Registered = append(out.Registered, op.OperationName)
	}

	if err := u.repo.MarkApplied(ctx, proposalID, reviewer, applied, u.now()); err != nil {
		return nil, err
	}
	return out, nil
}

func (u *usecase) Discard(ctx context.Context, proposalID, reviewer string) error {
	p, err := u.Get(ctx, proposalID)
	if err != nil {
		return err
	}
	if err := p.CanReview(); err != nil {
		return err
	}
	return u.repo.MarkDiscarded(ctx, proposalID, reviewer, u.now())
}

// describe carries the effect class and the AI provenance into the capability
// matrix entry's description, so an operator reading the matrix later can tell
// where the row came from without joining back to the proposal.
func describe(op *dom.ProposedOperation) string {
	var b strings.Builder
	if op.Description != "" {
		b.WriteString(op.Description)
		b.WriteString(" ")
	}
	b.WriteString(fmt.Sprintf("[effect=%s; proposed from provider documentation, confirmed by review]", op.Effect))
	return b.String()
}
