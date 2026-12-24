package evidenceclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrUnavailable means the action's evidence could not be written: no ledger
// is configured, the ledger refused or did not answer, or it returned no
// evidence_id. The caller must not complete the action (ZN-ADR-012).
var ErrUnavailable = errors.New("evidence ledger unavailable")

// noOpEvidenceID is what NoOpClient returns. It is not evidence.
const noOpEvidenceID = "00000000-0000-0000-0000-000000000000"

// Record appends one fact to the ledger and returns its evidence_id, for the
// caller to store on the row and put on the event, in the same transaction.
//
// When req.EventID is empty it is derived from the producer, aggregate and
// payload, so a retry of the same fact returns the existing record instead of
// adding a second one (for example when the caller's transaction rolled back
// after the append and is run again).
func Record(ctx context.Context, c Client, req *AppendRequest) (string, error) {
	if c == nil {
		return "", fmt.Errorf("%w: no ledger address is configured", ErrUnavailable)
	}
	if req.EventID == "" {
		id, err := EventID(req.ProducerService, req.AggregateType, req.AggregateID, req.Payload)
		if err != nil {
			return "", err
		}
		req.EventID = id
	}
	resp, err := c.Append(ctx, req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if resp == nil || strings.TrimSpace(resp.EvidenceID) == "" || resp.EvidenceID == noOpEvidenceID {
		return "", fmt.Errorf("%w: the ledger returned no evidence_id", ErrUnavailable)
	}
	return resp.EvidenceID, nil
}

// EventID is a UUID (version 5 layout) derived from the producer, aggregate
// and payload. The payload is marshalled as JSON; map keys marshal in sorted
// order, so the same fact always gives the same ID.
func EventID(producer, aggregateType, aggregateID string, payload any) (string, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append([]byte("zoikonex:"+producer+":"+aggregateType+":"+aggregateID+":"), b...))
	id := sum[:16]
	id[6] = (id[6] & 0x0f) | 0x50
	id[8] = (id[8] & 0x3f) | 0x80
	h := hex.EncodeToString(id)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}
