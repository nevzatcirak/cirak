package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// CONSOLE-S2 (D174, D175, D178): Settings is one page of rows, as in the approved screen: signing in, GitHub publishing, accounts for agents, machines, connected chats,
// server health and appearance. A row that has a page of its own is a link to the page that exists (moved, not rebuilt: every old address still answers); the two that
// have none yet (machines, connected chats) say the command until their slices. Every value is text through html/template and capped; nothing here reads a secret.

const notShownYet = "Not shown yet"

// signinOwnOffText is the value of the Signing in row when the console has no login of its own (CONSOLE-LIVE-27, item 2): "Off" read as "open to everyone", and the console stands behind the proxy's sign-in.
const signinOwnOffText = "By your proxy"

// healthWord is the value of the Server health row (review #2411 P2-2): a word for what the Bridge's own reading says, never "good" for a reading that was not made.
// No source: said so. A harness that could not be reached: said so. Every harness read and reachable: "All good". Nothing read yet: "Not read yet". The version follows.
func (d *dash) healthWord(ctx context.Context) string {
	if _, none := d.src.(NullSource); none {
		return "No data from the Bridge"
	}
	h, err := d.health(ctx)
	if err != nil {
		return "Could not be read just now"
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
		word = "A harness is unreachable"
	case unavailable:
		word = "A harness is unavailable"
	case reachable == 0:
		word = "Not read yet"
	case reachable < len(h.Reach):
		word = "A harness is not read yet"
	default:
		word = "All good"
	}
	// CONSOLE-LIVE-28 item 6: the version is on the health page only (Settings says how the Bridge is, not which build it is).
	// START-SPACE (task #2505): the disk that holds the workspaces, said before a person presses Start; only the host check of that name counts, and only its two bad levels.
	for _, n := range d.notices() {
		if n.Label != diskNoticeLabel {
			continue
		}
		switch n.Level {
		case "refuse":
			word += "; the disk is too full for agents"
		case "warn":
			word += "; the disk is nearly too full for agents"
		}
	}
	return word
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
func claudeLoginAlert(m ProfilesModel, now time.Time) *loginAlert {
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
	of := "" // the profile is named only when more than one holds a Claude login with an end
	if n > 1 {
		of = " of " + capText(name, 32)
	}
	a := &loginAlert{Href: profilesRoute}
	if !now.Before(first) {
		a.Title, a.Text = "The Claude login"+of+" has ended", "Renew it, or no agent can start."
		return a
	}
	days := int(first.Sub(now).Hours() / 24)
	switch days {
	case 0:
		a.Title = "The Claude login" + of + " ends today"
	case 1:
		a.Title = "The Claude login" + of + " ends tomorrow"
	default:
		a.Title = "The Claude login" + of + " ends in " + strconv.Itoa(days) + " days"
	}
	a.Text = "Renew it before " + first.UTC().Format("2 January") + ", or no agent can start."
	return a
}

// accountHarnesses says which harnesses the accounts for agents serve: Claude when a profile holds a Claude login, OpenCode when one has an OpenCode body (C-Settings:
// "Claude, OpenCode"), never the names of the profiles.
func accountHarnesses(m ProfilesModel) string {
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
	return "None yet"
}

// publishingOnFor says for which projects publishing is on when the operator switched it on: "On for cirak", "On for api, db", "On for 5 projects", "On, for no project yet".
func publishingOnFor(rows []ProjectPageRow) string {
	var on []string
	for _, r := range rows {
		if r.PublishOn && projectName(r.Name) {
			on = append(on, r.Name)
		}
	}
	switch {
	case len(on) == 0:
		return "On, for no project yet"
	case len(on) > 3:
		return "On for " + strconv.Itoa(len(on)) + " projects"
	}
	return "On for " + strings.Join(on, ", ")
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
	for _, not := range []string{"No data from the Bridge", "Could not be read just now", "Not read yet"} {
		if strings.HasPrefix(w, not) {
			return false
		}
	}
	return w != ""
}

func (d *dash) settingsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		v := settingsPage{Title: "Settings - Cirak", topBar: d.topBarIn(ctx, "settings", "")}
		if d.signin != nil {
			val := "Could not be read just now"
			if m, err := d.signin.LoginPage(ctx); err == nil {
				switch {
				case m.SignIn && m.Issuer != "":
					val = providerName(m.Issuer) // CONSOLE-FIT-6 (C-Settings): the way people sign in, "Keycloak", not "On, keycloak"
				case m.SignIn:
					val = "On"
				default:
					val = signinOwnOffText // no login of its own: the proxy in front of the console is what guards it, never "open to everyone"
				}
			}
			v.Rows = append(v.Rows, settingsRow{ID: "set-signin", Name: "Signing in", Value: val, Href: signinRoute})
		}
		if d.projects != nil {
			val := "Could not be read just now"
			if m, err := d.projects.ProjectPages(ctx); err == nil {
				switch {
				case m.Publish == nil:
					val = "Not set up"
				case m.Publish.Problem:
					val = "Could not be read just now"
				case m.Publish.OperatorOn:
					val = publishingOnFor(m.Rows)
				default:
					val = "Off"
				}
			}
			v.Rows = append(v.Rows, settingsRow{ID: "set-publishing", Name: "GitHub publishing", Value: val, Href: publishingRoute})
		}
		if d.profiles != nil {
			val := "Could not be read just now"
			if m, err := d.profiles.Profiles(ctx); err == nil {
				val = accountHarnesses(m)
				v.Login = claudeLoginAlert(m, d.now())
			}
			v.Rows = append(v.Rows, settingsRow{ID: "set-accounts", Name: "Accounts for agents", Value: val, Href: profilesRoute})
		}
		if d.machines != nil {
			val := "Could not be read just now"
			if ms, err := d.machines.Machines(ctx); err == nil {
				val = "None yet"
				if len(ms) > 0 {
					val = plural(len(ms), "machine", "machines")
				}
			}
			v.Rows = append(v.Rows, settingsRow{ID: "set-machines", Name: "Machines", Value: val, Href: machinesRoute})
		}
		if d.workerAdd != nil {
			v.Rows = append(v.Rows, settingsRow{ID: "set-workers", Name: "Workers", Value: "Add one", Href: workerAddPath})
		}
		if d.settingsList != nil { // SETTINGS-S5: Cirak's own settings; the words of this list are still English (LANG-2a converts it), as its other rows are
			val := "Shown, not changed here"
			if d.changeOn() {
				val = "None can be changed now"
				if n := countChangeable(d.settingsList.SettingsRows(ctx)); n > 0 {
					val = strconv.Itoa(n) + " can be changed"
				}
			}
			v.Rows = append(v.Rows, settingsRow{ID: "set-keys", Name: "Cirak's settings", Value: val, Href: settingsKeysRoute})
		}
		// Machines are left out until the command works on this Bridge (CONSOLE-LIVE-27, item 3). CONSOLE-FIT-5: a row has a real value or is not there. Connected chats have no reader
		// yet, so their row is away; Server health is shown only when the Bridge's own reading was made.
		if hw := d.healthWord(ctx); healthRead(hw) {
			v.Rows = append(v.Rows, settingsRow{ID: "set-health", Name: "Server health", Value: hw, Href: "/health"})
		}
		v.Rows = append(v.Rows, settingsRow{ID: "set-appearance", Name: "Appearance", Value: "Follows your device", Theme: true})
		// what the more menu of the header held: who is signed in, which Bridge this is, the token's date (CONSOLE-FIT-1)
		if v.Operator != "" {
			v.Rows = append(v.Rows, settingsRow{ID: "set-who", Name: "Signed in as", Value: v.Operator}) // already bounded (operatorMaxBytes) and escaped by the template
		}
		if v.TopLabel != "" {
			v.Rows = append(v.Rows, settingsRow{ID: "set-bridge", Name: "This Bridge", Value: capText(v.TopLabel, 60)})
		}
		if v.TopBadge != nil && v.TopBadge.Left != "" {
			v.Rows = append(v.Rows, settingsRow{ID: "set-token", Name: "Access token", Value: capText(v.TopBadge.Left, 60)})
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
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + sideOpen + `<main id="content" tabindex="-1" class="wrap"{{with .ContentEN}} lang="{{.}}"{{end}}>
<section aria-labelledby="h-main" class="cards">
<h1 id="h-main">Settings</h1>
{{with .Login}}<div class="soon" role="status"><h2>{{.Title}}</h2><p>{{.Text}}</p><p><a href="{{.Href}}">Renew the login</a></p></div>
{{end}}<ul class="srows">
{{range .Rows}}<li id="{{.ID}}">{{if .Href}}<a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.Value}}</span></a>
{{else if .Theme}}<details class="theme-row"><summary class="srow"><span class="sname">{{.Name}}</span><span class="sval" id="theme-now">{{.Value}}</span></summary>
<p class="snote theme-pick" id="theme-pick" hidden><button class="btn" type="button" id="theme-sys">Follows your device</button> <button class="btn" type="button" id="theme-light">Light</button> <button class="btn" type="button" id="theme-dark">Dark</button></p></details>
{{else}}<div class="srow"><span class="sname">{{.Name}}</span><span class="sval">{{.Value}}</span></div>
{{if .Command}}<p class="label snote">{{.Help}} <code>{{.Command}}</code></p>
{{end}}{{end}}</li>
{{end}}</ul>
</section>
</main>` + sideClose + `
</body>
</html>
`))
