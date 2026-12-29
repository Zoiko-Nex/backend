package evidenceclient

import (
	"context"
	"errors"
	"testing"
)

type stubClient struct {
	resp *AppendResponse
	err  error
	got  *AppendRequest
}

func (s *stubClient) Append(_ context.Context, req *AppendRequest) (*AppendResponse, error) {
	s.got = req
	return s.resp, s.err
}
func (s *stubClient) Verify(context.Context, string) (*VerifyResponse, error) { return nil, nil }

func TestRecordReturnsTheEvidenceIDAndDerivesTheEventID(t *testing.T) {
	c := &stubClient{resp: &AppendResponse{EvidenceID: "ev-1"}}
	req := &AppendRequest{ProducerService: "p", AggregateType: "A", AggregateID: "1", Payload: map[string]any{"b": 2, "a": 1}}
	id, err := Record(context.Background(), c, req)
	if err != nil || id != "ev-1" {
		t.Fatalf("Record = %q, %v", id, err)
	}
	again, _ := EventID("p", "A", "1", map[string]any{"a": 1, "b": 2})
	if c.got.EventID == "" || c.got.EventID != again {
		t.Fatalf("event id %q, want the derived %q", c.got.EventID, again)
	}
	other, _ := EventID("p", "A", "2", map[string]any{"a": 1, "b": 2})
	if other == again {
		t.Fatal("another aggregate must give another event id")
	}
}

func TestRecordRefusesWhenThereIsNoRealEvidence(t *testing.T) {
	cases := map[string]Client{
		"no client":       nil,
		"ledger error":    &stubClient{err: errors.New("down")},
		"empty id":        &stubClient{resp: &AppendResponse{}},
		"no-op client id": &NoOpClient{},
	}
	for name, c := range cases {
		if _, err := Record(context.Background(), c, &AppendRequest{Payload: map[string]any{}}); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: err = %v, want ErrUnavailable", name, err)
		}
	}
}
