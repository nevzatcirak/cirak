package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/console/loginstate"
)

// LOGIN-L2 (ADR-031 Amendment A4 section 4, D144): `cirak console login` is what a person with a shell does to the state of the console's OIDC provider, as the service user: a shell is the
// second factor of these changes (D144, DQ-OIDC-4). It reads the same effective configuration as `cirak console serve` and writes only console.login_state_file. It prints closed words and
// the one ticket of `test`; never a secret, a token or a provider's text.

const consoleLoginUsage = `usage: cirak console login status [--config path]
       cirak console login test   [--config path]   a one-time link that tests the provider with a real login
       cirak console login on     [--config path]   turn the provider on (needs a test of these settings, at most ten minutes old)
       cirak console login off    [--config path]   turn the provider off (refused when it would leave no way in)
       cirak console login code   [--config path]   a one-time code the console page asks for before it saves the provider's settings, turns the provider on or links a login
       cirak console login reset  [--config path]   the way back in: console.login is read as proxy, the provider is draft, the identities are kept
`

// what a person with a shell must know before they press Enter (GUARDS, task #2327): a console that is running reads the state file at each request, so these commands act on it at once, with no restart and
// no question; and a provider turned off or reset ends the sessions that were made through it.
const (
	consoleAppliesNow = "A running console applies this at its next request."
	consoleSignsOut   = "Everyone who is signed in through the provider is signed out then."
)

func runConsoleLogin(args []string, d consoleDeps) int {
	if len(args) == 0 {
		fmt.Fprint(d.stderr, consoleLoginUsage)
		return 2
	}
	sub := args[0]
	if sub != "status" && sub != "test" && sub != "on" && sub != "off" && sub != "reset" && sub != "code" {
		fmt.Fprint(d.stderr, consoleLoginUsage)
		return 2
	}
	fs := flag.NewFlagSet("console login "+sub, flag.ContinueOnError)
	fs.SetOutput(d.stderr)
	fs.Usage = func() { fmt.Fprint(d.stderr, consoleLoginUsage) }
	cfgPath := fs.String("config", "", "path of the config file (it must exist)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprint(d.stderr, consoleLoginUsage)
		return 2
	}
	loaded, err := loadEffective(serveFlags{config: *cfgPath}, d.env, d.uid, d.home)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console login: %v\n", err)
		return 1
	}
	cfg, err := console.ConfigFromEnv(loaded.res.Get)
	if err != nil {
		fmt.Fprintf(d.stderr, "cirak console login: %v\n", err)
		return 1
	}
	if cfg.LoginStateFile == "" {
		fmt.Fprintln(d.stderr, "cirak console login: console.login_state_file is not set; the provider has no state to change")
		return 1
	}
	if sub != "status" && d.uid == 0 { // a state file written by root cannot be read by the service user: the gate would then keep the forward-auth path open and refuse to start
		fmt.Fprintln(d.stderr, "cirak console login: run it as the service user, not as root")
		return 1
	}
	st := &loginstate.Store{Path: cfg.LoginStateFile}
	// audited reports a command in `<state file>.audit` (D144, FIX-2197); a line that cannot be written is said and never stops the way back in
	audited := func(action string, err error) {
		out := loginstate.OutcomeDone
		if err != nil {
			out = loginstate.OutcomeRefused
		}
		if aerr := st.Audit(action, out, err, int(d.uid)); aerr != nil {
			fmt.Fprintf(d.stderr, "cirak console login: WARNING: the audit line could not be written (%v)\n", aerr)
		}
	}
	if sub == "reset" { // the way back in needs nothing else: no provider, no host, not even a readable file
		err := st.Reset()
		audited(loginstate.ActionReset, err)
		if err != nil {
			fmt.Fprintf(d.stderr, "cirak console login: reset: %v\n", err)
			return 1
		}
		fmt.Fprintln(d.stdout, "console login reset: console.login is read as proxy, every provider is draft, the identities are kept; the forward-auth path is the way in. Restart is not needed. "+consoleAppliesNow+" "+consoleSignsOut)
		return 0
	}
	if len(cfg.Providers) != 1 {
		fmt.Fprintln(d.stderr, "cirak console login: the provider is not set: console.login_providers must hold exactly one provider, or console.login_settings_file must hold the settings written from the Sign-in page")
		return 1
	}
	p := cfg.Providers[0]
	if len(cfg.Hosts) == 0 {
		fmt.Fprintln(d.stderr, "cirak console login: console.hosts is empty")
		return 1
	}
	rec, rerr := st.Read()
	if rerr != nil && sub != "status" {
		fmt.Fprintf(d.stderr, "cirak console login %s: refused: %v\n", sub, rerr)
		return 1
	}
	set := console.LoginSettings(console.EffectiveProvider(p, rec.Linked), cfg.Hosts[0]) // the configured identities and the ones the console linked (LOGIN-L2b-2)
	fail := func(err error) int {
		fmt.Fprintf(d.stderr, "cirak console login %s: refused: %v\n", sub, err)
		return 1
	}
	switch sub {
	case "status":
		// the place first (FIX-2226): a link, a FIFO or a foreign file says why, instead of only `login_state_file`; only for the modes that use the file
		placeLine := ""
		if cfg.Login == "both" || cfg.Login == "oidc" {
			if perr := st.CheckPlace(d.uid); perr != nil {
				placeLine = fmt.Sprintf("place: REFUSED (%v)\n", perr)
			} else {
				placeLine = "place: ok\n"
			}
		}
		r, err := st.Read()
		if err != nil {
			fmt.Fprint(d.stdout, placeLine)
			return fail(err)
		}
		fmt.Fprintf(d.stdout, "configured mode: %s\nread as: %s\nprovider state: %s\nsign-in: %t\n", orProxy(cfg.Login), loginstate.ReadAs(cfg.Login, r), loginstate.Effective(r, set), loginstate.SignIn(r, set))
		fmt.Fprint(d.stdout, placeLine)
		if len(r.Linked) > 0 { // the subjects the console linked, as hashes: never the subject (FIX-2234)
			var hs []string
			for _, l := range r.Linked {
				hs = append(hs, loginstate.SubHash(p.Issuer, l))
			}
			fmt.Fprintf(d.stdout, "linked identities (%d): %s\n", len(hs), strings.Join(hs, " "))
		}
		if !r.TestedAt.IsZero() && loginstate.Effective(r, set) != loginstate.Draft {
			fmt.Fprintf(d.stdout, "last test: %s (%s ago)\n", r.TestedAt.Format(time.RFC3339), time.Since(r.TestedAt).Round(time.Second))
		}
		if r.Forced {
			fmt.Fprintf(d.stdout, "reset mark: set %s; `cirak console login on` after a test ends it\n", r.ResetAt.Format(time.RFC3339))
		}
		return 0
	case "test":
		if cfg.Login != "both" && cfg.Login != "oidc" {
			return fail(errors.New("console.login must be both or oidc"))
		}
		if len(cfg.Hosts) == 0 {
			return fail(errors.New("console.hosts is empty"))
		}
		tk, err := st.NewTicket()
		audited(loginstate.ActionTicket, err)
		if err != nil {
			return fail(err)
		}
		u := url.URL{Scheme: "https", Host: cfg.Hosts[0], Path: "/login/oidc/test", RawQuery: url.Values{"ticket": {tk}}.Encode()}
		fmt.Fprintf(d.stdout, "Open this link in a browser within %d minutes and sign in as one of the identities of the provider; it works once:\n%s\n", int(loginstate.TicketFor/time.Minute), u.String())
		return 0
	case "code":
		if cfg.Login != "both" && cfg.Login != "oidc" {
			return fail(errors.New("console.login must be both or oidc"))
		}
		c, err := st.NewCode()
		audited(loginstate.ActionCode, err)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(d.stdout, "Type this code on the console's login page within %d minutes; it works once, for one change (saving the provider's settings, turning the provider on, or linking a login):\n%s\n", int(loginstate.CodeFor/time.Minute), c)
		return 0
	case "on":
		err := st.On(set)
		audited(loginstate.ActionOn, err)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(d.stdout, "the provider is on. "+consoleAppliesNow)
		return 0
	case "off":
		err := st.Off(cfg.Login, set)
		audited(loginstate.ActionOff, err)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(d.stdout, "the provider is off. "+consoleAppliesNow+" "+consoleSignsOut)
		return 0
	}
	return 2
}

func orProxy(m string) string {
	if m == "" {
		return "proxy"
	}
	return m
}
