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
)

// ADR-038 A2 HP1 (D90): the harness profile pages. The dashboard stays read-only: these pages READ the profiles through a separate read-only interface and carry
// forms whose script POSTs to the console gate (never to this server, which refuses every method but GET and HEAD). A secret is WRITE-ONLY: the model carries only
// its name, a fingerprint, the set-at time and the expiry; there is no field in which a value could travel, and no input of the page is ever pre-filled with one.

// ProfileSecretRow is one secret as the page shows it: never its value.
type ProfileSecretRow struct {
	Name        string
	Fingerprint string
	SetAt       time.Time
	Expires     time.Time // zero: none entered
}

// ProfileRow is one profile.
type ProfileRow struct {
	Name, Description string
	Version           int
	Model             string
	GitName, GitEmail string
	Secrets           []ProfileSecretRow
}

// ProfilesModel is what a source of the pages returns.
type ProfilesModel struct {
	Profiles []ProfileRow
	Now      time.Time
	// Blocked is a closed word (same_user, owner_unknown) when the Bridge refuses profile changes in this deployment: the forms are then shown disabled with the reason.
	Blocked string
}

// ProfilesSource is the read-only reader of the pages. Its method set is pinned by a test and carries no write method.
type ProfilesSource interface {
	Profiles(ctx context.Context) (ProfilesModel, error)
}

const (
	profilesRoute    = "/profiles"
	profilesPrefix   = "/profiles/"
	scriptProfiles   = "dashboard-profiles.js"
	maxProfileRows   = 64
	maxProfileSecret = 32
)

var profileNameRe = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

var profileBlockedSentences = map[string]string{
	"same_user":     "the harness server runs as the same user as the Bridge, so a process of that user could read the secret files",
	"owner_unknown": "who runs the harness server could not be determined, so profile changes are refused (fail closed)",
}

type profView struct {
	Title, Operator, Label string
	Note                   string
	BlockedText            string
	Writable               bool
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
	Version                                     int
	Secrets                                     []profSecretRow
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
{{if .BlockedText}}<div class="card"><p class="label" id="pf-blocked">Changes from the console are off in this deployment: {{.BlockedText}}. The forms below are disabled.</p></div>
{{end}}<div class="card">
<h2>Settings</h2>
<form id="pf-fields" data-profile="{{.One.Name}}" data-version="{{.One.Version}}" autocomplete="off">
<p><label>Description <input type="text" id="pf-description" maxlength="200" value="{{.One.Description}}"{{if not .Writable}} disabled{{end}}></label></p>
<p><label>Default Claude model <input type="text" id="pf-model" maxlength="64" value="{{.One.Model}}"{{if not .Writable}} disabled{{end}}></label></p>
<p><label>Git user name <input type="text" id="pf-git-name" maxlength="100" value="{{.One.GitName}}"{{if not .Writable}} disabled{{end}}></label></p>
<p><label>Git user email <input type="text" id="pf-git-email" maxlength="100" value="{{.One.GitEmail}}"{{if not .Writable}} disabled{{end}}></label></p>
<p><button class="btn btn--primary" type="submit" id="pf-save"{{if not .Writable}} disabled{{end}}>Save settings</button> <span class="label" id="pf-fields-result" role="status"></span></p>
</form>
</div>
<div class="card">
<h2>Secrets</h2>
<p class="label">A secret is write-only: it is set, replaced or deleted here and never shown again. Only a fingerprint, the time it was set and its expiry are shown.</p>
{{if .One.Secrets}}<div class="table-wrap" tabindex="0" role="region" aria-labelledby="pf-cap">
<table class="sessions">
<caption class="visually-hidden" id="pf-cap">Secrets of profile {{.One.Name}}</caption>
<thead><tr><th scope="col">Name</th><th scope="col">Fingerprint</th><th scope="col">Set at</th><th scope="col">Expires</th><th scope="col">Actions</th></tr></thead>
<tbody>
{{range .One.Secrets}}<tr data-secret="{{.Name}}"><td><code>{{.Name}}</code></td><td><code>{{.Fingerprint}}</code></td><td>{{.SetAt}}</td><td>{{if .Class}}<span class="{{.Class}}">{{.Expires}}</span>{{else}}{{.Expires}}{{end}}</td><td><button class="btn pf-del" type="button" data-secret="{{.Name}}"{{if not $.Writable}} disabled{{end}} hidden>Delete</button></td></tr>
{{end}}</tbody></table></div>
{{else}}<p>No secret is set.</p>{{end}}
<form id="pf-secret" data-profile="{{.One.Name}}" autocomplete="off">
<p><label>Secret name <input type="text" id="pf-sname" maxlength="32" pattern="[a-z0-9_]{1,32}" placeholder="github_token"{{if not .Writable}} disabled{{end}}></label></p>
<p><label>Value <input type="password" id="pf-svalue" maxlength="1024" autocomplete="new-password" spellcheck="false"{{if not .Writable}} disabled{{end}}></label></p>
<p><label>Expires (optional, a date) <input type="date" id="pf-sexpires"{{if not .Writable}} disabled{{end}}></label></p>
<p><button class="btn btn--primary" type="submit" id="pf-set" data-action="set"{{if not .Writable}} disabled{{end}}>Set</button> <button class="btn" type="button" id="pf-replace" data-action="replace"{{if not .Writable}} disabled{{end}}>Replace</button> <span class="label" id="pf-secret-result" role="status"></span></p>
</form>
</div>
<noscript><p class="label">Changing a profile from the console needs the page script.</p></noscript>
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
{{if .One}}<script src="/` + scriptProfiles + `"></script>
{{end}}</body>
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
			v.Writable = m.Blocked == ""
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
					o := &profOne{Name: p.Name, Description: p.Description, Model: p.Model, GitName: p.GitName, GitEmail: p.GitEmail, Version: p.Version}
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
