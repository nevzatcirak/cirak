package main

// LOGIN-L2b-page (D161 item 4): the Bridge's read of the console's login for the Sign-in page. It reads the same configuration the console reads and the state file, and tells the page what
// it needs in closed words: the keys that are missing, the provider's state, the linked sign-ins as hashes (never a subject), whether the login socket is on. It writes nothing and holds no secret.

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/console/loginsettings"
	"github.com/nevzatcirak/cirak/internal/console/loginstate"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

type loginPage struct {
	env      func(string) string
	readOnly bool
	now      func() time.Time
}

func loginPageSource(env func(string) string, readOnly bool) dashboard.LoginPageSource {
	return &loginPage{env: env, readOnly: readOnly, now: time.Now}
}

func (p *loginPage) mode() string {
	switch m := p.env(console.EnvLogin); m {
	case "both", "oidc":
		return m
	}
	return "proxy"
}

// InMenu implements dashboard.LoginPageSource: the login is configured, or its socket is set.
func (p *loginPage) InMenu() bool { return p.mode() != "proxy" || p.env(console.EnvLoginSocket) != "" }

// missing names the keys the page needs and the environment lacks, exactly.
func (p *loginPage) missing() []string {
	var out []string
	if p.mode() == "proxy" {
		out = append(out, "console.login")
	}
	if p.env(console.EnvLoginProviders) == "" && p.env(console.EnvLoginSettingsFile) == "" { // either source names the provider (LOGIN-L2b-3)
		out = append(out, "console.login_providers")
	}
	if p.env(console.EnvLoginStateFile) == "" {
		out = append(out, "console.login_state_file")
	}
	if p.env(console.EnvHosts) == "" {
		out = append(out, "console.hosts")
	}
	return out
}

// LoginPage implements dashboard.LoginPageSource.
func (p *loginPage) LoginPage(_ context.Context) (dashboard.LoginPageModel, error) {
	m := dashboard.LoginPageModel{Mode: p.mode(), ReadAs: p.mode(), TestAgeSeconds: -1, SocketOn: p.env(console.EnvLoginSocket) != "" && !p.readOnly}
	if miss := p.missing(); len(miss) > 0 {
		m.Missing = miss
		return m, nil
	}
	cfg, err := console.ConfigFromEnv(p.env)
	if errors.Is(err, loginsettings.ErrTwoSources) {
		m.Problem, m.TwoSources = true, true
		return m, nil
	}
	fromFile := err == nil && cfg.LoginSettingsFile != "" && !cfg.ProvidersFromKey
	m.SettingsOn = fromFile && m.SocketOn
	if fromFile && len(cfg.Providers) == 0 && cfg.Login == "both" && len(cfg.Hosts) > 0 && cfg.LoginStateFile != "" { // the first setup: no settings written yet
		m.Setup, m.Mode, m.ReadAs = true, "both", "both"
		m.RedirectURI = "https://" + cfg.Hosts[0] + "/login/oidc/callback"
		return m, nil
	}
	if err != nil || len(cfg.Providers) != 1 || len(cfg.Hosts) == 0 || cfg.LoginStateFile == "" {
		m.Problem = true // the keys are there but the configuration is not valid: the console says why when it starts
		return m, nil
	}
	pr := cfg.Providers[0]
	m.RedirectURI = "https://" + cfg.Hosts[0] + "/login/oidc/callback"
	m.HasSettings = fromFile
	if refuse, _ := issuerAddressProblem(pr.Issuer, cfg.AllowPrivate(), nil); refuse { // a literal or a number the console will not call; a name is judged when it is dialed
		m.Reason = config.ReasonProviderAddress
	}
	if fromFile {
		m.ClientID = pr.ClientID
	}
	if u, err := url.Parse(pr.Issuer); err == nil {
		m.Issuer = u.Host
	}
	st := &loginstate.Store{Path: cfg.LoginStateFile}
	rec, err := st.Read()
	if err != nil {
		m.Problem = true
		return m, nil
	}
	set := console.LoginSettings(console.EffectiveProvider(pr, rec.Linked), cfg.Hosts[0])
	m.State, m.SignIn, m.ReadAs, m.Forced = loginstate.Effective(rec, set), loginstate.SignIn(rec, set), loginstate.ReadAs(cfg.Login, rec), rec.Forced
	if !rec.TestedAt.IsZero() && m.State != loginstate.Draft {
		age := p.now().Sub(rec.TestedAt)
		if age < 0 {
			age = 0
		}
		m.TestAgeSeconds = int(age / time.Second)
		m.TestGood = m.State == loginstate.Tested && age <= loginstate.TestedFor
	}
	for _, l := range rec.Linked {
		m.Linked = append(m.Linked, loginstate.SubHash(pr.Issuer, l))
	}
	m.LinkRoom = cfg.Login == "both" && len(rec.Linked) < loginstate.MaxLinked && len(pr.Identities)+len(rec.Linked) < config.MaxLoginIdentities
	m.Mode = orProxy(cfg.Login)
	return m, nil
}
