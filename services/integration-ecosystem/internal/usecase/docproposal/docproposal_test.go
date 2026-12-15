package docproposal

import (
	"context"
	"errors"
	"testing"
	"time"

	domcap "zoikonex/integration-ecosystem/internal/domain/capability"
	dom "zoikonex/integration-ecosystem/internal/domain/docproposal"
	capabilityUC "zoikonex/integration-ecosystem/internal/usecase/capability"
)

// ─── Test doubles ────────────────────────────────────────────────────────────

type fakeRepo struct {
	proposal  *dom.Proposal
	applied   []string
	reviewer  string
	discarded bool
}

func (f *fakeRepo) Create(_ context.Context, p *dom.Proposal) error {
	p.ProposalID = "prop-1"
	for i := range p.Operations {
		p.Operations[i].ItemID = "item-" + p.Operations[i].OperationName
		p.Operations[i].ProposalID = p.ProposalID
	}
	f.proposal = p
	return nil
}

func (f *fakeRepo) GetByID(context.Context, string) (*dom.Proposal, error) { return f.proposal, nil }
func (f *fakeRepo) ListByConnector(context.Context, string) ([]dom.Proposal, error) {
	return nil, nil
}
func (f *fakeRepo) MarkApplied(_ context.Context, _, reviewer string, ids []string, _ time.Time) error {
	f.applied = ids
	f.reviewer = reviewer
	return nil
}
func (f *fakeRepo) MarkDiscarded(_ context.Context, _, reviewer string, _ time.Time) error {
	f.discarded = true
	f.reviewer = reviewer
	return nil
}

type fakeAnalyser struct {
	result *dom.AnalyseResult
	err    error
}

func (f *fakeAnalyser) Analyse(context.Context, dom.AnalyseInput) (*dom.AnalyseResult, error) {
	return f.result, f.err
}
func (f *fakeAnalyser) ModelID() string { return "test-model" }

type fakeCapability struct {
	registered []capabilityUC.RegisterRequest
	failOn     string
}

func (f *fakeCapability) Register(_ context.Context, req capabilityUC.RegisterRequest) (*domcap.Operation, error) {
	if req.OperationName == f.failOn {
		return nil, errors.New("an operation with this name is already registered")
	}
	f.registered = append(f.registered, req)
	return &domcap.Operation{OperationName: req.OperationName}, nil
}
func (f *fakeCapability) List(context.Context, string) ([]domcap.Operation, error) { return nil, nil }
func (f *fakeCapability) Get(context.Context, string) (*domcap.Operation, error)   { return nil, nil }
func (f *fakeCapability) Certify(context.Context, string, string, string, string) (*domcap.Operation, error) {
	return nil, nil
}
func (f *fakeCapability) SetCompletionDeadline(context.Context, string, *int, string) (*domcap.Operation, error) {
	return nil, nil
}
func (f *fakeCapability) Delete(context.Context, string) error { return nil }

type fakeConnectors struct{}

func (fakeConnectors) GetConnector(_ context.Context, id string) (*ConnectorRef, error) {
	return &ConnectorRef{ConnectorID: id, TenantID: "tenant-1", ProviderName: "acme", BaseURL: "https://api.acme.test"}, nil
}

func newUsecase(t *testing.T, result *dom.AnalyseResult) (*usecase, *fakeRepo, *fakeCapability) {
	t.Helper()
	repo := &fakeRepo{}
	cap := &fakeCapability{}
	u := &usecase{
		repo:       repo,
		analyser:   &fakeAnalyser{result: result},
		capability: cap,
		connectors: fakeConnectors{},
		now:        func() time.Time { return time.Now().UTC() },
	}
	return u, repo, cap
}

func op(name, method, path, effect string) dom.ProposedOperation {
	return dom.ProposedOperation{
		OperationName: name, HTTPMethod: method, PathTemplate: path,
		Effect: effect, Evidence: "GET " + path, Confidence: "HIGH",
	}
}

// ─── Analysis proposes, never registers ──────────────────────────────────────

// The whole design rests on this: analysing a document must not touch the
// capability matrix. If it did, pasting documentation would authorise live
// calls against a carrier, and the review step would be decoration.
func TestAnalyseRegistersNothing(t *testing.T) {
	u, repo, cap := newUsecase(t, &dom.AnalyseResult{
		Summary: "read the subscriber API",
		Operations: []dom.ProposedOperation{
			op("acme_subscriber_get", "GET", "/subscriber/{id}", dom.EffectRead),
			op("acme_subscriber_suspend", "POST", "/subscriber/{id}/suspend", dom.EffectReversible),
		},
	})

	p, err := u.Analyse(context.Background(), AnalyseRequest{ConnectorID: "conn-1", Document: "docs", SubmittedBy: "ops@example.com"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cap.registered) != 0 {
		t.Fatalf("analysis registered %d operations into the capability matrix", len(cap.registered))
	}
	if p.State != dom.StateDraft {
		t.Fatalf("state = %s, want DRAFT", p.State)
	}
	if len(repo.proposal.Operations) != 2 {
		t.Fatalf("stored %d operations, want 2", len(repo.proposal.Operations))
	}
}

// Retryability is derived from the effect class. A model must not be able to
// mark a mutating call retryable, because the platform retries automatically on
// that flag and a duplicate suspend or charge lands on a real subscriber.
func TestRetryabilityIsDerivedNotSupplied(t *testing.T) {
	u, repo, _ := newUsecase(t, &dom.AnalyseResult{
		Operations: []dom.ProposedOperation{
			// Both claim retryable; only the READ one may end up so.
			{OperationName: "acme_read", HTTPMethod: "GET", PathTemplate: "/x", Effect: dom.EffectRead, IsRetryable: true, Evidence: "e", Confidence: "HIGH"},
			{OperationName: "acme_charge", HTTPMethod: "POST", PathTemplate: "/charge", Effect: dom.EffectCommercial, IsRetryable: true, Evidence: "e", Confidence: "HIGH"},
		},
	})

	if _, err := u.Analyse(context.Background(), AnalyseRequest{ConnectorID: "c", Document: "d"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for _, o := range repo.proposal.Operations {
		want := o.Effect == dom.EffectRead
		if o.IsRetryable != want {
			t.Errorf("%s: retryable = %v, want %v (effect %s)", o.OperationName, o.IsRetryable, want, o.Effect)
		}
	}
}

// A malformed operation is dropped rather than shown: a reviewer cannot
// meaningfully approve an entry with no method or a path that is not a path,
// and showing one invites approving it anyway.
func TestMalformedOperationsAreDropped(t *testing.T) {
	u, repo, _ := newUsecase(t, &dom.AnalyseResult{
		Operations: []dom.ProposedOperation{
			op("acme_ok", "GET", "/fine", dom.EffectRead),
			op("acme_no_slash", "GET", "relative/path", dom.EffectRead),
			op("acme_bad_method", "TRACE", "/x", dom.EffectRead),
			op("acme_bad_effect", "GET", "/y", "WHATEVER"),
			op("", "GET", "/z", dom.EffectRead),
		},
	})

	if _, err := u.Analyse(context.Background(), AnalyseRequest{ConnectorID: "c", Document: "d"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repo.proposal.Operations) != 1 {
		t.Fatalf("kept %d operations, want only the well-formed one", len(repo.proposal.Operations))
	}
	if repo.proposal.Operations[0].OperationName != "acme_ok" {
		t.Fatalf("kept %q", repo.proposal.Operations[0].OperationName)
	}
}

func TestAnalyseRefusesEmptyOrOversizeDocuments(t *testing.T) {
	u, _, _ := newUsecase(t, &dom.AnalyseResult{})

	if _, err := u.Analyse(context.Background(), AnalyseRequest{ConnectorID: "c", Document: "   "}); !errors.Is(err, dom.ErrDocumentEmpty) {
		t.Fatalf("error = %v, want ErrDocumentEmpty", err)
	}

	huge := make([]byte, dom.MaxDocumentBytes+1)
	for i := range huge {
		huge[i] = 'x'
	}
	if _, err := u.Analyse(context.Background(), AnalyseRequest{ConnectorID: "c", Document: string(huge)}); !errors.Is(err, dom.ErrDocumentTooLarge) {
		t.Fatalf("error = %v, want ErrDocumentTooLarge", err)
	}
}

// With no model configured the feature is unavailable, not silently degraded.
func TestAnalyseWithoutAnalyserIsDisabled(t *testing.T) {
	u, _, _ := newUsecase(t, nil)
	u.analyser = nil
	if _, err := u.Analyse(context.Background(), AnalyseRequest{ConnectorID: "c", Document: "d"}); !errors.Is(err, dom.ErrAnalyserDisabled) {
		t.Fatalf("error = %v, want ErrAnalyserDisabled", err)
	}
}

// ─── Apply registers only what was selected ──────────────────────────────────

func analysed(t *testing.T) (*usecase, *fakeRepo, *fakeCapability) {
	t.Helper()
	u, repo, cap := newUsecase(t, &dom.AnalyseResult{
		Operations: []dom.ProposedOperation{
			op("acme_a", "GET", "/a", dom.EffectRead),
			op("acme_b", "POST", "/b", dom.EffectReversible),
			op("acme_c", "POST", "/c", dom.EffectCommercial),
		},
	})
	if _, err := u.Analyse(context.Background(), AnalyseRequest{ConnectorID: "c", Document: "d"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return u, repo, cap
}

// The reviewer's selection is the authority. An operation nobody chose must
// never reach the allowlist.
func TestApplyRegistersOnlySelectedOperations(t *testing.T) {
	u, repo, cap := analysed(t)

	res, err := u.Apply(context.Background(), "prop-1", []string{"item-acme_a"}, "reviewer@example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cap.registered) != 1 || cap.registered[0].OperationName != "acme_a" {
		t.Fatalf("registered %+v, want only acme_a", cap.registered)
	}
	if len(res.Registered) != 1 {
		t.Fatalf("result reported %d registered, want 1", len(res.Registered))
	}
	if len(repo.applied) != 1 || repo.reviewer != "reviewer@example.com" {
		t.Fatalf("recorded applied=%v reviewer=%q", repo.applied, repo.reviewer)
	}
}

// Applying with an empty selection is a caller mistake, not an "apply all".
func TestApplyRefusesEmptySelection(t *testing.T) {
	u, _, _ := analysed(t)
	if _, err := u.Apply(context.Background(), "prop-1", nil, "reviewer"); !errors.Is(err, dom.ErrNothingSelected) {
		t.Fatalf("error = %v, want ErrNothingSelected", err)
	}
}

// An id from somewhere else must not be registered against this connector.
func TestApplyRefusesForeignOperationIDs(t *testing.T) {
	u, _, cap := analysed(t)
	if _, err := u.Apply(context.Background(), "prop-1", []string{"item-acme_a", "item-from-another-proposal"}, "reviewer"); !errors.Is(err, dom.ErrUnknownOperations) {
		t.Fatalf("error = %v, want ErrUnknownOperations", err)
	}
	if len(cap.registered) != 0 {
		t.Fatal("operations were registered despite an invalid selection")
	}
}

// Registration carries the derived retryability, not anything the analyser said.
func TestApplyPassesDerivedRetryability(t *testing.T) {
	u, _, cap := analysed(t)

	if _, err := u.Apply(context.Background(), "prop-1",
		[]string{"item-acme_a", "item-acme_b", "item-acme_c"}, "reviewer"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, req := range cap.registered {
		want := req.OperationName == "acme_a" // the only READ
		if req.IsRetryable != want {
			t.Errorf("%s registered with retryable=%v, want %v", req.OperationName, req.IsRetryable, want)
		}
	}
}

// One rejected operation must not discard the reviewer's other decisions.
func TestApplyContinuesPastOneFailure(t *testing.T) {
	u, _, cap := analysed(t)
	cap.failOn = "acme_b"

	res, err := u.Apply(context.Background(), "prop-1",
		[]string{"item-acme_a", "item-acme_b", "item-acme_c"}, "reviewer")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Registered) != 2 {
		t.Fatalf("registered %v, want the two that succeeded", res.Registered)
	}
	if _, ok := res.Failed["acme_b"]; !ok {
		t.Fatal("the failure was not reported back to the reviewer")
	}
}

// A proposal is decided once.
func TestApplyRefusesAnAlreadyReviewedProposal(t *testing.T) {
	u, repo, _ := analysed(t)
	repo.proposal.State = dom.StateApplied

	if _, err := u.Apply(context.Background(), "prop-1", []string{"item-acme_a"}, "reviewer"); !errors.Is(err, dom.ErrNotReviewable) {
		t.Fatalf("error = %v, want ErrNotReviewable", err)
	}
}

func TestDiscardClosesTheProposal(t *testing.T) {
	u, repo, cap := analysed(t)

	if err := u.Discard(context.Background(), "prop-1", "reviewer@example.com"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !repo.discarded {
		t.Fatal("the proposal was not discarded")
	}
	if len(cap.registered) != 0 {
		t.Fatal("discarding registered operations")
	}
}

// ─── Effect vocabulary ───────────────────────────────────────────────────────

// Only READ is retryable, and an effect the analyser invented is never
// retryable — the safe direction when a classification is unrecognised.
func TestRetryableForClosedVocabulary(t *testing.T) {
	for effect, want := range map[string]bool{
		dom.EffectRead:         true,
		dom.EffectReversible:   false,
		dom.EffectIrreversible: false,
		dom.EffectCommercial:   false,
		dom.EffectNotify:       false,
		dom.EffectConfig:       false,
		dom.EffectBatchSubmit:  false,
		"SOMETHING_INVENTED":   false,
		"":                     false,
	} {
		if got := dom.RetryableFor(effect); got != want {
			t.Errorf("RetryableFor(%q) = %v, want %v", effect, got, want)
		}
	}
}
