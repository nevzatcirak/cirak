package loginstate

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"regexp"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
)

// LOGIN-L2b-2 (D161): the identities the console links, and the one-time code a shell gives. Every change of the identities is a change of the settings, so it returns the provider to draft:
// a record that is draft has no digest that matches, no tested subject and no way in. For that reason neither is allowed while console.login is `oidc` (it would close the last way in).

// Link adds sub to the linked identities. configured are the subjects of console.login_providers. It is refused with ErrLastWayIn under `oidc`, ErrLinkKnown when sub is already an identity, and
// ErrLinkFull when the provider would have more than config.MaxLoginIdentities. The provider is draft afterwards (a new test of the new settings is needed).
func (s *Store) Link(mode string, configured []string, sub string) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if !subRE.MatchString(sub) {
		return ErrNoIdentity
	}
	r, err := s.Read()
	if err != nil {
		return err
	}
	if ReadAs(mode, r) == "oidc" {
		return ErrLastWayIn
	}
	for _, c := range append(append([]string{}, configured...), r.Linked...) {
		if c == sub {
			return ErrLinkKnown
		}
	}
	if err := canLink(mode, configured, r); err != nil {
		return err
	}
	r.Linked = append(append([]string{}, r.Linked...), sub)
	return s.write(draftOf(r))
}

// Unlink removes a linked subject (never a configured one: those are the configuration's). Refused with ErrLastWayIn under `oidc`, and with ErrNoIdentity when sub is not a linked subject.
func (s *Store) Unlink(mode string, sub string) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	r, err := s.Read()
	if err != nil {
		return err
	}
	if ReadAs(mode, r) == "oidc" {
		return ErrLastWayIn
	}
	var keep []string
	found := false
	for _, l := range r.Linked {
		if l == sub {
			found = true
			continue
		}
		keep = append(keep, l)
	}
	if !found {
		return ErrNoIdentity
	}
	r.Linked = keep
	return s.write(draftOf(r))
}

// draftOf is the record after a change of the identities: draft, no digest, no tested subject. The linked list, the ticket, the code and the reset's mark are kept.
func draftOf(r Record) Record {
	return Record{Version: 1, State: Draft, Linked: r.Linked, Forced: r.Forced, ResetAt: r.ResetAt, TicketHash: r.TicketHash, TicketUntil: r.TicketUntil, LinkHash: r.LinkHash, LinkUntil: r.LinkUntil, CodeHash: r.CodeHash, CodeUntil: r.CodeUntil}
}

// NewCode makes the one shell code (it replaces any earlier): shown once, only its hash is kept. 80 random bits.
func (s *Store) NewCode() (string, error) {
	unlock, err := s.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	r, err := s.Read()
	if err != nil {
		return "", err
	}
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		return "", ErrBadState
	}
	c := hex.EncodeToString(b)
	h := sha256.Sum256([]byte(c))
	r.CodeHash, r.CodeUntil = hex.EncodeToString(h[:]), s.now().UTC().Add(CodeFor)
	if err := s.write(r); err != nil {
		return "", err
	}
	return c, nil
}

// NewLinkTicket makes the link ticket (it replaces any earlier link ticket) after spending the shell code, in one write. A link that cannot happen is refused BEFORE the code is spent
// (FIX-2234, review #2238 P2-1): under `oidc` (ErrLastWayIn) and with no room left (ErrLinkFull); a known subject is only known after the login, and stays the callback's.
func (s *Store) NewLinkTicket(code, mode string, configured []string) (string, error) {
	unlock, err := s.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	r, err := s.Read()
	if err != nil {
		return "", err
	}
	if err := canLink(mode, configured, r); err != nil {
		return "", err
	}
	if err := s.spendCode(&r, code); err != nil {
		return "", err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", ErrBadState
	}
	t := hex.EncodeToString(b)
	h := sha256.Sum256([]byte(t))
	r.LinkHash, r.LinkUntil = hex.EncodeToString(h[:]), s.now().UTC().Add(TicketFor)
	if err := s.write(r); err != nil {
		return "", err
	}
	return t, nil
}

// spendCode checks the shell code against the record and clears it in r (the caller writes r). A wrong, used or old code is ErrNoCode and changes nothing.
func (s *Store) spendCode(r *Record, code string) error {
	if !codeRE.MatchString(code) || r.CodeHash == "" {
		return ErrNoCode
	}
	h := sha256.Sum256([]byte(code))
	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(h[:])), []byte(r.CodeHash)) != 1 || s.now().After(r.CodeUntil) {
		return ErrNoCode
	}
	r.CodeHash, r.CodeUntil = "", time.Time{}
	return nil
}

var codeRE = regexp.MustCompile(`^[0-9a-f]{20}$`)

// canLink is what is known before any login: not under `oidc`, and room for one more identity.
func canLink(mode string, configured []string, r Record) error {
	if ReadAs(mode, r) == "oidc" {
		return ErrLastWayIn
	}
	if len(configured)+len(r.Linked)+1 > config.MaxLoginIdentities || len(r.Linked) >= MaxLinked {
		return ErrLinkFull
	}
	return nil
}

// CanLink says whether a login of sub could be linked now (the same refusals as Link, without writing): the gate asks it before it keeps a pending link.
func (s *Store) CanLink(mode string, configured []string, sub string) error {
	if !subRE.MatchString(sub) {
		return ErrNoIdentity
	}
	r, err := s.ReadCached()
	if err != nil {
		return err
	}
	if ReadAs(mode, r) == "oidc" {
		return ErrLastWayIn
	}
	for _, c := range append(append([]string{}, configured...), r.Linked...) {
		if c == sub {
			return ErrLinkKnown
		}
	}
	return canLink(mode, configured, r)
}

// SubHash is what an operator sees of a subject: twelve hex digits of the hash of the issuer and the subject. Never the subject, never the email.
func SubHash(issuer, sub string) string {
	h := sha256.Sum256([]byte("console-link-v1\x00" + issuer + "\x00" + sub))
	return hex.EncodeToString(h[:6])
}

// Changed records that the provider's settings are being changed from the console (LOGIN-L2b-3): it spends the one-time shell code, and writes the state as draft for the NEW settings, so
// that the provider is draft whatever it was (the gate that still holds the old settings sees a digest that is not its own, and ends its sessions and its tests). Refused with ErrLastWayIn
// under `oidc` (the provider would go back to draft and close the last way in) and with ErrNoCode when the code is not the one asked for; a refusal spends nothing. next gets the subjects
// that stay linked and gives the settings the state is for and the linked subjects that remain: a linked subject of another issuer is dropped by the caller.
func (s *Store) Changed(mode, code string, next func(linked []string) (Settings, []string)) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	r, err := s.Read()
	if err != nil {
		return err
	}
	if ReadAs(mode, r) == "oidc" {
		return ErrLastWayIn
	}
	if err := s.spendCode(&r, code); err != nil {
		return err
	}
	set, linked := next(r.Linked)
	r.Linked = linked
	r.State, r.Digest = Draft, set.Digest
	r.TestedAt, r.TestedSub = time.Time{}, ""
	r.TicketHash, r.TicketUntil, r.LinkHash, r.LinkUntil = "", time.Time{}, "", time.Time{}
	return s.write(r)
}
