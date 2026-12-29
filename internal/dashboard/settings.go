package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"strings"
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
	if h.Version != "" {
		word += ", version " + capText(h.Version, 40)
	}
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
	Rows []settingsRow
}

func (d *dash) settingsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		v := settingsPage{Title: "Settings - Cirak", topBar: d.topBarFor(ctx, "settings")}
		if d.signin != nil {
			val := "Could not be read just now"
			if m, err := d.signin.LoginPage(ctx); err == nil {
				switch {
				case m.SignIn && m.Issuer != "":
					val = "On, " + capText(m.Issuer, 60)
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
					val = "On"
				default:
					val = "Off"
				}
			}
			v.Rows = append(v.Rows, settingsRow{ID: "set-publishing", Name: "GitHub publishing", Value: val, Href: publishingRoute})
		}
		if d.profiles != nil {
			val := "Could not be read just now"
			if m, err := d.profiles.Profiles(ctx); err == nil {
				names := make([]string, 0, 3)
				for _, p := range m.Profiles {
					if len(names) == 3 {
						names = append(names, "…")
						break
					}
					names = append(names, capText(p.Name, 32))
				}
				val = strings.Join(names, ", ")
				if val == "" {
					val = "None yet"
				}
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
		// Machines are left out until the command works on this Bridge (CONSOLE-LIVE-27, item 3: a person was told to run what cannot work here). Connected chats have no page and no reader yet:
		// the row says so and names the command, never a state nobody read (review #2411 P2-1).
		v.Rows = append(v.Rows,
			settingsRow{ID: "set-chats", Name: "Connected chats", Value: notShownYet, Help: "To connect a chat, run this on the server:", Command: "cirak connect"})
		v.Rows = append(v.Rows,
			settingsRow{ID: "set-health", Name: "Server health", Value: d.healthWord(ctx), Href: "/health"},
			settingsRow{ID: "set-appearance", Name: "Appearance", Value: "Light or dark, on this device", Theme: true})
		// what the more menu of the header held: who is signed in, which Bridge this is, the token's date (CONSOLE-FIT-1)
		if v.Operator != "" {
			v.Rows = append(v.Rows, settingsRow{ID: "set-who", Name: "Signed in as", Value: v.Operator}) // already bounded (operatorMaxBytes) and escaped by the template
		}
		if v.TopLabel != "" {
			v.Rows = append(v.Rows, settingsRow{ID: "set-bridge", Name: "This Bridge", Value: capText(v.TopLabel, 60)})
		}
		if v.TopBadge != nil && v.TopBadge.Text != "" {
			v.Rows = append(v.Rows, settingsRow{ID: "set-token", Name: "Access token", Value: capText(v.TopBadge.Text, 60)})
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

var settingsTemplate = template.Must(template.New("settings").Parse(`<!doctype html>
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
<h1 id="h-main">Settings</h1>
<ul class="srows">
{{range .Rows}}<li id="{{.ID}}">{{if .Href}}<a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.Value}}</span></a>
{{else}}<div class="srow"><span class="sname">{{.Name}}</span><span class="sval">{{.Value}}</span></div>
{{if .Command}}<p class="label snote">{{.Help}} <code>{{.Command}}</code></p>
{{end}}{{if .Theme}}<p class="snote"><button class="btn" type="button" id="theme-row" title="Switch between the dark and the light theme" hidden>Theme</button></p>
{{end}}{{end}}</li>
{{end}}</ul>
</section>
</main>
</body>
</html>
`))
