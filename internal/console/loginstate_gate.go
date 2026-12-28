package console

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console/loginstate"
)

// LoginStateGate is what the gate asks of the state of its provider (LOGIN-L2, ADR-031 A4 section 4): whether people may sign in through it now, the spending of a test ticket and the
// record of a passed test. A nil State in OIDCOptions is a provider that is always on and cannot be tested (the L1 tests).
type LoginStateGate interface {
	// SignIn is true when the provider is on for exactly the configured settings and the reset's mark does not stand. An unreadable state is false.
	SignIn() bool
	// Ticket spends the test ticket a shell asked for; an error means the test route is refused.
	Ticket(ticket string) error
	// Tested records a passed test: sub is the subject of the ID token. An error means it was not recorded (the subject is nobody's, or the file cannot be written).
	Tested(sub string) error
	// ProxyClosed is true when console.login is `oidc` and the provider is on for the configured settings: then, and only then, the forward-auth path is not a way in. An unreadable state
	// is false: a gate that cannot read its state keeps the proxy path open, so that the way back in is never closed by a broken file.
	ProxyClosed() bool
}

// LoginState is the file-backed LoginStateGate of one provider.
type LoginState struct {
	Store    *loginstate.Store
	Provider config.ConsoleLoginProvider
	Mode     string // console.login
	Host     string // the login host: the first of console.hosts
}

// LoginSettings is what a state is reached for: the provider's settings and the host the flow runs on (the first of console.hosts, which is in the redirect URI), so that moving the
// console to another host returns the provider to draft like any other change of it (FIX-2197, R2199 P3). The secret's VALUE at the same path is not part of it: it is a file the
// operator may rotate without a change of the provider, and the test the operator makes after a rotation is the proof.
func LoginSettings(p config.ConsoleLoginProvider, host string) loginstate.Settings {
	h := sha256.Sum256([]byte(p.Digest() + "\x00host\x00" + host))
	return loginstate.Settings{Digest: hex.EncodeToString(h[:]), Identities: p.Subs()}
}

func (s *LoginState) settings() loginstate.Settings { return LoginSettings(s.Provider, s.Host) }

// SignIn implements LoginStateGate.
func (s *LoginState) SignIn() bool {
	r, err := s.Store.ReadCached() // one Lstat per request; the file is read again only when it changed (LOGIN-L2b)
	return err == nil && loginstate.SignIn(r, s.settings())
}

// ProxyClosed implements LoginStateGate.
func (s *LoginState) ProxyClosed() bool {
	if s.Mode != "oidc" {
		return false
	}
	r, err := s.Store.ReadCached() // one Lstat per request; the file is read again only when it changed (LOGIN-L2b)
	return err == nil && loginstate.SignIn(r, s.settings())
}

// Ticket implements LoginStateGate.
func (s *LoginState) Ticket(t string) error { return s.Store.TakeTicket(t) }

// Tested implements LoginStateGate.
func (s *LoginState) Tested(sub string) error { return s.Store.Test(s.settings(), sub) }

// CheckWayIn is the start refusal and the check of `cirak config check` for the last way in: with `console.login=oidc` the forward-auth path is closed, so the provider must be on for the
// configured settings with a tested identity, unless the reset's mark stands (it reads the mode as proxy). It reads the state file; an unreadable one is refused for `oidc` and never read as on.
//
// With `console.login` both or oidc it also checks the PLACE of the state file (LOGIN-L2b): the directory chain like the gate secret's, and the file's owner (`loginstate.CheckPlace`). A person
// who can write into the directory could otherwise put a file of their own there, and an `oidc` gate would take it for the operator's.
func CheckWayIn(c Config, serviceUID uint32) error {
	if c.Login != "both" && c.Login != "oidc" {
		return nil
	}
	if c.LoginStateFile != "" {
		if err := (&loginstate.Store{Path: c.LoginStateFile}).CheckPlace(serviceUID); err != nil {
			return errors.New("console.login_state_file: " + err.Error() + ": it must lie in a directory chain that only root and the service user can change; after fixing it do not trust the state until `cirak console login reset` has replaced it")
		}
	}
	if c.Login != "oidc" {
		return nil
	}
	if len(c.Providers) != 1 || c.LoginStateFile == "" || len(c.Hosts) == 0 {
		return errors.New("console.login=oidc needs one provider in console.login_providers and console.login_state_file")
	}
	st := &loginstate.Store{Path: c.LoginStateFile}
	r, err := st.Read()
	if err != nil {
		return errors.New("console.login=oidc: the login state file cannot be read (" + err.Error() + "): the gate does not start with the forward-auth path closed and no way in; run `cirak console login reset`")
	}
	p := c.Providers[0]
	if err := loginstate.WayIn(c.Login, r, LoginSettings(p, c.Hosts[0]), true); err != nil {
		return errors.New("console.login=oidc would leave no way in (" + err.Error() + "): the provider must be on, for these settings, with a tested identity; `cirak console login reset` makes the forward-auth path the way in again")
	}
	return nil
}
