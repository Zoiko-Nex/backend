package postgres

// D1 (#71 security review): documentation proposals are tenant-owned. Another
// tenant cannot read, list, apply or discard them by id. Synthetic tenants.

import (
	"context"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/docproposal"
)

func TestTenantIsolationDocumentationProposals(t *testing.T) {
	pool, a, b := twoTenants(t)
	repo := NewDocProposalRepository(pool)
	ids := map[string]*docproposal.Proposal{}
	for _, own := range []isoTenant{a, b} {
		p := &docproposal.Proposal{
			ConnectorID: own.nexus, TenantID: own.id, DocumentDigest: "sha256:synthetic", DocumentBytes: 10,
			Model: "synthetic-model", AnalysedAt: time.Now().UTC(), Summary: "synthetic " + own.id,
			State: docproposal.StateDraft, CreatedBy: "maker",
			Operations: []docproposal.ProposedOperation{{
				OperationName: "get_subscriber", HTTPMethod: "GET", PathTemplate: "/v1/subscribers/{id}",
				Effect: docproposal.EffectRead, IsRetryable: true,
			}},
		}
		if err := repo.Create(own.ctx, p); err != nil {
			t.Fatalf("create proposal: %v", err)
		}
		ids[own.id] = p
	}
	t.Cleanup(func() {
		for _, p := range ids {
			_, _ = pool.Exec(context.Background(), `DELETE FROM integration.doc_proposals WHERE proposal_id = $1`, p.ProposalID)
		}
	})
	victim := ids[b.id]

	if got, err := repo.GetByID(a.ctx, victim.ProposalID); err != nil || got != nil {
		t.Fatalf("tenant A read tenant B's proposal: %+v, %v", got, err)
	}
	if list, err := repo.ListByConnector(a.ctx, b.nexus); err != nil || len(list) != 0 {
		t.Fatalf("tenant A listed %d of tenant B's proposals (%v)", len(list), err)
	}
	at := time.Now().UTC()
	_ = repo.MarkApplied(a.ctx, victim.ProposalID, "intruder", []string{victim.Operations[0].ItemID}, at)
	_ = repo.MarkDiscarded(a.ctx, victim.ProposalID, "intruder", at)

	got, err := repo.GetByID(b.ctx, victim.ProposalID)
	if err != nil || got == nil {
		t.Fatalf("tenant B's proposal: %+v, %v", got, err)
	}
	if got.State != docproposal.StateDraft || got.ReviewedBy != "" || got.AppliedCount != 0 ||
		len(got.Operations) != 1 || got.Operations[0].Applied || got.Operations[0].Selected {
		t.Fatalf("tenant A changed tenant B's proposal: state=%s reviewed_by=%q applied=%d ops=%+v",
			got.State, got.ReviewedBy, got.AppliedCount, got.Operations)
	}

	// Positive controls: each tenant sees and closes its own.
	if list, err := repo.ListByConnector(b.ctx, b.nexus); err != nil || len(list) != 1 {
		t.Fatalf("tenant B lists %d of its own proposals (%v)", len(list), err)
	}
	own := ids[a.id]
	if err := repo.MarkApplied(a.ctx, own.ProposalID, "reviewer", []string{own.Operations[0].ItemID}, at); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.GetByID(a.ctx, own.ProposalID); err != nil || got == nil || got.State != docproposal.StateApplied ||
		got.AppliedCount != 1 || !got.Operations[0].Applied {
		t.Fatalf("tenant A's own proposal after apply: %+v, %v", got, err)
	}
}
