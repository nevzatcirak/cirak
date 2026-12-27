package oauthstore

import (
	"crypto/subtle"
	"errors"
	"time"
)

// RefreshGrace is how long the immediately previous refresh token is still answered with the same new pair (ADR-039 DESIGN-QUESTION 7, D75: 60 s).
const maxRetired = 8

const RefreshGrace = 60 * time.Second

// Outcome says what a refresh did.
type Outcome int

const (
	Rotated  Outcome = iota + 1 // the current token was spent and a new pair was made
	Replayed                    // the previous token came back inside the grace window: the same pair as the first answer
)

var (
	// ErrReuse: a refresh token that is no longer current (the previous one after the grace window, or an older one) was presented; the whole grant is revoked.
	ErrReuse = errors.New("oauth store: a spent refresh token was presented again; the grant is revoked")
	// ErrTarget: the resource asked for is not the grant's.
	ErrTarget = errors.New("oauth store: the resource is not the grant's")
)

// WithGrace sets the grace window (tests).
func WithGrace(d time.Duration) Option { return func(s *Store) { s.grace = d } }

// Refresh is the refresh rotation of S3, one atomic read-rotate-write under the grant's lock (ADR-039 section 4 (B)):
//   - the grant's current token (of this client, for this resource when one is named) is spent and a new pair is made (Rotated);
//   - the immediately previous token inside the grace window gets the very same pair as the first answer (Replayed), which lives in memory only; after a restart there is no pair to give and the
//     answer is ErrPrevious, without a revocation;
//   - the previous token after the window, or any older one the grant remembers, is theft: the grant is revoked (ErrReuse);
//   - any other value is ErrUnknown and changes nothing, as is a token of another client.
func (s *Store) Refresh(clientID, refresh, resource string) (GrantInfo, Pair, Outcome, error) {
	h := hashOf(refresh)
	id, err := s.grantOfRefresh(h)
	if err != nil {
		return GrantInfo{}, Pair{}, 0, err
	}
	gl := s.grantLock(id)
	gl.Lock()
	defer gl.Unlock()
	var out GrantInfo
	var p Pair
	var oc Outcome
	var verdict error
	err = s.mutate(func(d *fileData, now time.Time) (bool, error) {
		var g *grantRec
		for i := range d.Grants {
			if d.Grants[i].ID == id {
				g = &d.Grants[i]
			}
		}
		if g == nil || g.ClientID != clientID {
			return false, ErrUnknown
		}
		if err := g.live(now); err != nil {
			return false, err
		}
		if resource != "" && resource != g.Resource {
			return false, ErrTarget
		}
		for gid, r := range s.replays { // a pair is kept for the window and not a moment more
			if now.After(r.until) { // closed at its end, as the grant's own Rotated check is
				delete(s.replays, gid)
			}
		}
		revoke := func() (bool, error) {
			g.Revoked, g.RevokedAt, g.Access = true, now, nil
			delete(s.replays, g.ID)
			out, verdict = info(*g), ErrReuse
			return true, nil
		}
		switch {
		case subtle.ConstantTimeCompare([]byte(g.Refresh), []byte(h)) == 1:
			pr, acc, rh, err := newPair(s, now)
			if err != nil {
				return false, err
			}
			g.rotateTo(rh, acc, now)
			s.replays[g.ID] = replayRec{prev: h, pair: pr, until: now.Add(s.grace)}
			out, p, oc = info(*g), pr, Rotated
			return true, nil
		case g.Previous != "" && subtle.ConstantTimeCompare([]byte(g.Previous), []byte(h)) == 1:
			if now.Sub(g.Rotated) > s.grace {
				return revoke()
			}
			if r, ok := s.replays[g.ID]; ok && subtle.ConstantTimeCompare([]byte(r.prev), []byte(h)) == 1 {
				out, p, oc = info(*g), r.pair, Replayed
				return false, nil
			}
			out, verdict = info(*g), ErrPrevious // the replay is gone (a restart): the client must use its current token, and the grant is not touched
			return false, nil
		case g.hasRetired(h):
			return revoke()
		}
		return false, ErrUnknown
	})
	switch {
	case err != nil:
		return GrantInfo{}, Pair{}, 0, err
	case verdict != nil:
		return out, Pair{}, 0, verdict // the grant's id is the audit's, never a token
	}
	return out, p, oc, nil
}

type replayRec struct {
	prev  string // hash of the token the rotation spent
	pair  Pair
	until time.Time
}
