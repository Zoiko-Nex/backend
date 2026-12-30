package kafka

import (
	"context"
	"errors"
	"fmt"
	"testing"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

type changer struct{ got string }

func (c *changer) ApplyLineAction(_ context.Context, a dom.LineAction) error {
	c.got = a.Kind + " " + a.Actor
	return nil
}

func TestHandleLineAction(t *testing.T) {
	const id = "10000000-0000-0000-0000-000000000001"
	event := func(name, kind, plan, more string) string {
		return fmt.Sprintf(`{"event_type":%q,"payload":{"line_action_id":%q,"tenant_id":%q,"brand_id":%q,"kind":%q,"subscription_id":%q,
			"requested_by":"agent","finished_at":"2027-01-05T10:00:00Z"%s}}`, name, id, id, id, kind, plan, more)
	}
	const done = "ordering.line_action.completed.v1"
	for name, c := range map[string]struct {
		value, want string
		err         error
	}{
		"suspended":        {event(done, "SUSPEND", id, ""), "SUSPEND agent", nil},
		"plan changed":     {event(done, "CHANGE_PLAN", id, `,"product_id":"p","price_rule_id":"r"`), "CHANGE_PLAN agent", nil},
		"plan without one": {event(done, "CHANGE_PLAN", id, ""), "", dom.ErrInvalid},
		"new SIM":          {event(done, "CHANGE_SIM", id, ""), "", nil},
		"no plan":          {event(done, "SUSPEND", "", ""), "", nil},
		"only asked for":   {event("ordering.line_action.requested.v1", "SUSPEND", id, ""), "", nil},
		"not a plan id":    {event(done, "SUSPEND", "x", ""), "", dom.ErrInvalid},
		"another event":    {`{"event_type":"ordering.order.activated.v1","payload":{}}`, "", nil},
	} {
		got := &changer{}
		if err := LineActions(got).Handle(context.Background(), []byte(c.value)); !errors.Is(err, c.err) || got.got != c.want {
			t.Errorf("%s: %q, %v", name, got.got, err)
		}
	}
}
