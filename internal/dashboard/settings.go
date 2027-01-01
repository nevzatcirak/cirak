package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// CONSOLE-S2 (D174, D175, D178): Settings is one page of rows, as in the approved screen: signing in, GitHub publishing, accounts for agents, machines, connected chats,
// server health and appearance. A row that has a page of its own is a link to the page that exists (moved, not rebuilt: every old address still answers); the two that
// have none yet (machines, connected chats) say the command until their slices. Every value is text through html/template and capped; nothing here reads a secret.

const notShownYet = "Not shown yet"

// healthWord is the value of the Server health row (review #2411 P2-2): a word for what the Bridge's own reading says, never "good" for a reading that was not made.
// No source: said so. A harness that could not be reached: said so. Every harness read and reachable: "All good". Nothing read yet: "Not read yet". The version follows.
func (d *dash) healthWord(ctx context.Context, l i18n.Lang) string {
	if _, none := d.src.(NullSource); none {
		return l.T("health.word.nodata")
	}
	h, err := d.health(ctx)
	if err != nil {
		return l.T("settings.val.unread")
	}
	// P2-A of #2428: "All good" only when every listed harness is reachable. Every other state is a word, the worst first: unreachable, then unavailable (the "unavailable (error)" and
	// "unavailable (budget)" of internal/mcp/dashsource.go), then anything not read yet (or a state nobody named).
	word, reachable, unreachable, unavailable := "", 0, false, false
	for _, r := range h.Reach {
		switch {
		case r.State == "reachable":
			reachable++
		case r.State == "unreachable":
			unreachable = true
		case strings.HasPrefix(r.State, "unavailable"):
			unavailable = true
		}
	}
	switch {
	case unreachable:
		word = l.T("health.word.unreachable")
	case unavailable:
		word = l.T("health.word.unavailable")
	case reachable == 0:
		word = l.T("health.word.unread")
	case reachable < len(h.Reach):
		word = l.T("health.word.partial")
	default:
		word = l.T("health.word.good")
	}
	// CONSOLE-LIVE-28 item 6: the version is on the health page only (Settings says how the Bridge is, not which build it is).
	// LIVE-EYES-31 item 4 (#3040): one truth with Home. Where a host check refuses or warns (the disk that holds the workspaces, START-SPACE #2505, is one), Home says "Server needs a look" and this row says the same,
	// with the check's own text, which says what to do, first (a refusal before a warning); a harness that is not good is said after it.
	look := ""
	for _, level := range []string{"refuse", "warn"} {
		for _, n := range d.notices() {
			if look == "" && n.Level == level {
				look = n.Text
			}
		}
	}
	if look == "" {
		return word
	}
	if word == l.T("health.word.good") {
		return l.T("health.word.look", look)
	}
	return l.T("health.word.look", look) + ". " + word
}

// diskNoticeLabel is the label of the host check that reads the free space of the disk holding the workspaces (cmd/cirak diskhealth.go).
const diskNoticeLabel = "Disk for workspaces"

const (
	settingsRoute   = "/settings"
	publishingRoute = "/settings/publishing"
	workerAddPath   = "/workers/add"
)

// settingsRow is one row of the page: a link when Href is set, otherwise a name with its state and a line of help.
type settingsRow struct {
	ID, Name, Value, Href, Help string
	Command                     string
	Theme                       bool
}

type settingsPage struct {
	Title string
	topBar
	Rows  []settingsRow
	Login *loginAlert // CONSOLE-FIT-5: the yellow block of a Claude login that ends within 14 days
}

// loginAlert is the block above the rows when an agent's Claude login ends soon: what happens, by when, and the one thing to do.
type loginAlert struct{ Title, Text, Href string }

// claudeLoginDays is how far ahead Settings warns of a Claude login's end (C-Settings).
const claudeLoginDays = 14

// claudeLoginSecrets are the names a profile holds a Claude login under (internal/profiles connect.go: option A, the token; option B, the login file).
var claudeLoginSecrets = map[string]bool{"claude_oauth_token": true, "claude_credentials": true}

// claudeLoginAlert is the block for the Claude login that ends first, when it ends within claudeLoginDays or has ended; nil otherwise. A login with no end entered says nothing:
// the date is what the person entered, Cirak never reads the login itself (D185).
func claudeLoginAlert(m ProfilesModel, now time.Time, l i18n.Lang) *loginAlert {
	var first time.Time
	name, n := "", 0
	for _, p := range m.Profiles {
		for _, sec := range p.Secrets {
			if !claudeLoginSecrets[sec.Name] || sec.Expires.IsZero() {
				continue
			}
			n++
			if first.IsZero() || sec.Expires.Before(first) {
				first, name = sec.Expires, p.Name
			}
		}
	}
	if first.IsZero() || first.Sub(now) > claudeLoginDays*24*time.Hour {
		return nil
	}
	// the profile is named only when more than one holds a Claude login with an end: the second key of each pair carries it
	key := func(plain, of string, args ...any) string {
		if n > 1 {
			return l.T(of, append([]any{capText(name, 32)}, args...)...)
		}
		return l.T(plain, args...)
	}
	a := &loginAlert{Href: profilesRoute}
	if !now.Before(first) {
		a.Title, a.Text = key("settings.login.ended", "settings.login.ended.of"), l.T("settings.login.text.ended")
		return a
	}
	days := int(first.Sub(now).Hours() / 24)
	switch days {
	case 0:
		a.Title = key("settings.login.today", "settings.login.today.of")
	case 1:
		a.Title = key("settings.login.tomorrow", "settings.login.tomorrow.of")
	default:
		a.Title = key("settings.login.days", "settings.login.days.of", days)
	}
	u := first.UTC()
	a.Text = l.T("settings.login.text", l.T("date.dm", u.Day(), l.T("monthl."+strconv.Itoa(int(u.Month())))))
	return a
}

// accountHarnesses says which harnesses the accounts for agents serve: Claude when a profile holds a Claude login, OpenCode when one has an OpenCode body (C-Settings:
// "Claude, OpenCode"), never the names of the profiles.
func accountHarnesses(m ProfilesModel, l i18n.Lang) string {
	claude, oc := false, false
	for _, p := range m.Profiles {
		oc = oc || p.OpenCode != ""
		for _, sec := range p.Secrets {
			claude = claude || claudeLoginSecrets[sec.Name]
		}
	}
	switch {
	case claude && oc:
		return "Claude, OpenCode"
	case claude:
		return "Claude"
	case oc:
		return "OpenCode"
	}
	return l.T("settings.val.none")
}

// publishingOnFor says for which projects publishing is on when the operator switched it on: "On for cirak", "On for api, db", "On for 5 projects", "On, for no project yet".
func publishingOnFor(rows []ProjectPageRow, l i18n.Lang) string {
	var on []string
	for _, r := range rows {
		if r.PublishOn && projectName(r.Name) {
			on = append(on, r.Name)
		}
	}
	switch {
	case len(on) == 0:
		return l.T("settings.pub.on.none")
	case len(on) > 3:
		return l.T("settings.pub.on.n", len(on))
	}
	return l.T("settings.pub.on", strings.Join(on, ", "))
}

// providerName is the sign-in provider as a person names it: an issuer host of one word with its first letter capital ("keycloak" is "Keycloak"), any other host as it is.
func providerName(host string) string {
	host = capText(host, 60)
	if strings.Contains(host, ".") || host == "" {
		return host
	}
	r := []rune(host)
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

// healthRead says the Server health word is a reading that was made: anything else leaves the row away (CONSOLE-FIT-5).
func healthRead(w string) bool {
	for _, l := range i18n.Languages {
		for _, k := range []string{"health.word.nodata", "settings.val.unread", "health.word.unread"} {
			if strings.HasPrefix(w, l.T(k)) {
				return false
			}
		}
	}
	return w != ""
}

func (d *dash) settingsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		v := settingsPage{topBar: d.topBarIn(ctx, "settings", "")}
		l := v.Lang
		v.Title = l.T("settings.pagetitle")
		if d.signin != nil {
			val := l.T("settings.val.unread")
			if m, err := d.signin.LoginPage(ctx); err == nil {
				switch {
				case m.SignIn && m.Issuer != "":
					val = providerName(m.Issuer) // CONSOLE-FIT-6 (C-Settings): the way people sign in, "Keycloak", not "On, keycloak"
				case m.SignIn:
					val = l.T("settings.val.on")
				default:
					val = l.T("settings.val.byproxy") // no login of its own: the proxy in front of the console is what guards it, never "open to everyone"
				}
			}
			v.Rows = append(v.Rows, settingsRow{ID: "set-signin", Name: l.T("settings.row.signin"), Value: val, Href: signinRoute})
		}
		if d.projects != nil {
			val := l.T("settings.val.unread")
			var work *WorkPage
			if m, err := d.projects.ProjectPages(ctx); err == nil {
				work = m.Work
				switch {
				case m.Publish == nil:
					val = l.T("settings.val.notsetup")
				case m.Publish.Problem:
					val = l.T("settings.val.unread")
				case m.Publish.OperatorOn:
					val = publishingOnFor(m.Rows, l)
				default:
					val = l.T("settings.val.off")
				}
			}
			v.Rows = append(v.Rows, settingsRow{ID: "set-publishing", Name: l.T("settings.row.publishing"), Value: val, Href: publishingRoute})
			if work != nil { // LIMITS-IN-CONSOLE (D228): how long agents work, for the whole Cirak, in the page's language
				steps, hours, _, _ := work.workInForce(ProjectWork{})
				v.Rows = append(v.Rows, settingsRow{ID: "set-work", Name: l.T("wl.title"), Value: workWords(l, steps, hours), Href: workRoute})
			}
		}
		if d.profiles != nil {
			val := l.T("settings.val.unread")
			if m, err := d.profiles.Profiles(ctx); err == nil {
				val = accountHarnesses(m, l)
				v.Login = claudeLoginAlert(m, d.now(), l)
			}
			v.Rows = append(v.Rows, settingsRow{ID: "set-accounts", Name: l.T("settings.row.accounts"), Value: val, Href: profilesRoute})
		}
		if d.machines != nil {
			val := l.T("settings.val.unread")
			if ms, err := d.machines.Machines(ctx); err == nil {
				val = l.T("settings.val.none")
				if len(ms) > 0 {
					val = l.N("settings.machines.n", len(ms))
				}
			}
			v.Rows = append(v.Rows, settingsRow{ID: "set-machines", Name: l.T("settings.row.machines"), Value: val, Href: machinesRoute})
		}
		if d.workerAdd != nil {
			v.Rows = append(v.Rows, settingsRow{ID: "set-workers", Name: l.T("settings.row.workers"), Value: l.T("settings.val.addone"), Href: workerAddPath})
		}
		if d.settingsList != nil { // SETTINGS-S5: Cirak's own settings, in the page's language (FIX-2958)
			val := l.T("settings.val.keys.shown")
			if d.changeOn() {
				val = l.T("settings.val.keys.none")
				if n := countChangeable(d.settingsList.SettingsRows(ctx)); n > 0 {
					val = l.N("settings.keys.n", n)
				}
			}
			v.Rows = append(v.Rows, settingsRow{ID: "set-keys", Name: l.T("settings.row.keys"), Value: val, Href: settingsKeysRoute})
		}
		// Machines are left out until the command works on this Bridge (CONSOLE-LIVE-27, item 3). CONSOLE-FIT-5: a row has a real value or is not there. Connected chats have no reader
		// yet, so their row is away; Server health is shown only when the Bridge's own reading was made.
		if hw := d.healthWord(ctx, l); healthRead(hw) {
			v.Rows = append(v.Rows, settingsRow{ID: "set-health", Name: l.T("settings.row.health"), Value: hw, Href: "/health"})
		}
		v.Rows = append(v.Rows, settingsRow{ID: "set-appearance", Name: l.T("settings.row.appearance"), Value: l.T("settings.val.follows"), Theme: true})
		// what the more menu of the header held: who is signed in, which Bridge this is, the token's date (CONSOLE-FIT-1)
		if v.Operator != "" {
			v.Rows = append(v.Rows, settingsRow{ID: "set-who", Name: l.T("settings.row.who"), Value: v.Operator}) // already bounded (operatorMaxBytes) and escaped by the template
		}
		if v.TopLabel != "" {
			v.Rows = append(v.Rows, settingsRow{ID: "set-bridge", Name: l.T("settings.row.bridge"), Value: capText(v.TopLabel, 60)})
		}
		if v.TopBadge != nil && v.TopBadge.Left != "" {
			v.Rows = append(v.Rows, settingsRow{ID: "set-token", Name: l.T("settings.row.token"), Value: capText(v.TopBadge.Left, 60)})
		}
		var buf bytes.Buffer
		if settingsTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf.Bytes())
	})
}

var settingsTemplate = template.Must(template.New("settings").Funcs(langFuncs).Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<link rel="stylesheet" href="/dashboard-sheet.css">
<script src="/theme.js"></script>
<link rel="stylesheet" href="/look.css">
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + sideOpen + `<main id="content" tabindex="-1" class="wrap">
<div class="settings-split">
<section aria-labelledby="h-main" class="cards">
<h1 id="h-main">{{t .Lang "settings.title"}}</h1>
{{with .Login}}<div class="soon" role="status"><h2>{{.Title}}</h2><p>{{.Text}}</p><p><a href="{{.Href}}">{{t $.Lang "settings.login.renew"}}</a></p></div>
{{end}}<ul class="srows">
{{range .Rows}}<li id="{{.ID}}">{{if .Href}}<a class="srow" href="{{.Href}}" data-pane><span class="sname">{{.Name}}</span><span class="sval">{{.Value}}</span></a>
{{else if .Theme}}<details class="theme-row"><summary class="srow"><span class="sname">{{.Name}}</span><span class="sval" id="theme-now">{{.Value}}</span></summary>
<p class="snote theme-pick" id="theme-pick" hidden><button class="btn" type="button" id="theme-sys">{{t $.Lang "settings.val.follows"}}</button> <button class="btn" type="button" id="theme-light">{{t $.Lang "settings.val.light"}}</button> <button class="btn" type="button" id="theme-dark">{{t $.Lang "settings.val.dark"}}</button></p></details>
{{else}}<div class="srow"><span class="sname">{{.Name}}</span><span class="sval">{{.Value}}</span></div>
{{if .Command}}<p class="label snote">{{.Help}} <code>{{.Command}}</code></p>
{{end}}{{end}}</li>
{{end}}</ul>
</section>
<div class="pane" id="pane" role="region" aria-label="{{t .Lang "settings.title"}}" aria-live="polite" hidden></div>
</div>
</main>` + sideClose + `
<script src="/` + scriptPane + `"></script>
</body>
</html>
`))
