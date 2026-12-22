package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ADR-038 A2 HP1 (D90): the harness profile pages. The dashboard stays read-only: these pages READ the profiles through a separate read-only interface and carry
// no form and no script in this build (review #1486 P1-1: the script would break the D34 sum of 32 KiB, a maintainer decision; DESIGN-QUESTION 1 of task #1487). A secret is
// WRITE-ONLY: the model carries only its name, a fingerprint, the set-at time and the expiry; there is no field in which a value could travel.

// ProfileSecretRow is one secret as the page shows it: never its value.
type ProfileSecretRow struct {
	Name        string
	Fingerprint string
	SetAt       time.Time
	Expires     time.Time // zero: none entered
}

// ProfileWorkspaceRow is one workspace rendered from a profile (ADR-038 A2 HP2): its ID and the profile version it was rendered with. Never a value.
type ProfileWorkspaceRow struct {
	ID      string
	Version int
}

// ProfileRow is one profile.
type ProfileRow struct {
	Name, Description string
	Version           int
	Model             string
	GitName, GitEmail string
	OpenCode          string // the canonical OpenCode body (ADR-038 A2 HP4): references to secrets, never a value; empty: none
	Secrets           []ProfileSecretRow
	Workspaces        []ProfileWorkspaceRow // the workspaces rendered from it (HP2), with the version each has
}

// ProfilesModel is what a source of the pages returns.
type ProfilesModel struct {
	Profiles []ProfileRow
	Now      time.Time
	// Blocked is a closed word (same_user, owner_unknown) when the Bridge refuses profile changes in this deployment: the page says so.
	Blocked string
}

// ProfilesSource is the read-only reader of the pages. Its method set is pinned by a test and carries no write method.
type ProfilesSource interface {
	Profiles(ctx context.Context) (ProfilesModel, error)
}

const (
	profilesRoute        = "/profiles"
	profilesPrefix       = "/profiles/"
	maxProfileRows       = 64
	maxProfileSecret     = 32
	maxProfileWorkspaces = 100
)

var profileNameRe = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
var profileWorkspaceRe = regexp.MustCompile(`^ws_[a-z2-7]{26}$`)

var profileBlockedSentences = map[string]string{
	"same_user":     "the harness server runs as the same user as the Bridge, so a process of that user could read the secret files",
	"owner_unknown": "who runs the harness server could not be determined, so profile changes are refused (fail closed)",
}

type profView struct {
	Title, Operator, Label string
	Note                   string
	BlockedText            string
	List                   []profListRow
	One                    *profOne
}
type profListRow struct {
	Name, Description, Href string
	Version, Secrets        int
	Soonest                 string
}
type profOne struct {
	Name, Description, Model, GitName, GitEmail string
	OpenCode                                    string
	Version                                     int
	Secrets                                     []profSecretRow
	Workspaces                                  []profWorkspaceRow
}
type profWorkspaceRow struct {
	ID            string
	Used, Current int
	Stale         bool
}
type profSecretRow struct{ Name, Fingerprint, SetAt, Expires, Class string }

func expiryText(now, exp time.Time) (string, string) {
	if exp.IsZero() {
		return "none entered", ""
	}
	days := int(exp.Sub(now).Hours() / 24)
	switch {
	case !exp.After(now):
		return "expired " + exp.UTC().Format("2006-01-02"), "chip chip--error"
	case days <= 7:
		return exp.UTC().Format("2006-01-02") + " (" + strconv.Itoa(days) + " days)", "chip chip--error"
	case days <= 30:
		return exp.UTC().Format("2006-01-02") + " (" + strconv.Itoa(days) + " days)", "chip chip--warn"
	}
	return exp.UTC().Format("2006-01-02"), ""
}

var profilesTemplate = template.Must(template.New("prof").Parse(`<!doctype html>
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
<header class="topbar"><div class="wrap bar">
<span class="brand">Cirak</span>
<nav aria-label="Main"><ul>
<li><a href="/">Overview</a></li>
<li><a href="/sessions">Sessions</a></li>
<li><a href="/audit">Audit</a></li>
<li><a href="/health">Health</a></li>
</ul></nav>
<span class="spacer"></span>
{{if .Operator}}<span class="label" id="operator">{{.Operator}}</span>
{{end}}{{if .Label}}<span class="label" id="instance">{{.Label}}</span>
{{end}}<button class="btn" type="button" id="theme" title="Switch between the dark and the light theme" hidden>Theme</button>
</div></header>
<main id="content" tabindex="-1" class="wrap">
<section aria-labelledby="h-main" class="cards">
{{if .Note}}<h1 id="h-main">Harness profiles</h1>
<div class="card"><div class="state"><h2>Nothing to show</h2><p>{{.Note}}</p></div></div>
{{else if .One}}<h1 id="h-main">Profile <code>{{.One.Name}}</code></h1>
<p class="label"><a href="/profiles">All profiles</a> · version {{.One.Version}}</p>
<div class="card" id="pf-readonly"><p class="label">This page is read-only in this build: the form script is not shipped until the maintainer decides the dashboard script budget (D34, DESIGN-QUESTION 1 of task #1487).{{if .BlockedText}} Changes from the console are also off in this deployment: {{.BlockedText}}.{{end}}</p></div>
<div class="card">
<h2>Settings</h2>
<dl>
<dt>Description</dt><dd>{{if .One.Description}}{{.One.Description}}{{else}}none{{end}}</dd>
<dt>Default Claude model</dt><dd>{{if .One.Model}}<code>{{.One.Model}}</code>{{else}}none{{end}}</dd>
<dt>Git user name</dt><dd>{{if .One.GitName}}{{.One.GitName}}{{else}}none{{end}}</dd>
<dt>Git user email</dt><dd>{{if .One.GitEmail}}{{.One.GitEmail}}{{else}}none{{end}}</dd>
</dl>
</div>
<div class="card" id="pf-opencode">
<h2>OpenCode</h2>
<p class="label">The OpenCode configuration of every new workspace of this profile: provider keys only as references to the secrets below, never a value. A key reference cannot name a secret that holds a harness login (<code>claude_oauth_token</code>, <code>claude_credentials</code>). The rendered file is never shown. A body set or changed after a workspace was created reaches only a new workspace (a restart keeps what the workspace was created with). It is set through <code>POST /profiles/{{.One.Name}}/opencode</code> (no form in this build).</p>
{{if .One.OpenCode}}<pre class="code">{{.One.OpenCode}}</pre>{{else}}<p>No OpenCode body is set.</p>{{end}}
</div>
<div class="card">
<h2>Secrets</h2>
<p class="label">A secret is write-only: it is never shown. Only a fingerprint, the time it was set and its expiry are shown.</p>
{{if .One.Secrets}}<div class="table-wrap" tabindex="0" role="region" aria-labelledby="pf-cap">
<table class="sessions">
<caption class="visually-hidden" id="pf-cap">Secrets of profile {{.One.Name}}</caption>
<thead><tr><th scope="col">Name</th><th scope="col">Fingerprint</th><th scope="col">Set at</th><th scope="col">Expires</th></tr></thead>
<tbody>
{{range .One.Secrets}}<tr data-secret="{{.Name}}"><td><code>{{.Name}}</code></td><td><code>{{.Fingerprint}}</code></td><td>{{.SetAt}}</td><td>{{if .Class}}<span class="{{.Class}}">{{.Expires}}</span>{{else}}{{.Expires}}{{end}}</td></tr>
{{end}}</tbody></table></div>
{{else}}<p>No secret is set.</p>{{end}}
</div>
<div class="card">
<h2>Workspaces</h2>
{{if .One.Workspaces}}<div class="table-wrap" tabindex="0" role="region" aria-labelledby="pw-cap">
<table class="sessions">
<caption class="visually-hidden" id="pw-cap">Workspaces rendered from profile {{.One.Name}}</caption>
<thead><tr><th scope="col">Workspace</th><th scope="col">Version in use</th><th scope="col">Current</th><th scope="col">State</th></tr></thead>
<tbody>
{{range .One.Workspaces}}<tr data-workspace="{{.ID}}"><td><code>{{.ID}}</code></td><td>{{.Used}}</td><td>{{.Current}}</td><td>{{if .Stale}}<span class="chip chip--warn">stale: restart to apply</span>{{else}}current{{end}}</td></tr>
{{end}}</tbody></table></div>
{{else}}<p>No workspace uses this profile.</p>{{end}}
</div>
{{else}}<h1 id="h-main">Harness profiles</h1>
<div class="card">
<p class="label">A profile is configured once here and applied to new workspaces (HP2 renders it; this page only stores it). Secrets are write-only.</p>
<div class="table-wrap" tabindex="0" role="region" aria-labelledby="pl-cap">
<table class="sessions">
<caption class="visually-hidden" id="pl-cap">Harness profiles</caption>
<thead><tr><th scope="col">Name</th><th scope="col">Description</th><th scope="col">Version</th><th scope="col">Secrets</th><th scope="col">Next expiry</th></tr></thead>
<tbody>
{{range .List}}<tr><td><a href="{{.Href}}">{{.Name}}</a></td><td>{{.Description}}</td><td>{{.Version}}</td><td>{{.Secrets}}</td><td>{{.Soonest}}</td></tr>
{{end}}</tbody></table></div>
</div>
{{end}}</section>
</main>
</body>
</html>
`))

// profilesHandler serves GET /profiles; profileHandler serves GET /profiles/{name}.
func (d *dash) profilesHandler(one bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := ""
		if one {
			name = strings.TrimPrefix(r.URL.Path, profilesPrefix)
			if !profileNameRe.MatchString(name) {
				http.NotFound(w, r)
				return
			}
		}
		v := profView{Title: "Harness profiles - Cirak", Operator: operatorFrom(r.Context()), Label: d.label}
		status := http.StatusOK
		if d.profiles == nil {
			v.Note = "Harness profiles are not enabled on this Bridge (workspace.state_dir is not set)."
		} else if m, err := d.profiles.Profiles(r.Context()); err != nil {
			v.Note = "The profiles could not be read just now. Nothing was changed."
			status = http.StatusServiceUnavailable
		} else {
			v.BlockedText = ""
			if m.Blocked != "" {
				v.BlockedText = profileBlockedSentences[m.Blocked]
				if v.BlockedText == "" {
					v.BlockedText = profileBlockedSentences["owner_unknown"]
				}
			}
			now := m.Now
			if now.IsZero() {
				now = time.Now()
			}
			rows := m.Profiles
			if len(rows) > maxProfileRows {
				rows = rows[:maxProfileRows]
			}
			if one {
				for _, p := range rows {
					if p.Name != name {
						continue
					}
					o := &profOne{Name: p.Name, Description: p.Description, Model: p.Model, GitName: p.GitName, GitEmail: p.GitEmail, OpenCode: capText(p.OpenCode, 24<<10), Version: p.Version}
					for i, s := range p.Secrets {
						if i >= maxProfileSecret {
							break
						}
						exp, cls := expiryText(now, s.Expires)
						fp := s.Fingerprint
						if len(fp) != 8 {
							fp = "unknown"
						}
						o.Secrets = append(o.Secrets, profSecretRow{Name: s.Name, Fingerprint: fp, SetAt: s.SetAt.UTC().Format("2006-01-02 15:04 UTC"), Expires: exp, Class: cls})
					}
					for _, w := range p.Workspaces {
						if len(o.Workspaces) >= maxProfileWorkspaces {
							break
						}
						if !profileWorkspaceRe.MatchString(w.ID) || w.Version < 1 {
							continue
						}
						o.Workspaces = append(o.Workspaces, profWorkspaceRow{ID: w.ID, Used: w.Version, Current: p.Version, Stale: p.Version > w.Version})
					}
					v.One, v.Title = o, "Profile "+p.Name+" - Cirak"
				}
				if v.One == nil {
					http.NotFound(w, r)
					return
				}
			} else {
				for _, p := range rows {
					row := profListRow{Name: p.Name, Description: p.Description, Href: profilesPrefix + p.Name, Version: p.Version, Secrets: len(p.Secrets), Soonest: "none entered"}
					var soon time.Time
					for _, s := range p.Secrets {
						if !s.Expires.IsZero() && (soon.IsZero() || s.Expires.Before(soon)) {
							soon = s.Expires
						}
					}
					if t, _ := expiryText(now, soon); !soon.IsZero() {
						row.Soonest = t
					}
					v.List = append(v.List, row)
				}
			}
		}
		var buf bytes.Buffer
		if profilesTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	})
}

// capText bounds what the page prints of a string the source gave it.
func capText(s string, max int) string {
	if len(s) > max {
		for max > 0 && !utf8.RuneStart(s[max]) {
			max-- // never in the middle of a character
		}
		return s[:max]
	}
	return s
}
