package dashboard

import (
	"bytes"
	"html/template"
	"net/http"
	"strings"
)

// CONSOLE-S2 (D174, D175, D178): Settings is one page of rows, as in the approved screen: signing in, GitHub publishing, accounts for agents, machines, connected chats,
// server health and appearance. A row that has a page of its own is a link to the page that exists (moved, not rebuilt: every old address still answers); the two that
// have none yet (machines, connected chats) say the command until their slices. Every value is text through html/template and capped; nothing here reads a secret.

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
					val = "Off"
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
		v.Rows = append(v.Rows,
			settingsRow{ID: "set-workers", Name: "Workers", Value: "Add one", Href: workerAddPath},
			settingsRow{ID: "set-machines", Name: "Machines", Value: "This server", Help: "To add a computer, run this on it:", Command: "cirak machine join"},
			settingsRow{ID: "set-chats", Name: "Connected chats", Value: "Claude", Help: "To connect a chat, run this on the server:", Command: "cirak connect"})
		health := "Could not be read just now"
		if h, err := d.health(ctx); err == nil {
			health = "Version " + capText(h.Version, 40)
			if h.Version == "" {
				health = "All good"
			}
		}
		v.Rows = append(v.Rows,
			settingsRow{ID: "set-health", Name: "Server health", Value: health, Href: "/health"},
			settingsRow{ID: "set-appearance", Name: "Appearance", Value: "Follows your device", Theme: true})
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
