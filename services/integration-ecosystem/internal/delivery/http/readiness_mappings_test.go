package http

import (
	"context"
	"errors"
	"testing"

	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
)

// readinessMappings answers the two reads the report makes; any other call
// panics on the nil embedded repository.
type readinessMappings struct {
	dommap.Repository
	defs    []dommap.Definition
	entries map[string][]dommap.Entry
	err     error
}

func (m readinessMappings) ListDefinitions(context.Context, string) ([]dommap.Definition, error) {
	return m.defs, nil
}

func (m readinessMappings) ListEntries(_ context.Context, id string, _ dommap.Kind) ([]dommap.Entry, error) {
	return m.entries[id], m.err
}

// Only a registered, active mapping resolves, so only its active entries count.
func TestRegisteredMappingCounts(t *testing.T) {
	repo := readinessMappings{
		defs: []dommap.Definition{
			{MappingID: "live", IsRegistered: true, IsActive: true},
			{MappingID: "draft", IsActive: true},
			{MappingID: "retired", IsRegistered: true},
		},
		entries: map[string][]dommap.Entry{
			"live": {
				{Kind: dommap.KindPlan, IsActive: true}, {Kind: dommap.KindPlan, IsActive: true},
				{Kind: dommap.KindPlan}, {Kind: dommap.KindBillingCode, IsActive: true},
			},
			"draft":   {{Kind: dommap.KindPlan, IsActive: true}},
			"retired": {{Kind: dommap.KindBillingCode, IsActive: true}},
		},
	}
	got, err := (&HTTPHandler{mappings: repo}).registeredMappingCounts(context.Background(), "c")
	if err != nil {
		t.Fatal(err)
	}
	if got[dommap.KindPlan] != 2 || got[dommap.KindBillingCode] != 1 {
		t.Errorf("counts = %v, want 2 plan and 1 billing", got)
	}

	// A failed read must not look like "none registered".
	repo.err = errors.New("database down")
	if _, err := (&HTTPHandler{mappings: repo}).registeredMappingCounts(context.Background(), "c"); err == nil {
		t.Error("a failed read was reported as counts")
	}
}
