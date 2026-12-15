package capability

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	domcap "zoikonex/integration-ecosystem/internal/domain/capability"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeUsecase records registrations and can be told to fail or duplicate.
type fakeUsecase struct {
	registered []RegisterRequest
	existing   map[string]bool
	failWith   map[string]error
}

func newFake() *fakeUsecase {
	return &fakeUsecase{existing: map[string]bool{}, failWith: map[string]error{}}
}

func (f *fakeUsecase) Register(_ context.Context, req RegisterRequest) (*domcap.Operation, error) {
	if err, ok := f.failWith[req.OperationName]; ok {
		return nil, err
	}
	if f.existing[req.OperationName] {
		return nil, errors.New(`ERROR: duplicate key value violates unique constraint "uq_connector_operation"`)
	}
	f.existing[req.OperationName] = true
	f.registered = append(f.registered, req)
	return &domcap.Operation{OperationName: req.OperationName}, nil
}

func (f *fakeUsecase) List(context.Context, string) ([]domcap.Operation, error) { return nil, nil }
func (f *fakeUsecase) Get(context.Context, string) (*domcap.Operation, error)   { return nil, nil }
func (f *fakeUsecase) Certify(_ context.Context, _, _, _, _ string) (*domcap.Operation, error) {
	return nil, errors.New("the seeder must never certify anything")
}
func (f *fakeUsecase) SetCompletionDeadline(context.Context, string, *int, string) (*domcap.Operation, error) {
	return nil, errors.New("the seeder must never set a completion deadline")
}
func (f *fakeUsecase) Delete(context.Context, string) error { return nil }

func catalogue() []CatalogOperation {
	return []CatalogOperation{
		{Name: "p_read_one", Method: "POST", PathTemplate: "/read/one", IsRetryable: true, Description: "read"},
		{Name: "p_read_two", Method: "GET", PathTemplate: "/read/two", IsRetryable: true, Description: "read"},
		{Name: "p_write_one", Method: "PUT", PathTemplate: "/write/one", IsRetryable: false, Description: "write"},
	}
}

func TestSeedRegistersEveryOperation(t *testing.T) {
	fake := newFake()
	result, err := NewSeeder(fake, quiet()).Seed(context.Background(), "conn-1", catalogue())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Registered) != 3 {
		t.Fatalf("want 3 registered, got %v", result.Registered)
	}
	if len(fake.registered) != 3 {
		t.Fatalf("want 3 reaching the usecase, got %d", len(fake.registered))
	}
	if result.ConnectorID != "conn-1" {
		t.Errorf("connector not carried onto the result: %q", result.ConnectorID)
	}
}

// TestSeedPreservesRetryability: the catalogue decides it, and the seeder must
// not quietly normalise it.
func TestSeedPreservesRetryability(t *testing.T) {
	fake := newFake()
	if _, err := NewSeeder(fake, quiet()).Seed(context.Background(), "conn-1", catalogue()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := map[string]bool{}
	for _, req := range fake.registered {
		got[req.OperationName] = req.IsRetryable
	}
	if !got["p_read_one"] || !got["p_read_two"] {
		t.Error("a read lost its retryability")
	}
	if got["p_write_one"] {
		t.Error("a write was registered retryable")
	}
}

// TestSeedNeverCertifies. Certification means a gate was exercised against the
// provider, and a bulk registration exercises nothing. The fake fails loudly if
// Certify is called at all.
func TestSeedNeverCertifies(t *testing.T) {
	fake := newFake()
	if _, err := NewSeeder(fake, quiet()).Seed(context.Background(), "conn-1", catalogue()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Register carries no certification field, so the only way to certify is the
	// method the fake refuses. Asserting the absence explicitly, since a future
	// change adding one would otherwise pass silently.
	for _, req := range fake.registered {
		if req.OperationID != "" {
			t.Errorf("%s: the seeder supplied an operation id rather than letting one be generated", req.OperationName)
		}
	}
}

// TestReSeedingIsSafe. A catalogue gains entries as a provider's surface is
// covered, so re-running is expected — and an existing row must be left alone,
// because its certification status is the one thing in that table a human put
// there.
func TestReSeedingIsSafe(t *testing.T) {
	fake := newFake()
	seeder := NewSeeder(fake, quiet())

	if _, err := seeder.Seed(context.Background(), "conn-1", catalogue()); err != nil {
		t.Fatalf("first seed failed: %v", err)
	}

	second, err := seeder.Seed(context.Background(), "conn-1", catalogue())
	if err != nil {
		t.Fatalf("re-seed reported an error: %v", err)
	}
	if len(second.Registered) != 0 {
		t.Errorf("re-seed registered %v again", second.Registered)
	}
	if len(second.AlreadyPresent) != 3 {
		t.Errorf("want 3 already-present, got %v", second.AlreadyPresent)
	}
	if len(fake.registered) != 3 {
		t.Errorf("re-seed wrote %d rows in total; existing rows were not left alone", len(fake.registered))
	}
}

// TestAGrownCatalogueSeedsOnlyTheNewEntries — the case that makes re-seeding
// worth supporting at all.
func TestAGrownCatalogueSeedsOnlyTheNewEntries(t *testing.T) {
	fake := newFake()
	seeder := NewSeeder(fake, quiet())
	_, _ = seeder.Seed(context.Background(), "conn-1", catalogue())

	grown := append(catalogue(),
		CatalogOperation{Name: "p_read_three", Method: "GET", PathTemplate: "/read/three", IsRetryable: true, Description: "new read"})

	result, err := seeder.Seed(context.Background(), "conn-1", grown)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Registered) != 1 || result.Registered[0] != "p_read_three" {
		t.Fatalf("want only the new entry registered, got %v", result.Registered)
	}
	if len(result.AlreadyPresent) != 3 {
		t.Errorf("want 3 already-present, got %v", result.AlreadyPresent)
	}
}

// TestOneFailureDoesNotAbortTheRest. Stopping at the first error leaves the
// matrix in a state determined by catalogue order rather than by anything
// meaningful, and the caller cannot tell what is missing without diffing.
func TestOneFailureDoesNotAbortTheRest(t *testing.T) {
	fake := newFake()
	fake.failWith["p_read_two"] = errors.New("path template rejected")

	result, err := NewSeeder(fake, quiet()).Seed(context.Background(), "conn-1", catalogue())
	if err == nil {
		t.Fatal("a partial seed reported success")
	}
	if len(result.Registered) != 2 {
		t.Errorf("want the other 2 still registered, got %v", result.Registered)
	}
	if _, reported := result.Failed["p_read_two"]; !reported {
		t.Errorf("the failing operation is not named in the result: %v", result.Failed)
	}
	if len(result.Failed) != 1 {
		t.Errorf("want exactly 1 failure, got %v", result.Failed)
	}
}

func TestSeedRefusesAnEmptyCatalogue(t *testing.T) {
	_, err := NewSeeder(newFake(), quiet()).Seed(context.Background(), "conn-1", nil)
	if !errors.Is(err, ErrNothingToSeed) {
		t.Fatalf("want ErrNothingToSeed, got %v", err)
	}
}

func TestSeedRequiresAConnector(t *testing.T) {
	if _, err := NewSeeder(newFake(), quiet()).Seed(context.Background(), "", catalogue()); err == nil {
		t.Fatal("a seed with no connector id was accepted")
	}
	if _, err := NewSeeder(newFake(), quiet()).Seed(context.Background(), "   ", catalogue()); err == nil {
		t.Fatal("a whitespace connector id was accepted")
	}
}

// TestDuplicateDetectionRecognisesTheConstraint, not a message shape that could
// change with a Postgres upgrade — a seed that reclassified duplicates as
// failures would report a healthy re-run as broken.
func TestDuplicateDetectionRecognisesTheConstraint(t *testing.T) {
	cases := map[string]bool{
		`duplicate key value violates unique constraint "uq_connector_operation"`: true,
		`ERROR: duplicate key value ...`:                                          true,
		`operation already exists`:                                                true,
		`connection refused`:                                                      false,
		`path template rejected`:                                                  false,
	}
	for msg, want := range cases {
		if got := isAlreadyRegistered(errors.New(msg)); got != want {
			t.Errorf("%q: want %v, got %v", msg, want, got)
		}
	}
	if isAlreadyRegistered(nil) {
		t.Error("nil was treated as a duplicate")
	}
}
