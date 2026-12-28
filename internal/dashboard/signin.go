package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"strconv"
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

const (
	signinWhyCode = "Turning the sign-in on, or linking another one, is the act of a person at the host. In a shell on the host, as the service user, run the command below: it prints a code that works once, for ten minutes. This is why: the page is reached through the GitHub sign-in or through the provider itself, and neither proves that a person with a shell is at the other end."
	signinCmd     = "cirak console login code"
)

type signinView struct {
	topBar
	Title string
	// Missing is the "not set up" card: the keys, exactly.
	Missing []string
	// the state, in words
	Headline, Detail string
	Issuer           string
	// the one next step
	Next       string // "", "test", "on", "off"
	NextLabel  string
	NextWhy    string
	NeedsCode  bool
	Cmd, Why   string
	FormOn     bool
	NoSocket   bool
	Problem    bool
	Linked     []signinLinked
	LinkRoom   bool
	LinkText   string
	ConfirmTxt string
	Mode       string
	Script     bool
}

type signinLinked struct{ Hash string }

func signinViewOf(m LoginPageModel, tb topBar) *signinView {
	v := &signinView{topBar: tb, Title: "Sign-in - Cirak", Cmd: signinCmd, Why: signinWhyCode, Mode: m.Mode, Issuer: capText(m.Issuer, 80)}
	if len(m.Missing) > 0 {
		for _, k := range m.Missing {
			if len(v.Missing) < 8 && keyNameOK(k) {
				v.Missing = append(v.Missing, k)
			}
		}
		v.Headline = "The sign-in with a provider is not set up on this console."
		v.Detail = "Set these keys (in the Bridge's environment file or its config; the console reads the same ones), then restart the Bridge and the console. Nothing is shown here until they are set."
		return v
	}
	v.Problem = m.Problem
	v.FormOn = m.SocketOn && !m.Problem
	v.NoSocket = !m.SocketOn
	switch {
	case m.Problem:
		v.Headline = "The state of the sign-in could not be read just now."
		v.Detail = "Its file may be a link, owned by someone else or damaged. Nothing was changed, and nothing can be changed from here until it is readable. `cirak console login status` on the host says why."
	case m.Forced:
		v.Headline = "The sign-in with the provider is off since a reset."
		v.Detail = "People sign in through the GitHub path (forward-auth) only. Test the provider again, then turn it on, to end the reset."
	case m.State == "on" && m.ReadAs == "oidc":
		v.Headline = "The sign-in with the provider is on, and it is the only way in."
		v.Detail = "The GitHub path is closed. Turning the provider off would leave no way in, so the console refuses it."
	case m.State == "on":
		v.Headline = "The sign-in with the provider is on, beside the GitHub path."
		v.Detail = "People may sign in with either. Turning it off changes nothing for the GitHub path."
	case m.State == "tested" && m.TestGood:
		v.Headline = "The provider is tested and ready to be turned on."
		v.Detail = "A real sign-in at the provider matched one of your identities, " + ageText(m.TestAgeSeconds) + ". A test stays good for ten minutes."
	case m.State == "tested":
		v.Headline = "The test of the provider is older than ten minutes."
		v.Detail = "Test again: a setting cannot be turned on from an old test."
	default:
		v.Headline = "The provider is saved but not tested: nobody can sign in with it yet."
		v.Detail = "A test is a real sign-in at the provider. It changes nothing a person can sign in with."
	}
	if v.FormOn {
		switch {
		case m.Forced || m.State == "draft" || (m.State == "tested" && !m.TestGood):
			v.Next, v.NextLabel = "test", "Test the sign-in"
			v.NextWhy = "You are sent to the provider to sign in, and back here."
		case m.State == "tested":
			v.Next, v.NextLabel, v.NeedsCode = "on", "Turn the sign-in on", true
		case m.State == "on":
			v.Next, v.NextLabel = "off", "Turn the sign-in off"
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
	v.LinkText = "Link another sign-in of yours at the same provider: you sign in there once more, fresh, and the console adds that identity after you confirm it here. The provider then needs a new test. Do this from the console's login host (the first of its hosts): from any other host the link cannot finish and the code is spent for nothing."
	v.ConfirmTxt = "After the provider sent you back and said \"Nothing is linked yet\", press this in the same browser, within ten minutes. If you did not just sign in at the provider to link, it only says there is nothing to confirm."
	v.Script = v.FormOn
	return v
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

func ageText(sec int) string {
	switch {
	case sec < 0:
		return "just now"
	case sec < 60:
		return strconv.Itoa(sec) + " seconds ago"
	}
	return strconv.Itoa(sec/60) + " minutes ago"
}

func (d *dash) signinHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.signin == nil {
			http.NotFound(w, r)
			return
		}
		tb := d.topBarFor(r.Context(), "signin")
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

var signinTemplate = template.Must(template.New("signin").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
</head>
<body>
<a class="skip" href="#content">Skip to content</a>
` + siteHeader + `<main id="content" tabindex="-1" class="wrap">
<section aria-labelledby="h-main" class="cards">
<h1 id="h-main">Sign-in</h1>
<div class="card" id="si-state">
<h2>{{.Headline}}</h2>
<p>{{.Detail}}</p>
{{if .Issuer}}<p class="label">Provider: <code>{{.Issuer}}</code></p>
{{end}}{{if .Missing}}<ul id="si-missing">
{{range .Missing}}<li><code>{{.}}</code></li>
{{end}}</ul>
{{end}}</div>
{{if not .Missing}}{{if .NoSocket}}<div class="card" id="si-nosocket">
<p>The buttons of this page are off: <code>console.login_socket</code> is not set, so the console cannot write the sign-in's state. Set it to an absolute path of its own (no other socket's), restart the Bridge and the console, and they appear. Everything on the page is read-only until then.</p>
</div>
{{end}}{{if .Next}}<div class="card" id="si-next">
<h2>Next step</h2>
{{if .NextWhy}}<p class="label">{{.NextWhy}}</p>
{{end}}<form id="si-form" class="pform" action="/login/{{.Next}}" method="post" data-step="{{.Next}}">
<fieldset>
<legend>{{.NextLabel}}</legend>
{{if .NeedsCode}}<p class="label">{{.Why}}</p>
<p><code class="cmd" id="si-cmd">{{.Cmd}}</code></p>
<div class="field"><label for="si-code">The code it printed</label><input id="si-code" name="code" type="text" inputmode="text" autocomplete="off" spellcheck="false" maxlength="20" class="input"></div>
{{end}}<p><button class="btn btn--primary" type="submit" id="si-go" hidden>{{.NextLabel}}</button></p>
</fieldset>
</form>
</div>
{{end}}<div class="card" id="si-linked">
<h2>Sign-ins linked on this console</h2>
{{if .Linked}}<p class="label">Each is shown by a short fingerprint, never by the identity itself. They are signed in at the same provider, beside the identities in the configuration.{{if .FormOn}} Unlinking one puts the provider back to "saved but not tested" for everybody: every sign-in made through it ends at once, yours included, and it needs a new test and a new code before anyone can sign in with it again.{{end}}</p>
<ul>
{{range $i, $l := .Linked}}<li><code>{{$l.Hash}}</code>{{if $.FormOn}} <button class="btn" type="button" id="si-unlink-{{$i}}" data-hash="{{$l.Hash}}" hidden>Unlink</button>{{end}}</li>
{{end}}</ul>
{{else}}<p class="label">None. The identities of the configuration are the only ones.</p>
{{end}}{{if .LinkRoom}}<form id="si-link-form" class="pform" action="/login/link" method="post">
<fieldset>
<legend>Link another sign-in</legend>
<p class="label">{{.LinkText}}</p>
<p class="label">{{.Why}}</p>
<p><code class="cmd">{{.Cmd}}</code></p>
<div class="field"><label for="si-link-code">The code it printed</label><input id="si-link-code" name="code" type="text" inputmode="text" autocomplete="off" spellcheck="false" maxlength="20" class="input"></div>
<p><button class="btn btn--primary" type="submit" id="si-link-go" hidden>Link another sign-in</button></p>
</fieldset>
</form>
<form id="si-confirm-form" class="pform" action="/login/link/confirm" method="post">
<fieldset>
<legend>Confirm a link</legend>
<p class="label">{{.ConfirmTxt}}</p>
<p><button class="btn" type="submit" id="si-confirm-go" hidden>Confirm the link</button></p>
</fieldset>
</form>
{{end}}</div>
{{if .FormOn}}<p class="label" id="si-result" role="status" aria-live="polite"></p>
<noscript><p class="label">The buttons need the page script.</p></noscript>
{{end}}{{end}}</section>
</main>
{{if .Script}}<script src="/` + scriptSignin + `"></script>
{{end}}</body>
</html>`))
