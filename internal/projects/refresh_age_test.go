package projects

import (
	"testing"
	"time"
)

// START-23 (task #2099): zero is "the age is not known" to the note a person reads; a clone whose time is known and less than a second old must not be told so.
func TestTheAgeOfAClonePastOrJustNowIsNeverTheUnknownAge(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	r := &Refresher{now: func() time.Time { return now }}
	for name, c := range map[string]struct {
		since time.Time
		want  time.Duration
	}{
		"unknown":          {time.Time{}, 0},
		"just now":         {now, time.Second},
		"half a second":    {now.Add(-500 * time.Millisecond), time.Second},
		"in the future":    {now.Add(time.Minute), time.Second},
		"a minute":         {now.Add(-time.Minute), time.Minute},
		"two hours":        {now.Add(-2 * time.Hour), 2 * time.Hour},
		"exactly a second": {now.Add(-time.Second), time.Second},
	} {
		if got := r.ageSince(c.since); got != c.want {
			t.Errorf("%s: the age is %v, want %v", name, got, c.want)
		}
	}
}
