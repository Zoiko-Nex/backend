package kafka

import (
	"context"
	"testing"

	"zoikonex/customer-account/internal/repository/postgres"
	uc "zoikonex/customer-account/internal/usecase/lineprotection"
)

type mover struct {
	got    *uc.NumberChange
	tenant string
}

func (m *mover) NumberChanged(ctx context.Context, in uc.NumberChange) error {
	m.got, m.tenant = &in, postgres.GetTenantID(ctx)
	return nil
}

func TestOnlyADoneNumberChangeMovesTheLock(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	event := func(name, kind, tenant string) string {
		return `{"event_type":"` + name + `","payload":{"kind":"` + kind + `","tenant_id":"` + tenant + `","customer_id":"` + id +
			`","msisdn":"2065550100","new_msisdn":"2065550199","requested_by":"agent"}}`
	}
	const done = "ordering.line_action.completed.v1"
	for name, c := range map[string]struct {
		value        string
		moves, final bool
	}{
		"done":           {event(done, "CHANGE_NUMBER", id), true, false},
		"only asked for": {event("ordering.line_action.requested.v1", "CHANGE_NUMBER", id), false, false},
		"another change": {event(done, "SUSPEND", id), false, false},
		"no tenant":      {event(done, "CHANGE_NUMBER", ""), false, true},
		"not JSON":       {"x", false, true},
	} {
		m := &mover{}
		f := NumberChanges(m)
		err := f.Handle(context.Background(), []byte(c.value))
		if (m.got != nil) != c.moves || (err != nil) != c.final || (err != nil && !f.Final(err)) {
			t.Errorf("%s: %+v, %v", name, m.got, err)
		}
		if c.moves && (m.got.OldMSISDN != "2065550100" || m.got.NewMSISDN != "2065550199" || m.tenant != id) {
			t.Errorf("%s: %+v for %s", name, m.got, m.tenant)
		}
	}
}
