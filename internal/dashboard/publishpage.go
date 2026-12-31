package dashboard

import (
	"bytes"
	"html/template"
	"net/http"
	"strconv"
	"time"
)

// PUBLISH-PAGE (#2713, D210): Settings > GitHub as the approved F-Publishing, F-Key and F-Key-None. Four pages: the list (what is set, one switch a project), the key's own page (the only
// place with boxes), the page of the Bridge's own switch, and the page where a project's yes to a public repository is given. Every write is the page script's POST to the same gate
// templates as before (`/publish/token`, `/publish/switch`, `/projects/{name}/publish`); the Bridge checks everything again. Nothing here reads a token.

const (
	publishingKeyRoute     = publishingRoute + "/key"
	publishingReadKeyRoute = publishingRoute + "/readkey"
	publishingOnRoute      = publishingRoute + "/on"
	publishingPublicRoute  = publishingRoute + "/public"
	githubTokenNewURL      = "https://github.com/settings/personal-access-tokens/new"
)

// pubSwitchRow is one project of "Agents may publish".
type pubSwitchRow struct {
	Name, Sub string
	Key       string // PROJECT-KEY: "Own key, works until ..." for a project that publishes with a key of its own; "" for the common key
	On, Yes   bool
}

type pubPage struct {
	Title string
	topBar
	Kind string // list, key, on, project
	Note string // the page says only this

	// list
	KeyWord, KeyButton string
	KeySet             bool
	KeyBlocked         bool // a link or a folder is where the key's file belongs: no button can help
	HowKey             string
	OperatorOn         bool
	FormOn             bool
	Projects           []pubSwitchRow
	How                string
	// the key for reading private projects (CLONE-KEY)
	HasRK, RKForm, RKSet bool
	RKWord, RKButton     string
	NoPub                bool // this Bridge does not publish: the page holds only the reading key
	// key
	KeyReplace bool
	// on
	ShowGuard bool
	YesWord   string // the row "Public projects": who needs the yes ("" when no project is on)

	Script bool
}

// pubDate is "28 March 2027" for a YYYY-MM-DD date; anything else is shown cut, as before.
func pubDate(s string) string {
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.Format("2 January 2006")
	}
	return capText(s, 10)
}

// pubNotRegularWord is what the key's place says when a link or a folder is where its file belongs: saving again cannot help (the Bridge never writes through it).
const pubNotRegularWord = "A link or a folder is where the key's file belongs. Remove it on the host, then add the key."

// pubKeyText is the part of the closed text about the key itself (D223 on #117): what a program that reads it can do, and where it lives.
const pubKeyText = "An agent that reads the key can write the other branches of every project the key covers. This key is its own entry and never a profile's login."

// pubKeyWord says what the publishing key is, in the words of F-Publishing.
func pubKeyWord(p *PublishPage) string {
	switch {
	case p.TokenNotRegular:
		return pubNotRegularWord
	case p.TokenUnusable:
		return "Cannot be used: set it again"
	case p.TokenSet && p.TokenExpired:
		return "Ended on " + pubDate(p.TokenExpires)
	case p.TokenSet && p.TokenExpires != "":
		return "Works until " + pubDate(p.TokenExpires)
	case p.TokenSet:
		return "Set, with no end date"
	}
	return "Not set"
}

// readKeyWord says what the key for reading private projects is, in the words of F-Publishing.
func readKeyWord(k *ReadKeyPage) string {
	switch {
	case k.Unusable:
		return "Cannot be used: set it again"
	case k.Set && k.Expired:
		return "Ended on " + pubDate(k.Expires)
	case k.Set && k.Expires != "":
		return "Works until " + pubDate(k.Expires)
	case k.Set:
		return "Set, with no end date"
	}
	return "Not set"
}

func (d *dash) publishingPageHandler(kind string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.projects == nil {
			http.NotFound(w, r)
			return
		}
		v := pubPage{Kind: kind, topBar: d.topBarIn(r.Context(), "publishing", publishingRoute), Title: "GitHub - Cirak"}
		status := http.StatusOK
		m, err := d.projects.ProjectPages(r.Context())
		switch {
		case err != nil:
			v.Note, status = "Could not be read just now. Nothing was changed.", http.StatusServiceUnavailable
		case m.Publish == nil && m.ReadKey != nil && (kind == "list" || kind == "readkey"):
			v.NoPub = true // the page holds the reading key alone
		case m.Publish == nil:
			v.Note = "Publishing is not switched on for this Bridge."
		case m.Publish.Problem:
			v.Note = "The state of publishing could not be read just now. Nothing was changed."
		}
		if m.ReadKey != nil && v.Note == "" {
			k := m.ReadKey
			v.HasRK, v.RKForm, v.RKSet, v.RKWord = true, k.FormOn, k.Set || k.Unusable, readKeyWord(k)
			v.RKButton = "Add"
			if v.RKSet {
				v.RKButton = "Replace"
			}
		}
		if v.Note == "" && !v.NoPub && err == nil && m.Publish != nil {
			p := m.Publish
			v.FormOn, v.OperatorOn = m.FormOn, p.OperatorOn
			v.KeySet, v.KeyWord, v.KeyReplace = p.TokenSet, pubKeyWord(p), p.TokenSet
			v.KeyButton = "Add"
			if p.TokenSet {
				v.KeyButton = "Replace"
			}
			v.KeyBlocked, v.HowKey = p.TokenNotRegular, pubKeyText
			v.ShowGuard = p.SameUser && !p.OperatorOn
			v.How = pubSaidText
			switch kind {
			case "list", "public":
				n, anyOn, needs := 0, false, []string(nil)
				for _, row := range m.Rows {
					if !projectName(row.Name) || n == maxProjectPageRows {
						continue
					}
					n++
					sw := pubSwitchRow{Name: row.Name, On: row.PublishOn, Sub: capText(remoteNotName(row.Name, row.Remote), 60), Yes: row.Publish != nil && row.Publish.PublicOK}
					if row.Publish != nil && row.Publish.OwnKey {
						_, sw.Key = ProjectKeyWord(true, row.Publish.OwnKeyState, row.Remote)
					}
					if kind == "public" && !sw.On {
						continue
					}
					if sw.On && !sw.Yes {
						needs = append(needs, sw.Name)
					}
					anyOn = anyOn || sw.On
					v.Projects = append(v.Projects, sw)
				}
				switch {
				case !anyOn:
				case len(needs) == 0:
					v.YesWord = "Your yes is given"
				case len(needs) == 1:
					v.YesWord = needs[0] + " needs your yes"
				case len(needs) == 2:
					v.YesWord = needs[0] + " and " + needs[1] + " need your yes"
				default:
					v.YesWord = strconv.Itoa(len(needs)) + " projects need your yes"
				}
			}
			v.Script = m.FormOn && (kind == "key" || kind == "on" || (p.TokenSet && len(v.Projects) > 0))
		}
		if kind == "readkey" {
			v.Script = false
			if v.Note == "" && !v.HasRK {
				v.Note = "Reading private projects is not switched on for this Bridge."
			}
			v.Script = v.Note == "" && v.RKForm
		}
		if v.Note != "" {
			v.Script = false
		}
		var buf bytes.Buffer
		if publishingTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	})
}

var publishingTemplate = template.Must(template.New("publishing").Funcs(langFuncs).Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
</head>
<body>
<a class="skip" href="#content">Skip to content</a>
` + siteHeader + sideOpen + `<main id="content" tabindex="-1" class="wrap"{{with .ContentEN}} lang="{{.}}"{{end}}>
<section aria-labelledby="h-main" class="cards">
{{if eq .Kind "list"}}<p class="back"><a href="/settings">Settings</a></p>
<h1 id="h-main">GitHub</h1>
{{if .Note}}<p class="label">{{.Note}}</p>
{{else}}{{if and (not .KeySet) (not .NoPub)}}<p class="label">With a key, agents can put their work on GitHub as a draft. You decide what is merged.</p>
{{end}}<h2>Keys</h2>
<ul class="srows">{{if not .NoPub}}<li><div class="srow" id="pub-key"><span class="sname">Publishing<span class="sub">{{.KeyWord}}</span></span>{{if and .FormOn (not .KeyBlocked)}}<a class="btn" href="` + publishingKeyRoute + `">{{.KeyButton}}</a>{{end}}</div></li>{{end}}{{if .HasRK}}<li><div class="srow" id="pub-readkey"><span class="sname">Reading private projects<span class="sub">{{.RKWord}}</span></span>{{if .RKForm}}<a class="btn" href="` + publishingReadKeyRoute + `">{{.RKButton}}</a>{{end}}</div></li>{{end}}</ul>
{{if not .NoPub}}{{if not .OperatorOn}}<h2>Off for the whole Cirak</h2>
<ul class="srows"><li><div class="srow" id="pub-bridge"><span class="sname">Nothing is published<span class="sub">The projects below wait until it is on.</span></span>{{if .FormOn}}<a class="btn" href="` + publishingOnRoute + `">Turn on</a>{{end}}</div></li></ul>
{{end}}<h2>Agents may publish</h2>
{{if not .KeySet}}<p class="label">Add the publishing key first.</p>
{{else if not .Projects}}<p class="label">No project yet.</p>
{{else}}<ul class="srows" id="pub-projects">
{{range $i, $p := .Projects}}{{with $p}}<li><label class="srow" for="pub-sw-{{$i}}"><span class="sname">{{.Name}}{{if .Sub}}<span class="sub">{{.Sub}}</span>{{end}}{{if .Key}}<span class="sub">{{.Key}}</span>{{end}}</span><input id="pub-sw-{{$i}}" type="checkbox" data-pubsw="{{.Name}}"{{if .On}} checked{{end}}{{if not $.FormOn}} disabled{{end}}></label></li>{{end}}
{{end}}</ul>
{{if .YesWord}}<ul class="srows"><li><a class="srow" id="pub-public-row" href="` + publishingPublicRoute + `"><span class="sname">Public projects</span><span class="sval">{{.YesWord}}</span></a></li></ul>
{{end}}{{end}}{{end}}<p class="label" id="pub-result" role="status" aria-live="polite"></p>
{{if not .NoPub}}<details class="rest rest--link"><summary>What agents can do on GitHub</summary><p class="label">{{.How}}</p><p class="label">{{.HowKey}}</p>{{if and .OperatorOn .FormOn}}<p><a class="lnk" href="` + publishingOnRoute + `">Turn off for the whole Cirak</a></p>{{end}}</details>{{end}}
{{end}}
{{else if eq .Kind "readkey"}}<p class="back"><a href="` + publishingRoute + `">GitHub</a></p>
<h1 id="h-main">{{if .RKSet}}Replace{{else}}Add{{end}} the key for reading private projects</h1>
{{if .Note}}<p class="label">{{.Note}}</p>
{{else if not .RKForm}}<p class="label">Changing the key from the console is not switched on.</p>
{{else}}<p class="label">Cirak uses it only to read a project from GitHub when it is added, and to bring it up to date. Agents cannot read it.</p>
<form id="pub-token-form" class="pform" data-next="1" action="/clone-key" method="post">
<fieldset>
<div class="field"><label for="pub-token">New key</label><input id="pub-token" name="value" type="password" autocomplete="off" spellcheck="false" class="input"><span class="field-hint">It is never shown again.</span></div>
<div class="field"><label for="pub-expires">Works until</label><input id="pub-expires" name="expires" type="date" autocomplete="off" class="input"></div>
<section class="callout"><strong>No key yet?</strong><p class="label">Make a fine-grained token on GitHub. Choose the private projects to read, then Contents: read only.</p><a href="` + githubTokenNewURL + `" class="lnk" rel="noopener noreferrer">Open GitHub</a></section>
<p><button class="btn btn--primary" type="submit" id="pub-token-go" hidden>Save</button> <a class="btn" href="` + publishingRoute + `">Cancel</a></p>
</fieldset>
</form>
{{if .RKSet}}<p><button class="quiet" type="button" id="pub-token-clear" hidden>Remove this key</button></p>
{{end}}<p class="label" id="pub-result" role="status" aria-live="polite"></p>
<p><a class="btn" id="pub-back" href="` + publishingRoute + `" hidden>Back to GitHub</a></p>
<noscript><p class="label">Saving needs the page script.</p></noscript>
{{end}}
{{else if eq .Kind "key"}}<p class="back"><a href="` + publishingRoute + `">GitHub</a></p>
<h1 id="h-main">{{if .KeyReplace}}Replace{{else}}Add{{end}} the publishing key</h1>
{{if .Note}}<p class="label">{{.Note}}</p>
{{else if .KeyBlocked}}<p class="label">{{.KeyWord}}</p>
{{else if not .FormOn}}<p class="label">Changing the key from the console is not switched on.</p>
{{else}}{{if .KeyReplace}}<p class="label">The key you have keeps working until you save.</p>
{{end}}<form id="pub-token-form" class="pform" data-next="1" action="/publish/token" method="post">
<fieldset>
<div class="field"><label for="pub-token">New key</label><input id="pub-token" name="value" type="password" autocomplete="off" spellcheck="false" class="input"><span class="field-hint">It is never shown again.</span></div>
<div class="field"><label for="pub-expires">Works until</label><input id="pub-expires" name="expires" type="date" autocomplete="off" class="input"></div>
<section class="callout"><strong>No key yet?</strong><p class="label">Make a fine-grained token on GitHub. Choose your projects, then Contents and Pull requests: read and write.</p><a href="` + githubTokenNewURL + `" class="lnk" rel="noopener noreferrer">Open GitHub</a></section>
<p><button class="btn btn--primary" type="submit" id="pub-token-go" hidden>Save</button> <a class="btn" href="` + publishingRoute + `">Cancel</a></p>
</fieldset>
</form>
{{if .KeySet}}<p><button class="quiet" type="button" id="pub-token-clear" hidden>Remove this key</button></p>
{{end}}<p class="label" id="pub-result" role="status" aria-live="polite"></p>
<p><a class="btn" id="pub-back" href="` + publishingRoute + `" hidden>Back to GitHub</a></p>
<noscript><p class="label">Saving needs the page script.</p></noscript>
{{end}}
{{else if eq .Kind "on"}}<p class="back"><a href="` + publishingRoute + `">GitHub</a></p>
<h1 id="h-main">{{if .OperatorOn}}Turn off{{else}}Turn on{{end}} for the whole Cirak</h1>
{{if .Note}}<p class="label">{{.Note}}</p>
{{else if not .FormOn}}<p class="label">Changing this from the console is not switched on.</p>
{{else}}<form id="pub-op-form" class="pform" data-next="1" action="/publish/switch" method="post" data-on="{{if .OperatorOn}}1{{else}}0{{end}}">
<fieldset>
{{if .ShowGuard}}<p class="label">A program on this server may be able to read the key. Turn on only when both are true. Cirak cannot check either.</p>
<div class="field"><label class="check"><input id="pub-one-repo" type="checkbox"><span>The key is a fine-grained token for the projects I chose, and nothing more.</span></label></div>
<div class="field"><label class="check"><input id="pub-ruleset" type="checkbox"><span>The main branch of those projects is protected by a ruleset.</span></label></div>
{{end}}<p><button class="btn btn--primary" type="submit" id="pub-op-go" hidden>{{if .OperatorOn}}Turn off{{else}}Turn on{{end}}</button> <a class="btn" href="` + publishingRoute + `">Cancel</a></p>
</fieldset>
</form>
<p class="label" id="pub-result" role="status" aria-live="polite"></p>
<p><a class="btn" id="pub-back" href="` + publishingRoute + `" hidden>Back to GitHub</a></p>
<noscript><p class="label">This needs the page script.</p></noscript>
{{end}}
{{else}}<p class="back"><a href="` + publishingRoute + `">GitHub</a></p>
<h1 id="h-main">Public repositories</h1>
{{if .Note}}<p class="label">{{.Note}}</p>
{{else if not .FormOn}}<p class="label">Changing this from the console is not switched on.</p>
{{else}}<p class="label">A branch is read by everyone the moment it is pushed. Say yes only for a project that is public, or that you do not know to be private.</p>
{{if .Projects}}<ul class="srows" id="pub-yes">
{{range $i, $p := .Projects}}<li><label class="srow" for="pub-yes-{{$i}}"><span class="sname">{{$p.Name}}<span class="sub">Yes, publish to it anyway</span></span><input id="pub-yes-{{$i}}" type="checkbox" data-pubyes="{{$p.Name}}"{{if $p.Yes}} checked{{end}}></label></li>
{{end}}</ul>
{{else}}<p class="label">No project is on yet.</p>
{{end}}<p class="label" id="pub-result" role="status" aria-live="polite"></p>
{{end}}
{{end}}</section>
</main>` + sideClose + `
{{if .Script}}<script src="/` + scriptPublish + `"></script>
{{end}}</body>
</html>`))
