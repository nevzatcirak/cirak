package console

import (
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// LOGIN-PAGE (task #2740, D217, ADR-031 A4 and A5): the page before the console, in the approved look (H-Login, H-Login-Password, H-Login-No). The gate serves it itself, before every other
// route, from the one Host list the sign-in already uses, with a Content-Security-Policy of its own (no script, no outside style, font or picture) and a style sheet it serves itself.
//
//   - /login is the page of the ways that are on. A console has ONE way today (the password sign-in, or the one provider of console.login_providers: the two never exist together), and
//     one way alone goes straight there. After a sign-out a short cookie makes /login show the page once instead (a provider whose own session is still open would sign the person in again
//     at once, which is what a sign-out is not for). Several ways at once are LOGIN-MANY, a proposal.
//   - The address a person returns to after signing in is a path of this console from a closed shape (cleanReturn), never what a request says: it travels in the query of /login, of
//     /login/password and of the start of the provider login, and in the sealed state of the provider login.
//   - "This account cannot come in" (H-Login-No) is the answer of the provider callback for an identity that is not in the list: which account at which provider, nothing about who may,
//     and "Use another account" asks the provider to choose again (prompt=select_account, or login where it is not said to know it).
//   - Its texts are in one table (loginTexts) so that the catalogue of LANG-1 can take them.

const (
	pagePath   = "/login"
	pageCSS    = "/login/page.css"
	outCookie  = "__Host-cirak_out"
	outTTL     = 300 // seconds
	consoleCap = "Cirak"
	aboutURL   = "https://github.com/nevzatcirak/cirak"
	maxReturn  = 200
	maxWho     = 64
)

// loginTexts are the page's sentences. English only until the console's catalogue (LANG-1) is on main.
var loginTexts = map[string]string{
	"lead":        "Your agents are at work. See what they did and decide what is merged.",
	"continue":    "Continue with ",
	"passwordway": "Sign in with the password of this Cirak",
	"foreign":     "Your password is only typed at your identity provider. Cirak never asks for it.",
	"signedout":   "You are signed out of the console. Your session at the provider may still be open, so signing in again may ask for no password.",
	"noTitle":     "This account cannot come in",
	"noBody1":     "You are ",
	"noBody2":     " at ",
	"noOwner":     "The owner of this Cirak has not added you.",
	"another":     "Use another account",
	"about":       "What is Cirak?",
	"lost":        "Password lost?",
	"lostBody":    "Run this on the machine where Cirak runs, then sign in with the new password. In a container, put docker compose exec cirak in front.",
}

// returnShape is a path of this console: one to seven segments of letters, digits, dot, tilde, underscore and minus, no query, no fragment, no escape.
var returnShape = regexp.MustCompile(`^/(?:[A-Za-z0-9._~-]{1,64}(?:/[A-Za-z0-9._~-]{1,64}){0,6})?/?$`)

// cleanReturn is the address to go to after a sign-in: p when it is a path of this console of the closed shape, else "/". The login's own routes and the API are never a place to return to
// (a sign-in that returns to the login would loop), and a dot segment is no path.
func cleanReturn(p string) string {
	if len(p) > maxReturn || !returnShape.MatchString(p) || strings.Contains(p, "//") { // the shape allows "/" + nothing + "/": "//" is a network-path reference with an empty host (FIX-2820, D's P3-1 of #2828)
		return "/"
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return "/"
		}
	}
	if p == pagePath || strings.HasPrefix(p, pagePath+"/") || strings.HasPrefix(p, "/api/") {
		return "/"
	}
	return p
}

// withReturn adds the return address to a path of the login, when it is not the default.
func withReturn(path, ret string) string {
	if ret = cleanReturn(ret); ret == "/" {
		return path
	}
	return path + "?return=" + url.QueryEscape(ret)
}

// returnOnly reads a query that is nothing but the return address (and, where allowed, the flags named in flags), each at most once. ok is false for anything else.
func returnOnly(raw string, flags ...string) (ret string, got map[string]string, ok bool) {
	got = map[string]string{}
	if raw == "" {
		return "/", got, true
	}
	if len(raw) > 512 {
		return "", nil, false
	}
	q, err := url.ParseQuery(raw)
	if err != nil {
		return "", nil, false
	}
	ret = "/"
	for k, v := range q {
		if len(v) != 1 {
			return "", nil, false
		}
		switch {
		case k == "return":
			ret = cleanReturn(v[0])
		case inList(flags, k) && v[0] == "1":
			got[k] = "1"
		default:
			return "", nil, false
		}
	}
	return ret, got, true
}

func inList(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// providerLabel is the name a person knows the provider by: Google, Microsoft and GitHub by their fixed issuer hosts, any other by its host name (the kind a self-hosted one is, and its mark,
// come with the setting of the next slice).
func providerLabel(issuer string) string {
	u, err := url.Parse(issuer)
	if err != nil || u.Hostname() == "" {
		return "your identity provider"
	}
	switch strings.ToLower(u.Hostname()) {
	case "accounts.google.com":
		return "Google"
	case "login.microsoftonline.com", "sts.windows.net":
		return "Microsoft"
	case "github.com", "token.actions.githubusercontent.com":
		return "GitHub"
	}
	return clipStr(strings.ToLower(u.Hostname()), 64)
}

// accountLabel is how the page names the account that was refused: an e-mail address or a user name as the provider said it, cleaned to printable text of at most maxWho characters, "" when
// the provider said neither. It is shown, never used: nothing is decided by it.
func accountLabel(cl map[string]any) string {
	for _, k := range []string{"email", "preferred_username"} {
		if s, _ := cl[k].(string); s != "" {
			if c := cleanWho(s); c != "" {
				return c
			}
		}
	}
	return ""
}

func cleanWho(s string) string {
	if !utf8.ValidString(s) {
		return ""
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if !unicode.IsPrint(r) || unicode.IsSpace(r) || r == '<' || r == '>' || r == '&' || r == '"' || r == '\'' {
			return ""
		}
		if n++; n > maxWho {
			return ""
		}
		b.WriteRune(r)
	}
	return b.String()
}

type loginWay struct{ Label, Href string }

type loginView struct {
	Title, Name, Lead string
	Host              string
	Ways              []loginWay
	Notice            string // a sentence above the ways
	Foreign           bool
	No                bool
	Who, Provider     string
	AnotherHref       string
	Head              bool // a HEAD request: the status and the headers, no body
	Texts             map[string]string
	About             string
}

var loginShell = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>{{.Title}}</title>
<link rel="stylesheet" href="` + pageCSS + `"></head><body><div class="lp">
<header class="lp-head"><span class="lp-word">cirak</span></header>
<main class="lp-main">
<div class="lp-top"><h1>{{.Name}}</h1>{{if .No}}{{else}}<p class="lp-lead">{{.Lead}}</p>{{end}}</div>
{{if .No}}<p class="lp-lead">{{index .Texts "noBody1"}}{{if .Who}}<strong>{{.Who}}</strong>{{else}}an account{{end}}{{index .Texts "noBody2"}}{{.Provider}}. {{index .Texts "noOwner"}}</p>
<p><a class="lp-btn" href="{{.AnotherHref}}">{{index .Texts "another"}}</a></p>
{{else}}{{if .Notice}}<p class="lp-note" role="status">{{.Notice}}</p>{{end}}
<div class="lp-ways">{{range .Ways}}<a class="lp-way" href="{{.Href}}">{{.Label}}</a>
{{end}}</div>
{{if .Foreign}}<p class="lp-small">{{index .Texts "foreign"}}</p>{{end}}{{end}}
</main>
<footer class="lp-foot"><span>{{.Host}}</span><a href="{{.About}}" rel="noopener noreferrer">{{index .Texts "about"}}</a></footer>
</div></body></html>`))

// loginStyle is the look of H-Login: a band, the word, a large name, quiet text, buttons of 54 px, no outside resource.
const loginStyle = `:root{color-scheme:light;--ink:#17262B;--mute:#3D5357;--soft:#4A5E63;--band:#DDEBEA;--link:#0B5A5E;--line:#9DB6B7;--field:#8FA5A7;--bad:#9B1C1C}
*{box-sizing:border-box}body{margin:0;background:#fff;color:var(--ink);font:16px/1.4 "Schibsted Grotesk",system-ui,-apple-system,"Segoe UI",sans-serif}
a{color:var(--link)}a:hover{color:var(--ink)}
.lp{min-height:100vh;max-width:30rem;margin:0 auto;display:flex;flex-direction:column}
.lp-head{background:var(--band);padding:22px 24px 0;height:9rem;display:flex;align-items:flex-start}
.lp-word{font-size:26px;font-weight:700;letter-spacing:-.03em;line-height:1}
.lp-main{flex:1;display:flex;flex-direction:column;gap:20px;padding:26px 24px 16px}
.lp-top{display:flex;flex-direction:column;gap:6px}
h1{margin:0;font-size:32px;line-height:1.08;font-weight:600;letter-spacing:-.03em;overflow-wrap:anywhere}
.lp-lead{margin:0;color:var(--mute)}.lp-lead strong{color:var(--ink);font-weight:600;overflow-wrap:anywhere}
.lp-note{margin:0;color:var(--mute);border-left:3px solid var(--line);padding-left:12px}
.lp-ways{display:flex;flex-direction:column;gap:10px}
.lp-way{display:flex;align-items:center;gap:14px;min-height:54px;padding:0 14px;border:1px solid var(--line);border-radius:4px;color:var(--ink);text-decoration:none;font-weight:500}
.lp-way:hover{background:#F0F4F4}
.lp-btn,button{display:inline-flex;align-items:center;justify-content:center;font:inherit;font-weight:600;color:#fff;background:var(--link);border:0;border-radius:4px;min-height:50px;padding:0 16px;text-decoration:none;cursor:pointer}
.lp-btn:hover,button:hover{color:#fff;background:#084548}
.lp-small{margin:0;color:var(--soft);font-size:15px}
.lp-foot{padding:0 24px 24px;color:var(--soft);font-size:15px;display:flex;justify-content:space-between;gap:12px}.lp-foot a{text-decoration:none}
form{display:flex;flex-direction:column;gap:14px}label{display:block;margin:0 0 5px;font-weight:600}
input{width:100%;font:inherit;color:var(--ink);border:1px solid var(--field);border-radius:4px;height:46px;padding:0 12px;background:#fff}
.lp-msg{margin:0;color:var(--bad);font-weight:600}
details{margin:0}summary{cursor:pointer;line-height:44px;font-weight:500;color:var(--link)}
code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:.92em;overflow-wrap:anywhere}
.lp-cmd{display:block;margin:8px 0;padding:8px 10px;background:#F0F4F4;border-radius:4px}
`

// loginHeaders are the headers of every page of the login: no script, one style sheet of the console's own, nothing else.
func loginHeaders(w http.ResponseWriter) {
	setSecurityHeaders(w.Header())
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Type", "text/html; charset=utf-8")
}

func renderLogin(w http.ResponseWriter, status int, v loginView) {
	loginHeaders(w)
	w.WriteHeader(status)
	v.Texts = loginTexts
	v.About = aboutURL
	if v.Name == "" {
		v.Name = consoleCap
	}
	if !v.Head {
		_ = loginShell.Execute(w, v)
	}
}

// loginWays are the ways that are on now, in a fixed order: the provider (when it is on), the password.
func (g *Gate) loginWays(ret string) []loginWay {
	var out []loginWay
	if g.oidc != nil && g.oidc.signIn() {
		out = append(out, loginWay{Label: loginTexts["continue"] + providerLabel(g.oidc.o.Issuer), Href: withReturn(loginStart, ret)})
	}
	if g.pw != nil {
		out = append(out, loginWay{Label: loginTexts["passwordway"], Href: withReturn(pwPath, ret)})
	}
	return out
}

// loginPageOn says the gate has a login of its own to show: the password sign-in, or a provider that is on.
func (g *Gate) loginPageOn() bool {
	return g.pw != nil || (g.oidc != nil && g.oidc.signIn())
}

// signedIn says the request carries a live session of either login.
func (g *Gate) signedIn(r *http.Request) bool {
	if g.pw != nil && g.pw.session(r) {
		return true
	}
	if g.oidc != nil {
		if _, ok := g.oidc.session(r); ok {
			return true
		}
	}
	return false
}

// serveLoginPage answers /login and its style sheet; it reports whether the path was one of them. GET and HEAD only; a query is the return address and the one flag out, nothing else.
func (g *Gate) serveLoginPage(w http.ResponseWriter, r *http.Request, peer string) bool {
	if r.URL.Path != pagePath && r.URL.Path != pageCSS {
		return false
	}
	t := target{template: r.URL.Path}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		g.refuse(w, peer, http.StatusMethodNotAllowed, "method", false, t)
		return true
	}
	if !g.loginPageOn() || bodyPresent(r) {
		g.refuse(w, peer, http.StatusNotFound, "path", false, t)
		return true
	}
	host, ok := g.checkHost(r)
	if !ok {
		g.refuse(w, peer, http.StatusForbidden, "host", false, t)
		return true
	}
	if r.URL.Path == pageCSS {
		if r.URL.RawQuery != "" {
			g.refuse(w, peer, http.StatusNotFound, "path", false, t)
			return true
		}
		setSecurityHeaders(w.Header())
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(loginStyle))
		}
		return true
	}
	ret, flags, ok := returnOnly(r.URL.RawQuery, "out")
	if !ok {
		g.refuse(w, peer, http.StatusNotFound, "path", false, t)
		return true
	}
	if g.signedIn(r) { // nothing to sign in to: go where the person was going
		http.Redirect(w, r, ret, http.StatusSeeOther)
		return true
	}
	ways := g.loginWays(ret)
	if len(ways) == 0 {
		g.refuse(w, peer, http.StatusNotFound, "path", false, t)
		return true
	}
	signedOut := flags["out"] == "1" || hasCookie(r, outCookie)
	if len(ways) == 1 && !signedOut {
		http.Redirect(w, r, ways[0].Href, http.StatusSeeOther) // one way alone: straight there
		return true
	}
	v := loginView{Title: consoleCap + " - sign in", Host: host, Ways: ways, Lead: loginTexts["lead"], Foreign: g.oidc != nil && g.pw == nil, Head: r.Method == http.MethodHead}
	if signedOut {
		v.Notice = loginTexts["signedout"]
	}
	renderLogin(w, http.StatusOK, v)
	return true
}

func hasCookie(r *http.Request, name string) bool {
	n := 0
	for _, c := range r.Cookies() {
		if c.Name == name {
			n++
		}
	}
	return n == 1
}

// navigates says the request is a browser navigation: a GET or HEAD outside the API that asks for a page (exactly one Accept header that names text/html).
func navigates(r *http.Request) bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && !strings.HasPrefix(r.URL.Path, "/api/") && wantsPage(r)
}

// renderNo is the answer of the provider callback for an identity that is not in the list: the account as the provider said it, the provider, and a way to choose another account. 403.
func (g *Gate) renderNo(w http.ResponseWriter, r *http.Request, who string) {
	host, _ := g.checkHost(r)
	renderLogin(w, http.StatusForbidden, loginView{Title: consoleCap + " - " + loginTexts["noTitle"], Name: loginTexts["noTitle"], Host: host, No: true, Who: who,
		Provider: providerLabel(g.oidc.o.Issuer), AnotherHref: loginStart + "?another=1"})
}
