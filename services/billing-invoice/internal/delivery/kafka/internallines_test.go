package kafka

import (
	"context"
	"errors"
	"fmt"
	"testing"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

type marker struct{ got string }

func (m *marker) SetInternalLine(_ context.Context, l dom.InternalLine) error {
	m.got = fmt.Sprint(l.Internal, " ", l.Actor)
	return nil
}

func TestHandleInternalLine(t *testing.T) {
	const id = "10000000-0000-0000-0000-000000000001"
	event := func(name, sim, more string) string {
		return fmt.Sprintf(`{"event_type":%q,"payload":{"tenant_id":%q,"brand_id":%q,"sim_id":%q%s}}`, name, id, id, sim, more)
	}
	const at = `,"timestamp":"2027-01-05T10:00:00Z"`
	for name, c := range map[string]struct {
		value, want string
		err         error
	}{
		"marked":        {event(lineAllocationEvent, id, at+`,"internal":true,"changed_by":"agent"`), "true agent", nil},
		"unmarked":      {event(lineAllocationEvent, id, at+`,"internal":false,"changed_by":"agent"`), "false agent", nil},
		"taken out":     {event(lineTakenOutEvent, id, at), "false service:order-management-provisioning", nil},
		"no time":       {event(lineAllocationEvent, id, `,"internal":true`), "", dom.ErrInvalid},
		"no line":       {event(lineAllocationEvent, "", at), "", dom.ErrInvalid},
		"another event": {event("ordering.line.adopted.v1", id, at), "", nil},
	} {
		m := &marker{}
		if err := InternalLines(m).Handle(context.Background(), []byte(c.value)); !errors.Is(err, c.err) || m.got != c.want {
			t.Errorf("%s: %q, %v", name, m.got, err)
		}
	}
}
