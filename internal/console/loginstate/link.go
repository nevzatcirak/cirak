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
	if len(configured)+len(r.Linked)+1 > config.MaxLoginIdentities || len(r.Linked) >= MaxLinked {
		return ErrLinkFull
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
	return Record{Version: 1, State: Draft, Linked: r.Linked, Forced: r.Forced, ResetAt: r.ResetAt, TicketHash: r.TicketHash, TicketUntil: r.TicketUntil, TicketKind: r.TicketKind, CodeHash: r.CodeHash, CodeUntil: r.CodeUntil}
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

// NewLinkTicket makes the link ticket (it replaces any earlier ticket) after spending the shell code, in one write.
func (s *Store) NewLinkTicket(code string) (string, error) {
	unlock, err := s.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	r, err := s.Read()
	if err != nil {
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
	r.TicketHash, r.TicketUntil, r.TicketKind = hex.EncodeToString(h[:]), s.now().UTC().Add(TicketFor), KindLink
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
