package invocation

import (
	"errors"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
)

// A provider that names the subscriber in the path (Transatel) must still be
// confined to test subscribers in UAT: the path subscriber becomes a checked
// ref, and anything subscriber-like it does not recognise is still refused.

type pathOnly struct{ bodyRefs []guardrail.SubscriberRef }

func (pathOnly) Effect(*capability.Operation) string { return "" }
func (p pathOnly) Subscribers([]byte) ([]guardrail.SubscriberRef, bool) {
	return p.bodyRefs, true
}
func (pathOnly) PathSubscribers(params map[string]string) ([]guardrail.SubscriberRef, map[string]bool) {
	if v := params["iccid"]; v != "" {
		return []guardrail.SubscriberRef{{Type: guardrail.IdentifierICCID, Value: v}}, map[string]bool{"iccid": true}
	}
	return nil, nil
}

type bodyOnly struct{}

func (bodyOnly) Effect(*capability.Operation) string                  { return "" }
func (bodyOnly) Subscribers([]byte) ([]guardrail.SubscriberRef, bool) { return nil, true }

func TestUATPathSubscriberIsChecked(t *testing.T) {
	g := &Guardrails{}
	tgt, err := g.inspect(pathOnly{}, Request{PathParams: map[string]string{"iccid": "8944000000000000001"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(tgt.refs) != 1 || tgt.refs[0].Value != "8944000000000000001" {
		t.Fatalf("the path SIM must become a checked subscriber: %+v", tgt.refs)
	}
}

func TestUATPathAndBodySubscribersAreBothChecked(t *testing.T) {
	g := &Guardrails{}
	swap := pathOnly{bodyRefs: []guardrail.SubscriberRef{{Type: guardrail.IdentifierICCID, Value: "8944000000000000002"}}}
	tgt, err := g.inspect(swap, Request{PathParams: map[string]string{"iccid": "8944000000000000001"}}, true)
	if err != nil || len(tgt.refs) != 2 {
		t.Fatalf("a SIM swap names two SIMs and both must be checked: %+v %v", tgt, err)
	}
}

func TestUATUnrecognisedPathSubscriberIsRefused(t *testing.T) {
	g := &Guardrails{}
	for name, tc := range map[string]struct {
		inspector RequestInspector
		params    map[string]string
	}{
		"no path inspector":        {bodyOnly{}, map[string]string{"iccid": "8944000000000000001"}},
		"no inspector at all":      {nil, map[string]string{"msisdn": "447700900001"}},
		"parameter not recognised": {pathOnly{}, map[string]string{"msisdn": "447700900001"}},
		"empty value":              {pathOnly{}, map[string]string{"iccid": ""}},
		"other spelling":           {pathOnly{}, map[string]string{"newIccid": "8944000000000000001"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := g.inspect(tc.inspector, Request{PathParams: tc.params}, true)
			if !errors.Is(err, ErrUATUnreadableRequest) {
				t.Fatalf("got %v, want ErrUATUnreadableRequest", err)
			}
		})
	}
}

// Outside UAT nothing is refused, and the path subscriber still counts for
// per-subscriber rate limits.
func TestPathSubscriberCountsOutsideUAT(t *testing.T) {
	g := &Guardrails{}
	tgt, err := g.inspect(pathOnly{}, Request{PathParams: map[string]string{"iccid": "8944000000000000001"}}, false)
	if err != nil || len(tgt.refs) != 1 {
		t.Fatalf("%+v %v", tgt, err)
	}
}
