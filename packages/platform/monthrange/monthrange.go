// Package monthrange reads the months a figures route is asked about.
package monthrange

import (
	"errors"
	"time"
)

// Max is the most months one question may cover.
const Max = 24

var ErrInvalid = errors.New("from and to must be months as YYYY-MM, in order, at most 24 of them")

// Parse answers the start of the first month and the start of the month after
// the last, in UTC.
func Parse(from, to string) (start, end time.Time, err error) {
	const month = "2006-01"
	if start, err = time.Parse(month, from); err != nil {
		return start, end, ErrInvalid
	}
	last, err := time.Parse(month, to)
	if err != nil {
		return start, end, ErrInvalid
	}
	end = last.AddDate(0, 1, 0)
	if last.Before(start) || start.AddDate(0, Max, 0).Before(end) {
		return start, end, ErrInvalid
	}
	return start, end, nil
}
