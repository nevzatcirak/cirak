package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"net/http"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// LOGIN-L2b-page (D161 item 4): the page of the sign-in provider. It READS the state of the console's login (a read-only source: the mode, the provider's state, the linked sign-ins as hashes, whether
// the login socket is on) and says it in plain words, with the one next step as one button. Every change is the page script's POST to the console gate (`/login/test`, `/login/on`, `/login/off`,
// `/login/link`, `/login/link/confirm`, `/login/unlink/{id}`); the gate and the Bridge check everything again. The page edits no setting of the provider (L2b-3), prints no subject, no token and no
// secret, and a code from a shell is typed into a field and sent once; it is never shown.

// LoginPageModel is what a source tells of the console's login. The source decides what is missing; the page only says it.
type LoginPageModel struct {
	// Missing are the exact configuration keys that are not set (for example "console.login_providers"); with any, the page says so and offers nothing. The source gives closed key names.
	Missing []string
	// Mode is console.login as configured: "proxy", "both" or "oidc". ReadAs is what the state file makes it today ("proxy" after a reset).
	Mode, ReadAs string
	// State is the provider's state for the settings in force: "draft", "tested" or "on". SignIn says people can sign in with the provider now.
	State  string
	SignIn bool
	// Issuer is the host of the provider's issuer URL (never the whole URL).
	Issuer string
	// TestAgeSeconds is how long ago the last test passed (-1: none or for other settings); TestGood says it is still good for turning the provider on.
	TestAgeSeconds int
	TestGood       bool
	// Forced says a reset is in force: the provider is read as off until it is turned on again.
	Forced bool
	// Linked are the hashes (twelve hex digits) of the sign-ins the console linked; LinkRoom says another one may be linked (the mode is both and the identities are below four).
	Linked   []string
	LinkRoom bool
	// SocketOn says console.login_socket is set and the Bridge opened it: the buttons exist only then.
	SocketOn bool
	// SettingsOn says the provider's settings can be entered here: console.login_settings_file is the source (console.login_providers is not set) and the socket is on. HasSettings says the
	// settings file exists (so its secret is kept when the field is left empty); Setup says there is no provider yet; ClientID is the client's public identifier. TwoSources says both
	// sources are set (the console does not start with that).
	SettingsOn, HasSettings, Setup, TwoSources bool
	// Reason is the closed word of why the provider cannot work as configured, "" when none is known: "provider_address" says its address is one the console does not call (a private,
	// loopback or link-local address, or a number written as a host). A name that resolves to such an address is not known here: the journal says it when the console dials.
	Reason string
	// RedirectURI is the address to register at the provider as the client's redirect address: https://<first console host>/login/oidc/callback ("" when no host is known).
	RedirectURI string
	ClientID    string
	// Problem says the state could not be read (its place, its owner, its contents): the page offers no change.
	Problem bool
}

// LoginPageSource is the read-only reader of the sign-in page. Its method set is one read and one question.
type LoginPageSource interface {
	LoginPage(ctx context.Context) (LoginPageModel, error)
	// InMenu says the main menu has a Sign-in item (the console's login is configured or its socket is set).
	InMenu() bool
}

const (
	signinRoute = "/signin"
	maxLinked   = 3
)

const signinCmd = "cirak console login code"

type signinView struct {
	topBar
	Title string
	// Missing is the "not set up" card: the keys, exactly.
	Missing []string
	// the state, in words
	Guard            string
	Headline, Detail string
	Issuer           string
	// the one next step
	Next        string // "", "test", "on", "off"
	NextLabel   string
	NextWhy     string
	NeedsCode   bool
	Cmd, Why    string
	FormOn      bool
	NoSocket    bool
	Problem     bool
	Linked      []signinLinked
	LinkRoom    bool
	LinkText    string
	ConfirmTxt  string
	Mode        string
	Script      bool
	Reason      string
	RedirectURI string
	// the settings card (LOGIN-L2b-3)
	SettingsForm bool
	HasSettings  bool
	ClientID     string
	SettingsText string
	LimitsText   string
	RestartText  string
}

type signinLinked struct{ Hash string }

func signinViewOf(m LoginPageModel, tb topBar) *signinView {
	l := tb.Lang
	v := &signinView{topBar: tb, Guard: signinGuardText(m, l), Title: l.T("si.pagetitle"), Cmd: signinCmd, Why: l.T("si.why"), Mode: m.Mode, Issuer: capText(m.Issuer, 80)}
	if len(m.Missing) > 0 {
		for _, k := range m.Missing {
			if len(v.Missing) < 8 && keyNameOK(k) {
				v.Missing = append(v.Missing, k)
			}
		}
		v.Headline, v.Detail = l.T("si.missing.h"), l.T("si.missing.d")
		return v
	}
	v.Problem = m.Problem
	v.RedirectURI = capText(m.RedirectURI, 200)
	v.FormOn = m.SocketOn && !m.Problem
	v.NoSocket = !m.SocketOn
	if m.Reason == "provider_address" {
		v.Reason = l.T("si.address")
	}
	v.SettingsForm, v.HasSettings, v.ClientID = m.SettingsOn && v.FormOn, m.HasSettings, capText(m.ClientID, 130)
	v.SettingsText, v.LimitsText, v.RestartText = l.T("si.settings.text"), l.T("si.limits"), l.T("si.restart")
	switch {
	case m.TwoSources:
		v.Headline, v.Detail = l.T("si.two.h"), l.T("si.two.d")
	case m.Setup:
		v.Headline, v.Detail = l.T("si.setup.h"), l.T("si.setup.d")
	case m.Problem:
		v.Headline, v.Detail = l.T("si.problem.h"), l.T("si.problem.d")
	case m.Forced:
		v.Headline, v.Detail = l.T("si.forced.h"), l.T("si.forced.d")
	case m.State == "on" && m.ReadAs == "oidc":
		v.Headline, v.Detail = l.T("si.onlyway.h"), l.T("si.onlyway.d")
	case m.State == "on":
		v.Headline, v.Detail = l.T("si.on.h"), l.T("si.on.d")
	case m.State == "tested" && m.TestGood:
		v.Headline, v.Detail = l.T("si.tested.h"), l.T("si.tested.d", ageText(m.TestAgeSeconds, l))
	case m.State == "tested":
		v.Headline, v.Detail = l.T("si.old.h"), l.T("si.old.d")
	default:
		v.Headline, v.Detail = l.T("si.draft.h"), l.T("si.draft.d")
	}
	if v.FormOn {
		switch {
		case m.Forced || m.State == "draft" || (m.State == "tested" && !m.TestGood):
			v.Next, v.NextLabel = "test", l.T("si.next.test")
			v.NextWhy = l.T("si.next.test.why")
		case m.State == "tested":
			v.Next, v.NextLabel, v.NeedsCode = "on", l.T("si.next.on"), true
		case m.State == "on":
			v.Next, v.NextLabel = "off", l.T("si.next.off")
		}
	}
	n := 0
	for _, h := range m.Linked {
		if n < maxLinked && hexHash12(h) {
			n++
			v.Linked = append(v.Linked, signinLinked{Hash: h})
		}
	}
	v.LinkRoom = m.LinkRoom && v.FormOn && m.Mode == "both" && !m.Forced
	v.LinkText = l.T("si.link.text")
	v.ConfirmTxt = l.T("si.confirm.text")
	v.Script = v.FormOn
	return v
}

// signinGuardText says who guards the console now (CONSOLE-LIVE-27, item 2), before the page speaks of the provider's keys: without a login of its own the proxy in front of the console is the
// guard, and that is the usual way in, never "open to everyone".
func signinGuardText(m LoginPageModel, l i18n.Lang) string {
	switch {
	case m.Problem:
		return l.T("si.guard.problem")
	case m.SignIn && m.ReadAs == "oidc":
		return l.T("si.guard.oidc")
	case m.SignIn:
		return l.T("si.guard.both")
	}
	return l.T("si.guard.proxy")
}

func hexHash12(s string) bool {
	if len(s) != 12 {
		return false
	}
	for i := 0; i < 12; i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// keyNameOK accepts the dotted configuration key names the source names (lower-case words and dots, and underscores).
func keyNameOK(s string) bool {
	if s == "" || len(s) > 48 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c == '.' || c == '_') {
			return false
		}
	}
	return true
}

func ageText(sec int, l i18n.Lang) string {
	switch {
	case sec < 0:
		return l.T("si.age.now")
	case sec < 60:
		return l.T("si.age.s", sec)
	}
	return l.T("si.age.m", sec/60)
}

func (d *dash) signinHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.signin == nil {
			http.NotFound(w, r)
			return
		}
		tb := d.topBarIn(r.Context(), "signin", signinRoute)
		status := http.StatusOK
		m, err := d.signin.LoginPage(r.Context())
		if err != nil {
			m = LoginPageModel{Problem: true, SocketOn: false, Mode: "proxy"}
			status = http.StatusServiceUnavailable
		}
		v := signinViewOf(m, tb)
		var buf bytes.Buffer
		if e := signinTemplate.Execute(&buf, v); e != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	})
}

var signinTemplate = template.Must(template.New("signin").Funcs(langFuncs).Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
<link rel="stylesheet" href="/look.css">
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + sideOpen + `<main id="content" tabindex="-1" class="wrap">
<section aria-labelledby="h-main" class="cards">
<h1 id="h-main">{{t .Lang "si.title"}}</h1>
<div class="card" id="si-guard">
<h2>{{t .Lang "si.guard.h"}}</h2>
<p>{{.Guard}}</p>
</div>
<div class="card" id="si-state">
<h2>{{.Headline}}</h2>
<p>{{.Detail}}</p>
{{if .Issuer}}<p class="label">{{t .Lang "si.provider"}} <code>{{.Issuer}}</code></p>
{{end}}{{if .RedirectURI}}<p class="label">{{t .Lang "si.redirect"}} <code id="si-redirect">{{.RedirectURI}}</code></p>
{{end}}{{if .Reason}}<p class="label" id="si-reason">{{.Reason}}</p>
{{end}}{{if .Missing}}<ul id="si-missing">
{{range .Missing}}<li><code>{{.}}</code></li>
{{end}}</ul>
{{end}}</div>
{{if not .Missing}}{{if .SettingsForm}}<div class="card" id="si-settings">
<h2>{{t .Lang "si.settings.h"}}</h2>
<details class="rest"><summary>{{t .Lang "si.settings.how"}}</summary><p class="label">{{.SettingsText}}</p>
<p class="label">{{.LimitsText}}</p>
<p class="label">{{.RestartText}}</p></details>
{{if .ClientID}}<p class="label">{{t .Lang "si.client.now"}} <code>{{.ClientID}}</code>{{if .HasSettings}}{{t .Lang "si.secret.kept"}}{{end}}</p>
{{end}}<form id="si-settings-form" class="pform" action="/login/settings" method="post">
<fieldset>
<legend>{{t .Lang "si.save.h"}}</legend>
<div class="field"><label for="si-issuer">{{t .Lang "si.issuer"}}</label><input id="si-issuer" type="url" autocomplete="off" spellcheck="false" maxlength="256" class="input"></div>
<div class="field"><label for="si-client">{{t .Lang "si.clientid"}}</label><input id="si-client" type="text" autocomplete="off" spellcheck="false" maxlength="128" class="input"></div>
<div class="field"><label for="si-secret">{{t .Lang "si.clientsecret"}}{{if .HasSettings}}{{t .Lang "si.secret.keep"}}{{end}}</label><input id="si-secret" type="password" autocomplete="new-password" spellcheck="false" maxlength="256" class="input"></div>
<div class="field"><label for="si-sub">{{with tsplit .Lang "si.sub"}}{{index . 0}}<code>sub</code>{{index . 1}}{{end}}</label><input id="si-sub" type="text" autocomplete="off" spellcheck="false" maxlength="255" class="input"></div>
<div class="field"><label for="si-name">{{t .Lang "si.name"}}</label><input id="si-name" type="text" autocomplete="off" spellcheck="false" maxlength="39" class="input"></div>
<p class="label">{{.Why}}</p>
<p><code class="cmd">{{.Cmd}}</code></p>
<div class="field"><label for="si-set-code">{{t .Lang "si.code"}}</label><input id="si-set-code" type="text" autocomplete="off" spellcheck="false" maxlength="20" class="input"></div>
<p><button class="btn btn--primary" type="submit" id="si-set-go" hidden>{{t .Lang "si.save.h"}}</button></p>
</fieldset>
</form>
</div>
{{end}}{{if .NoSocket}}<div class="card" id="si-nosocket">
<p>{{t .Lang "si.nosocket"}}</p>
<details class="rest"><summary>{{t .Lang "si.nosocket.how"}}</summary><p class="label">{{with tsplit .Lang "si.nosocket.key"}}{{index . 0}}<code>console.login_socket</code>{{index . 1}}{{end}}</p></details>
</div>
{{end}}{{if .Next}}<div class="card" id="si-next">
<h2>{{t .Lang "si.next.h"}}</h2>
{{if .NextWhy}}<p class="label">{{.NextWhy}}</p>
{{end}}<form id="si-form" class="pform" action="/login/{{.Next}}" method="post" data-step="{{.Next}}">
<fieldset>
<legend>{{.NextLabel}}</legend>
{{if .NeedsCode}}<p class="label">{{.Why}}</p>
<p><code class="cmd" id="si-cmd">{{.Cmd}}</code></p>
<div class="field"><label for="si-code">{{t .Lang "si.code"}}</label><input id="si-code" name="code" type="text" inputmode="text" autocomplete="off" spellcheck="false" maxlength="20" class="input"></div>
{{end}}<p><button class="btn btn--primary" type="submit" id="si-go" hidden>{{.NextLabel}}</button></p>
</fieldset>
</form>
</div>
{{end}}<div class="card" id="si-linked">
<h2>{{t .Lang "si.linked.h"}}</h2>
{{if .Linked}}<p class="label">{{t .Lang "si.linked.text"}}{{if .FormOn}}{{t .Lang "si.linked.unlink"}}{{end}}</p>
<ul>
{{range $i, $l := .Linked}}<li><code>{{$l.Hash}}</code>{{if $.FormOn}} <button class="btn" type="button" id="si-unlink-{{$i}}" data-hash="{{$l.Hash}}" hidden>{{t $.Lang "si.unlink"}}</button>{{end}}</li>
{{end}}</ul>
{{else}}<p class="label">{{t .Lang "si.linked.none"}}</p>
{{end}}{{if .LinkRoom}}<form id="si-link-form" class="pform" action="/login/link" method="post">
<fieldset>
<legend>{{t .Lang "si.link.h"}}</legend>
<p class="label">{{.LinkText}}</p>
<p class="label">{{.Why}}</p>
<p><code class="cmd">{{.Cmd}}</code></p>
<div class="field"><label for="si-link-code">{{t .Lang "si.code"}}</label><input id="si-link-code" name="code" type="text" inputmode="text" autocomplete="off" spellcheck="false" maxlength="20" class="input"></div>
<p><button class="btn btn--primary" type="submit" id="si-link-go" hidden>{{t .Lang "si.link.go"}}</button></p>
</fieldset>
</form>
<form id="si-confirm-form" class="pform" action="/login/link/confirm" method="post">
<fieldset>
<legend>{{t .Lang "si.confirm.h"}}</legend>
<p class="label">{{.ConfirmTxt}}</p>
<p><button class="btn" type="submit" id="si-confirm-go" hidden>{{t .Lang "si.confirm.go"}}</button></p>
</fieldset>
</form>
{{end}}</div>
{{if .FormOn}}<p class="label" id="si-result" role="status" aria-live="polite"></p>
<noscript><p class="label">{{t .Lang "si.noscript"}}</p></noscript>
{{end}}{{end}}</section>
</main>` + sideClose + `
{{if .Script}}<script src="/` + scriptSignin + `"></script>
{{end}}</body>
</html>`))
