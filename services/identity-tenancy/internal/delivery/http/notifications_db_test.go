package http

import (
	"context"
	"testing"
)

func TestNotificationReads(t *testing.T) {
	w := newResetWorld(t)
	id, _ := w.person(oldPW)
	other, _ := w.person(oldPW)
	mine, theirs := w.tokenFor(id), w.tokenFor(other)
	const path = "/v1/me/notification-reads"
	mark := func(keys ...string) map[string]any { return map[string]any{"keys": keys} }
	count := func(token string) int {
		return len(w.want(200, "", "GET", path, "", token, nil)["keys"].([]any))
	}

	w.want(401, "", "GET", path, "", "", nil)
	w.want(400, "BAD_REQUEST", "POST", path, "", mine, mark("Pat called about the bill"))
	w.want(204, "", "POST", path, "", mine, mark("ticket:1:late", "ticket:1:late", "incident:2"))
	w.want(204, "", "POST", path, "", mine, mark("incident:2"))
	if a, b := count(mine), count(theirs); a != 2 || b != 0 {
		t.Fatalf("%d of mine, %d of the other person", a, b)
	}

	// An old mark is not counted, and the next call removes it.
	if _, err := w.pool.Exec(context.Background(), `UPDATE identity.notification_reads SET read_at = NOW() - INTERVAL '200 days' WHERE item_key = 'incident:2' AND user_id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if n := count(mine); n != 1 {
		t.Fatalf("%d", n)
	}
	w.want(204, "", "POST", path, "", mine, mark("incident:2"))
	if n := count(mine); n != 2 {
		t.Fatalf("%d", n)
	}
}
