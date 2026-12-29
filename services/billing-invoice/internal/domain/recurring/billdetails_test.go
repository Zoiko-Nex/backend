package recurring

import (
	"testing"
	"time"
)

func TestDetailsFor(t *testing.T) {
	at := func(day int) time.Time { return time.Date(2027, 1, day, 0, 0, 0, 0, time.UTC) }
	versions := []BillDetails{{Version: 2, CreatedAt: at(20)}, {Version: 1, CreatedAt: at(10)}}
	for day, want := range map[int]int{5: 1, 10: 1, 19: 1, 20: 2, 25: 2} {
		issued := at(day)
		if got := DetailsFor(versions, &issued); got.Version != want {
			t.Errorf("issued on %d: version %d, want %d", day, got.Version, want)
		}
	}
	if DetailsFor(versions, nil).Version != 2 || DetailsFor(nil, nil) != nil {
		t.Error("a bill not issued yet carries the newest version")
	}
}
