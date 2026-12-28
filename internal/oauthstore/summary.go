package oauthstore

import "time"

// Summary is what `cirak config check` and `cirak doctor` may say of the store (ADR-039 S5): counts, the lockout of /authorize and when the next live grant ends. It holds numbers, a flag and
// one time: no id, no token, no hash, no secret and no text.
type Summary struct {
	Clients int
	// Live grants are not revoked and not past their idle or absolute end; Expired are past it and not revoked; Revoked were revoked (whether or not they would have expired).
	Live, Expired, Revoked int
	// Locked says /authorize answers 429 until `cirak oauth unlock`.
	Locked bool
	// NextEnd is the earliest end (idle or absolute) of a live grant; the zero time when there is none.
	NextEnd time.Time
}

// Summary counts the store's clients and grants. A change another process made (the command line's revoke) is seen, as by List.
func (s *Store) Summary() (Summary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reloadIfChanged(); err != nil {
		return Summary{}, err
	}
	now := s.now()
	out := Summary{Clients: len(s.data.Clients), Locked: s.data.Lock.Locked}
	for i := range s.data.Grants {
		g := &s.data.Grants[i]
		switch {
		case g.Revoked:
			out.Revoked++
		case g.live(now) != nil:
			out.Expired++
		default:
			out.Live++
			end := g.IdleExpires
			if g.AbsExpires.Before(end) {
				end = g.AbsExpires
			}
			if out.NextEnd.IsZero() || end.Before(out.NextEnd) {
				out.NextEnd = end
			}
		}
	}
	return out, nil
}
