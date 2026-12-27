package oauthstore

import (
	"crypto/subtle"
	"errors"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

// Pair is a freshly made access and refresh token. The clear text exists only in the value returned to the caller (the token endpoint); the store holds hashes.
type Pair struct {
	Access, Refresh string
	AccessExpires   time.Time
}

// GrantInfo is what a lookup and a listing may show: no token, no hash.
type GrantInfo struct {
	ID, Owner, ClientID, Resource string
	Created, LastUsed             time.Time
	IdleExpires, AbsExpires       time.Time
	Revoked                       bool
}

func info(g grantRec) GrantInfo {
	return GrantInfo{ID: g.ID, Owner: g.Owner, ClientID: g.ClientID, Resource: g.Resource, Created: g.Created, LastUsed: g.LastUsed, IdleExpires: g.IdleExpires, AbsExpires: g.AbsExpires, Revoked: g.Revoked}
}

func (s *Store) clone() fileData {
	d := s.data
	d.Clients = append([]clientRec(nil), s.data.Clients...)
	d.Grants = make([]grantRec, len(s.data.Grants))
	for i, g := range s.data.Grants {
		g.Access = append([]tokenRec(nil), g.Access...)
		g.Retired = append([]string(nil), g.Retired...)
		d.Grants[i] = g
	}
	d.Lock.Failed = append([]time.Time(nil), s.data.Lock.Failed...)
	return d
}

// CreateClient registers a confidential client with its exact redirect URIs and returns its id and secret. The secret is returned once and only its hash is kept (`cirak oauth client`). Every
// redirect must be an absolute https URI (http only for a loopback host), without fragment or userinfo, and the list has no duplicate.
func (s *Store) CreateClient(redirects []string) (id, secret string, err error) {
	if err := validRedirects(redirects); err != nil {
		return "", "", err
	}
	err = s.mutate(func(d *fileData, now time.Time) (bool, error) {
		if len(d.Clients) >= maxClients {
			return false, ErrFull
		}
		var err error
		if id, err = newID(s.rnd, prefixClient); err != nil {
			return false, err
		}
		if secret, err = newSecret(s.rnd, prefixSecret); err != nil {
			return false, err
		}
		d.Clients = append(d.Clients, clientRec{ID: id, SecretHash: hashOf(secret), Redirects: append([]string(nil), redirects...), Created: now})
		return true, nil
	})
	if err != nil {
		return "", "", err
	}
	return id, secret, nil
}

// DeleteClient retires a client (a leaked secret, a connector removed): the client goes and every grant of it is revoked at once, in one write.
func (s *Store) DeleteClient(id string) error {
	return s.mutate(func(d *fileData, now time.Time) (bool, error) {
		at := -1
		for i, c := range d.Clients {
			if c.ID == id {
				at = i
			}
		}
		if at < 0 {
			return false, ErrUnknown
		}
		d.Clients = append(d.Clients[:at:at], d.Clients[at+1:]...)
		for i := range d.Grants {
			if d.Grants[i].ClientID == id && !d.Grants[i].Revoked {
				d.Grants[i].Revoked, d.Grants[i].RevokedAt, d.Grants[i].Access = true, now, nil
			}
		}
		return true, nil
	})
}

func validRedirects(rs []string) error {
	if len(rs) == 0 || len(rs) > 8 {
		return ErrBadRedirect
	}
	seen := map[string]bool{}
	for _, r := range rs {
		u, err := url.Parse(r)
		if err != nil || len(r) > 2048 || seen[r] || !u.IsAbs() || u.Host == "" || u.User != nil || u.Fragment != "" || strings.Contains(r, "#") || u.Opaque != "" {
			return ErrBadRedirect
		}
		switch u.Scheme {
		case "https":
		case "http":
			if h := u.Hostname(); h != "localhost" && h != "127.0.0.1" && h != "::1" {
				return ErrBadRedirect
			}
		default:
			return ErrBadRedirect
		}
		seen[r] = true
	}
	return nil
}

// ClientSecretOK is a constant-time check of a presented secret against the stored hash.
func (s *Store) ClientSecretOK(clientID, secret string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reloadIfChanged() != nil {
		return false
	}
	for _, c := range s.data.Clients {
		if c.ID == clientID {
			return subtle.ConstantTimeCompare([]byte(c.SecretHash), []byte(hashOf(secret))) == 1
		}
	}
	return false
}

// RedirectOK says whether redirect is one of the exact redirect URIs the client was registered with (byte for byte). An unknown client is false.
func (s *Store) RedirectOK(clientID, redirect string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reloadIfChanged() != nil {
		return false
	}
	for _, c := range s.data.Clients {
		if c.ID == clientID {
			return c.hasRedirect(redirect)
		}
	}
	return false
}

func (c clientRec) hasRedirect(r string) bool {
	for _, x := range c.Redirects {
		if x == r {
			return true
		}
	}
	return false
}

func newPair(s *Store, now time.Time) (Pair, tokenRec, string, error) {
	a, err := newSecret(s.rnd, prefixAccess)
	if err != nil {
		return Pair{}, tokenRec{}, "", err
	}
	r, err := newSecret(s.rnd, prefixRefresh)
	if err != nil {
		return Pair{}, tokenRec{}, "", err
	}
	exp := now.Add(AccessLife)
	return Pair{Access: a, Refresh: r, AccessExpires: exp}, tokenRec{Hash: hashOf(a), Expires: exp}, hashOf(r), nil
}

// deadSince says when a grant stopped being live: the revoke, or the earlier of its two expiries.
func (g *grantRec) deadSince(now time.Time) (time.Time, bool) {
	if g.Revoked {
		return g.RevokedAt, true
	}
	t := g.IdleExpires
	if g.AbsExpires.Before(t) {
		t = g.AbsExpires
	}
	return t, !now.Before(t)
}

func (g *grantRec) live(now time.Time) error {
	switch {
	case g.Revoked:
		return ErrRevoked
	case !now.Before(g.AbsExpires) || !now.Before(g.IdleExpires):
		return ErrExpired
	}
	return nil
}

// NewGrant makes a grant for owner from an approved authorization (the code exchange of S3 calls it) and returns its id and first pair. The owner must be one the configuration lists, the
// redirect one of the client's, and the owner may hold at most MaxGrantsPerOwner live grants.
func (s *Store) NewGrant(owner, clientID, redirect, resource string) (gid string, p Pair, err error) {
	if !s.owners[owner] || owner == "" {
		return "", Pair{}, ErrNoOwner
	}
	err = s.mutate(func(d *fileData, now time.Time) (bool, error) {
		var cl *clientRec
		for i := range d.Clients {
			if d.Clients[i].ID == clientID {
				cl = &d.Clients[i]
			}
		}
		if cl == nil {
			return false, ErrUnknown
		}
		if !cl.hasRedirect(redirect) || resource == "" {
			return false, ErrBadRedirect
		}
		prune(d, now) // dead records never count against the limits
		live := 0
		for _, g := range d.Grants {
			if g.Owner == owner && g.live(now) == nil {
				live++
			}
		}
		if live >= MaxGrantsPerOwner {
			return false, ErrTooMany
		}
		if len(d.Grants) >= maxGrants {
			return false, ErrFull
		}
		id, err := newID(s.rnd, prefixGrant)
		if err != nil {
			return false, err
		}
		pr, acc, rh, err := newPair(s, now)
		if err != nil {
			return false, err
		}
		d.Grants = append(d.Grants, grantRec{ID: id, Owner: owner, ClientID: clientID, Redirect: redirect, Resource: resource, Created: now, LastUsed: now,
			IdleExpires: now.Add(IdleLife), AbsExpires: now.Add(AbsoluteLife), Access: []tokenRec{acc}, Refresh: rh})
		gid, p = id, pr
		return true, nil
	})
	if err != nil {
		return "", Pair{}, err
	}
	return gid, p, nil
}

// Lookup finds the grant of an access token (S4's resource check): known, unexpired, unrevoked. It reads the PUBLISHED state of the store, not the data under the write lock, so a request at
// /mcp never waits behind a rotation's disk write; when the file has changed since that state (the command line revoked a grant), it re-reads it first, so a revoke needs no restart. If the
// file changed and a write of this very process is in flight, the published state (which does not yet hold that write) answers: a revoke of the command line is then seen by the next
// request after the write, a bounded delay of one write. The principal of the request is GrantInfo.Owner and nothing else.
func (s *Store) Lookup(access string) (GrantInfo, error) {
	h := hashOf(access)
	v, err := s.current()
	if err != nil {
		return GrantInfo{}, err
	}
	now := s.now().UTC()
	for _, g := range v.data.Grants {
		for _, t := range g.Access {
			if subtle.ConstantTimeCompare([]byte(t.Hash), []byte(h)) == 1 {
				// the grant's id comes back with a refusal of a known token (revoked, expired): the audit names the grant, never the token
				if err := g.live(now); err != nil {
					return info(g), err
				}
				if !now.Before(t.Expires) {
					return info(g), ErrExpired
				}
				return info(g), nil
			}
		}
	}
	return GrantInfo{}, ErrUnknown
}

// current is the state the read path uses: the published one while the file is as that state saw it; otherwise the file is read again under the lock, unless a write of this process holds it.
func (s *Store) current() (*readView, error) {
	v := s.view.Load()
	if v != nil {
		fi, err := os.Lstat(s.path)
		switch {
		case err == nil && (!fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 || !ownedByMe(fi)):
			return nil, ErrNotPrivate // the file was made readable (or replaced by a link) after it was loaded: nothing is answered from the memory of it
		case err == nil && stampOf(fi) == v.stamp:
			return v, nil
		case errors.Is(err, os.ErrNotExist) && v.stamp == (fileStamp{}):
			return v, nil
		}
		if !s.mu.TryLock() {
			return v, nil // a write is in flight: the state before it answers, and the next request sees the file
		}
	} else {
		s.mu.Lock()
	}
	defer s.mu.Unlock()
	if err := s.reloadIfChanged(); err != nil {
		return nil, err
	}
	return s.view.Load(), nil
}

// Rotate is one atomic read-rotate-write under the grant's lock: the presented refresh token must be the grant's current one; the new pair replaces it and the old one becomes the previous.
// The previous token presented again is answered ErrPrevious (the grace window and the revocation of an older one are S3's policy); any other value is ErrUnknown. The pair is returned only
// after the write is complete, so two concurrent rotations of one grant are serialised and the file ends with exactly one current token.
func (s *Store) Rotate(refresh string) (GrantInfo, Pair, error) {
	h := hashOf(refresh)
	id, err := s.grantOfRefresh(h)
	if err != nil {
		return GrantInfo{}, Pair{}, err
	}
	gl := s.grantLock(id)
	gl.Lock()
	defer gl.Unlock()
	var out GrantInfo
	var p Pair
	var prev bool
	err = s.mutate(func(d *fileData, now time.Time) (bool, error) {
		var g *grantRec
		for i := range d.Grants {
			if d.Grants[i].ID == id {
				g = &d.Grants[i]
			}
		}
		if g == nil {
			return false, ErrUnknown
		}
		if err := g.live(now); err != nil {
			return false, err
		}
		switch {
		case subtle.ConstantTimeCompare([]byte(g.Refresh), []byte(h)) == 1:
		case g.Previous != "" && subtle.ConstantTimeCompare([]byte(g.Previous), []byte(h)) == 1:
			out, prev = info(*g), true
			return false, nil
		default:
			return false, ErrUnknown
		}
		pr, acc, rh, err := newPair(s, now)
		if err != nil {
			return false, err
		}
		g.rotateTo(rh, acc, now)
		out, p = info(*g), pr
		return true, nil
	})
	if err != nil {
		return GrantInfo{}, Pair{}, err
	}
	if prev {
		return out, Pair{}, ErrPrevious
	}
	return out, p, nil
}

// rotateTo makes rh the grant's current refresh token: the current one becomes the previous, the previous one is remembered as retired (the last maxRetired), the idle time moves on and the
// new access token is added.
func (g *grantRec) rotateTo(rh string, acc tokenRec, now time.Time) {
	if g.Previous != "" {
		g.Retired = append(g.Retired, g.Previous)
		if len(g.Retired) > maxRetired {
			g.Retired = g.Retired[len(g.Retired)-maxRetired:]
		}
	}
	g.Previous, g.Refresh, g.Rotated, g.LastUsed = g.Refresh, rh, now, now
	g.IdleExpires = now.Add(IdleLife)
	if g.IdleExpires.After(g.AbsExpires) {
		g.IdleExpires = g.AbsExpires
	}
	g.Access = append(pruneAccess(g.Access, now), acc)
}

func (g *grantRec) hasRetired(h string) bool {
	for _, r := range g.Retired {
		if subtle.ConstantTimeCompare([]byte(r), []byte(h)) == 1 {
			return true
		}
	}
	return false
}

func pruneAccess(a []tokenRec, now time.Time) []tokenRec {
	var out []tokenRec
	for _, t := range a {
		if now.Before(t.Expires) {
			out = append(out, t)
		}
	}
	if len(out) >= maxAccessPerGrant {
		out = out[len(out)-maxAccessPerGrant+1:]
	}
	return out
}

func (s *Store) grantOfRefresh(h string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reloadIfChanged(); err != nil {
		return "", err
	}
	for _, g := range s.data.Grants {
		if subtle.ConstantTimeCompare([]byte(g.Refresh), []byte(h)) == 1 || g.Previous != "" && subtle.ConstantTimeCompare([]byte(g.Previous), []byte(h)) == 1 || g.hasRetired(h) {
			return g.ID, nil
		}
	}
	return "", ErrUnknown
}

// Revoke ends a grant for good: its tokens stop working at once (a running Bridge sees the change on its next lookup). A second revoke is not an error.
func (s *Store) Revoke(id string) error {
	gl := s.grantLock(id)
	gl.Lock()
	defer gl.Unlock()
	return s.mutate(func(d *fileData, now time.Time) (bool, error) {
		for i := range d.Grants {
			if d.Grants[i].ID == id {
				if d.Grants[i].Revoked {
					return false, nil
				}
				d.Grants[i].Revoked, d.Grants[i].RevokedAt, d.Grants[i].Access = true, now, nil
				return true, nil
			}
		}
		return false, ErrUnknown
	})
}

// List returns the grants, oldest first: ids, owner, client and times, never a token or a hash.
func (s *Store) List() ([]GrantInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reloadIfChanged(); err != nil {
		return nil, err
	}
	out := make([]GrantInfo, 0, len(s.data.Grants))
	for _, g := range s.data.Grants {
		out = append(out, info(g))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, nil
}

// ---- the lockout of /authorize (ADR-039 section 4 (B)): 3 invalidated codes within an hour lock it until `cirak oauth unlock` ----

const (
	LockAfter  = 3
	LockWindow = time.Hour
)

// RecordInvalidated notes one pairing code that was invalidated by its third wrong try, and reports whether /authorize is now locked.
func (s *Store) RecordInvalidated() (locked bool, err error) {
	err = s.mutate(func(d *fileData, now time.Time) (bool, error) {
		var keep []time.Time
		for _, t := range d.Lock.Failed {
			if now.Sub(t) < LockWindow {
				keep = append(keep, t)
			}
		}
		d.Lock.Failed = append(keep, now)
		if len(d.Lock.Failed) >= LockAfter {
			d.Lock.Locked = true
		}
		locked = d.Lock.Locked
		return true, nil
	})
	return locked, err
}

// Locked says /authorize must answer 429. Unlock clears it (and the count).
func (s *Store) Locked() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reloadIfChanged(); err != nil {
		return false, err
	}
	return s.data.Lock.Locked, nil
}

func (s *Store) Unlock() error {
	return s.mutate(func(d *fileData, now time.Time) (bool, error) {
		d.Lock = lockRec{}
		return true, nil
	})
}
