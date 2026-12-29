// Package evidencetest is an in-memory Evidence Ledger for use-case tests.
package evidencetest

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	"zoikonex/partner-settlement/internal/usecase/evidence"
)

// Ledger records appends and the evidence ids stamped on rows.
type Ledger struct {
	mu      sync.Mutex
	Down    bool // every append fails
	Appends []*evidenceclient.AppendRequest
	Stamped map[string]string // aggregateType/aggregateID -> evidence_id
}

func New() *Ledger { return &Ledger{Stamped: map[string]string{}} }

// Recorder is a recorder writing to this ledger.
func (l *Ledger) Recorder() *evidence.Recorder { return evidence.NewRecorder(l, l) }

func (l *Ledger) Append(_ context.Context, req *evidenceclient.AppendRequest) (*evidenceclient.AppendResponse, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Down {
		return nil, errors.New("ledger down")
	}
	l.Appends = append(l.Appends, req)
	return &evidenceclient.AppendResponse{EvidenceID: fmt.Sprintf("ev-%d", len(l.Appends))}, nil
}

func (l *Ledger) Verify(context.Context, string) (*evidenceclient.VerifyResponse, error) {
	return nil, errors.New("not used")
}

func (l *Ledger) SetEvidenceID(_ context.Context, aggregateType, _, aggregateID, evidenceID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Stamped[aggregateType+"/"+aggregateID] = evidenceID
	return nil
}

// EventTypes lists the recorded actions in order.
func (l *Ledger) EventTypes() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, a := range l.Appends {
		p, _ := a.Payload.(map[string]any)
		s, _ := p["event_type"].(string)
		out = append(out, s)
	}
	return out
}
