package wsauth

import (
	"sync"
	"time"
)

// JTIMax bounds the single-use ids that wait: a full set refuses new tickets (a visible 429 for the visitor, ADR-038 A5 2.2 step 3), it never grows.
const JTIMax = 4096

// JTISet remembers the single-use ids of the tickets that were redeemed, until they expire. It is safe for concurrent use. The zero value is not usable: make it with NewJTISet.
type JTISet struct {
	mu  sync.Mutex
	max int
	m   map[string]time.Time
}

// NewJTISet makes a set that holds at most max ids (JTIMax when max is not positive).
func NewJTISet(max int) *JTISet {
	if max <= 0 {
		max = JTIMax
	}
	return &JTISet{max: max, m: map[string]time.Time{}}
}

// Use records an id as spent until `exp`. Expired entries are removed on EVERY insert (so the set cannot fill with ids that no ticket could still present), then: an id already there is
// ErrReplay, a full set is ErrFull, otherwise the id is stored.
func (s *JTISet) Use(jti string, exp, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, e := range s.m {
		if !now.Before(e) {
			delete(s.m, k)
		}
	}
	if _, used := s.m[jti]; used {
		return ErrReplay
	}
	if len(s.m) >= s.max {
		return ErrFull
	}
	s.m[jti] = exp
	return nil
}

// Len is how many ids wait (for a test and a gauge).
func (s *JTISet) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m)
}
