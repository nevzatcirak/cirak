package dashboard

import (
	"bytes"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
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
	// Words are the script's sentences as JSON for a page that is not English ("" in English: the script's own words are the catalogue's English)
	Words map[string]string
}

// pubDate is "28 March 2027" (the day, the month's name in the page's language, the year) for a YYYY-MM-DD date; anything else is shown cut, as before.
func pubDate(l i18n.Lang, s string) string {
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return l.T("date.dmy", t.Day(), l.T("monthl."+strconv.Itoa(int(t.Month()))), t.Year())
	}
	return capText(s, 10)
}

// pubScriptWords are the sentences dashboard-publish.js writes on the new GitHub pages; the short name a script reads one by is the key without "ghp.js.". A page that loads the script carries them as JSON in #pub-words.
var pubScriptWords = []string{"ghp.js.same_user_unstated", "ghp.js.classic_token", "ghp.js.bad_token", "ghp.js.bad_expiry", "ghp.js.no_store", "ghp.js.publish_disabled", "ghp.js.project_unknown",
	"ghp.js.not_recorded", "ghp.js.busy", "ghp.js.store", "ghp.js.unreach", "ghp.js.refused", "ghp.js.nochange", "ghp.js.working", "ghp.js.noanswer", "ghp.js.keysaved", "ghp.js.keyremoved",
	"ghp.js.off", "ghp.js.on", "ghp.js.tick", "ghp.js.mayon", "ghp.js.mayoff", "ghp.js.stale", "ghp.js.yeson", "ghp.js.yesoff"}

// pubWordsOf is the script's words for the language, English too: the sentences only these pages use are not in the script at all, and the few that the project card shares with them (and that it
// writes in English until LANG-2b) have the catalogue's English as their default there (a test holds it).
func pubWordsOf(l i18n.Lang) map[string]string {
	m := make(map[string]string, len(pubScriptWords))
	for _, k := range pubScriptWords {
		if f, ok := i18n.Raw(l, k); ok {
			m[strings.TrimPrefix(k, "ghp.js.")] = f[len(f)-1]
		}
	}
	return m
}

// keyWord says what a key is: the same words for the publishing key and the key for reading private projects (F-Publishing). notRegular is true for a link or a folder in the key's place.
func keyWord(l i18n.Lang, set, unusable, notRegular, expired bool, expires string) string {
	switch {
	case notRegular:
		return l.T("ghp.key.notregular")
	case unusable:
		return l.T("ghp.key.unusable")
	case set && expired:
		return l.T("ghp.key.ended", pubDate(l, expires))
	case set && expires != "":
		return l.T("ghp.key.until", pubDate(l, expires))
	case set:
		return l.T("ghp.key.noend")
	}
	return l.T("ghp.key.none")
}

// pubKeyWord says what the publishing key is, in the words of F-Publishing.
func pubKeyWord(l i18n.Lang, p *PublishPage) string {
	return keyWord(l, p.TokenSet, p.TokenUnusable, p.TokenNotRegular, p.TokenExpired, p.TokenExpires)
}

// readKeyWord says what the key for reading private projects is, in the words of F-Publishing.
func readKeyWord(l i18n.Lang, k *ReadKeyPage) string {
	return keyWord(l, k.Set, k.Unusable, false, k.Expired, k.Expires)
}

func (d *dash) publishingPageHandler(kind string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.projects == nil {
			http.NotFound(w, r)
			return
		}
		v := pubPage{Kind: kind, topBar: d.topBarIn(r.Context(), "publishing", publishingRoute), Title: ""}
		l := v.Lang
		v.Title = l.T("ghp.pagetitle")
		status := http.StatusOK
		m, err := d.projects.ProjectPages(r.Context())
		switch {
		case err != nil:
			v.Note, status = l.T("ghp.note.unread"), http.StatusServiceUnavailable
		case m.Publish == nil && m.ReadKey != nil && (kind == "list" || kind == "readkey"):
			v.NoPub = true // the page holds the reading key alone
		case m.Publish == nil:
			v.Note = l.T("ghp.note.off")
		case m.Publish.Problem:
			v.Note = l.T("ghp.note.problem")
		}
		if m.ReadKey != nil && v.Note == "" {
			k := m.ReadKey
			v.HasRK, v.RKForm, v.RKSet, v.RKWord = true, k.FormOn, k.Set || k.Unusable, readKeyWord(l, k)
			v.RKButton = l.T("ghp.add")
			if v.RKSet {
				v.RKButton = l.T("ghp.replace")
			}
		}
		if v.Note == "" && !v.NoPub && err == nil && m.Publish != nil {
			p := m.Publish
			v.FormOn, v.OperatorOn = m.FormOn, p.OperatorOn
			v.KeySet, v.KeyWord, v.KeyReplace = p.TokenSet, pubKeyWord(l, p), p.TokenSet
			v.KeyButton = l.T("ghp.add")
			if p.TokenSet {
				v.KeyButton = l.T("ghp.replace")
			}
			v.KeyBlocked, v.HowKey = p.TokenNotRegular, l.T("ghp.key.text")
			v.ShowGuard = p.SameUser && !p.OperatorOn
			v.How = l.T("ghp.how", "<type>/cirak-<workspace>", "<type>/cirak-<workspace>-<agent>")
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
						sw.Key = projectKeyShort(l, row.Publish.OwnKeyState, row.Remote)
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
					v.YesWord = l.T("ghp.yes.given")
				case len(needs) == 1:
					v.YesWord = l.T("ghp.yes.one", needs[0])
				case len(needs) == 2:
					v.YesWord = l.T("ghp.yes.two", needs[0], needs[1])
				default:
					v.YesWord = l.T("ghp.yes.many", strconv.Itoa(len(needs)))
				}
			}
			v.Script = m.FormOn && (kind == "key" || kind == "on" || (p.TokenSet && len(v.Projects) > 0))
		}
		if kind == "readkey" {
			v.Script = false
			if v.Note == "" && !v.HasRK {
				v.Note = l.T("ghp.note.readoff")
			}
			v.Script = v.Note == "" && v.RKForm
		}
		if v.Note != "" {
			v.Script = false
		}
		if v.Script {
			v.Words = pubWordsOf(l) // only a page that loads the script carries its words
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
<script src="/theme.js"></script>{{with .Words}}
<script type="application/json" id="pub-words">{{.}}</script>{{end}}
<link rel="stylesheet" href="/look.css">
</head>
<body>
<a class="skip" href="#content">{{t $.Lang "frame.skip"}}</a>
` + siteHeader + sideOpen + `<main id="content" tabindex="-1" class="wrap">
<section aria-labelledby="h-main" class="cards">
{{if eq .Kind "list"}}<p class="back"><a href="/settings">{{t $.Lang "settings.title"}}</a></p>
<h1 id="h-main">{{t $.Lang "ghp.h"}}</h1>
{{if .Note}}<p class="label">{{.Note}}</p>
{{else}}{{if and (not .KeySet) (not .NoPub)}}<p class="label">{{t $.Lang "ghp.intro"}}</p>
{{end}}<h2>{{t $.Lang "ghp.keys.h"}}</h2>
<ul class="srows">{{if not .NoPub}}<li><div class="srow" id="pub-key"><span class="sname">{{t $.Lang "ghp.row.publishing"}}<span class="sub">{{.KeyWord}}</span></span>{{if and .FormOn (not .KeyBlocked)}}<a class="btn" href="` + publishingKeyRoute + `">{{.KeyButton}}</a>{{end}}</div></li>{{end}}{{if .HasRK}}<li><div class="srow" id="pub-readkey"><span class="sname">{{t $.Lang "ghp.row.reading"}}<span class="sub">{{.RKWord}}</span></span>{{if .RKForm}}<a class="btn" href="` + publishingReadKeyRoute + `">{{.RKButton}}</a>{{end}}</div></li>{{end}}</ul>
{{if not .NoPub}}{{if not .OperatorOn}}<h2>{{t $.Lang "ghp.off.h"}}</h2>
<ul class="srows"><li><div class="srow" id="pub-bridge"><span class="sname">{{t $.Lang "ghp.off.t"}}<span class="sub">{{t $.Lang "ghp.off.sub"}}</span></span>{{if .FormOn}}<a class="btn" href="` + publishingOnRoute + `">{{t $.Lang "ghp.turnon"}}</a>{{end}}</div></li></ul>
{{end}}<h2>{{t $.Lang "ghp.may.h"}}</h2>
{{if not .KeySet}}<p class="label">{{t $.Lang "ghp.addfirst"}}</p>
{{else if not .Projects}}<p class="label">{{t $.Lang "ghp.noproj"}}</p>
{{else}}<ul class="srows" id="pub-projects">
{{range $i, $p := .Projects}}{{with $p}}<li><label class="srow" for="pub-sw-{{$i}}"><span class="sname">{{.Name}}{{if .Sub}}<span class="sub">{{.Sub}}</span>{{end}}{{if .Key}}<span class="sub">{{.Key}}</span>{{end}}</span><input id="pub-sw-{{$i}}" type="checkbox" data-pubsw="{{.Name}}"{{if .On}} checked{{end}}{{if not $.FormOn}} disabled{{end}}></label></li>{{end}}
{{end}}</ul>
{{if .YesWord}}<ul class="srows"><li><a class="srow" id="pub-public-row" href="` + publishingPublicRoute + `"><span class="sname">{{t $.Lang "ghp.public.row"}}</span><span class="sval">{{.YesWord}}</span></a></li></ul>
{{end}}{{end}}{{end}}<p class="label" id="pub-result" role="status" aria-live="polite"></p>
{{if not .NoPub}}<details class="rest rest--link"><summary>{{t $.Lang "ghp.what"}}</summary><p class="label">{{.How}}</p><p class="label">{{.HowKey}}</p>{{if and .OperatorOn .FormOn}}<p><a class="lnk" href="` + publishingOnRoute + `">{{t $.Lang "ghp.turnoff.all"}}</a></p>{{end}}</details>{{end}}
{{end}}
{{else if eq .Kind "readkey"}}<p class="back"><a href="` + publishingRoute + `">{{t $.Lang "ghp.h"}}</a></p>
<h1 id="h-main">{{if .RKSet}}{{t $.Lang "ghp.rk.h.replace"}}{{else}}{{t $.Lang "ghp.rk.h.add"}}{{end}}</h1>
{{if .Note}}<p class="label">{{.Note}}</p>
{{else if not .RKForm}}<p class="label">{{t $.Lang "ghp.keychange.off"}}</p>
{{else}}<p class="label">{{t $.Lang "ghp.rk.text"}}</p>
<form id="pub-token-form" class="pform" data-next="1" action="/clone-key" method="post">
<fieldset>
<div class="field"><label for="pub-token">{{t $.Lang "ghp.key.new"}}</label><input id="pub-token" name="value" type="password" autocomplete="off" spellcheck="false" class="input"><span class="field-hint">{{t $.Lang "ghp.key.never"}}</span></div>
<div class="field"><label for="pub-expires">{{t $.Lang "ghp.key.untillabel"}}</label><input id="pub-expires" name="expires" type="date" autocomplete="off" class="input"></div>
<section class="callout"><strong>{{t $.Lang "ghp.nokey.h"}}</strong><p class="label">{{t $.Lang "ghp.nokey.read"}}</p><a href="` + githubTokenNewURL + `" class="lnk" rel="noopener noreferrer">{{t $.Lang "ghp.opengh"}}</a></section>
<p><button class="btn btn--primary" type="submit" id="pub-token-go" hidden>{{t $.Lang "ghp.save"}}</button> <a class="btn" href="` + publishingRoute + `">{{t $.Lang "ghp.cancel"}}</a></p>
</fieldset>
</form>
{{if .RKSet}}<p><button class="quiet" type="button" id="pub-token-clear" hidden>{{t $.Lang "ghp.key.remove"}}</button></p>
{{end}}<p class="label" id="pub-result" role="status" aria-live="polite"></p>
<p><a class="btn" id="pub-back" href="` + publishingRoute + `" hidden>{{t $.Lang "ghp.back"}}</a></p>
<noscript><p class="label">{{t $.Lang "ghp.noscript.save"}}</p></noscript>
{{end}}
{{else if eq .Kind "key"}}<p class="back"><a href="` + publishingRoute + `">{{t $.Lang "ghp.h"}}</a></p>
<h1 id="h-main">{{if .KeyReplace}}{{t $.Lang "ghp.k.h.replace"}}{{else}}{{t $.Lang "ghp.k.h.add"}}{{end}}</h1>
{{if .Note}}<p class="label">{{.Note}}</p>
{{else if .KeyBlocked}}<p class="label">{{.KeyWord}}</p>
{{else if not .FormOn}}<p class="label">{{t $.Lang "ghp.keychange.off"}}</p>
{{else}}{{if .KeyReplace}}<p class="label">{{t $.Lang "ghp.k.keeps"}}</p>
{{end}}<form id="pub-token-form" class="pform" data-next="1" action="/publish/token" method="post">
<fieldset>
<div class="field"><label for="pub-token">{{t $.Lang "ghp.key.new"}}</label><input id="pub-token" name="value" type="password" autocomplete="off" spellcheck="false" class="input"><span class="field-hint">{{t $.Lang "ghp.key.never"}}</span></div>
<div class="field"><label for="pub-expires">{{t $.Lang "ghp.key.untillabel"}}</label><input id="pub-expires" name="expires" type="date" autocomplete="off" class="input"></div>
<section class="callout"><strong>{{t $.Lang "ghp.nokey.h"}}</strong><p class="label">{{t $.Lang "ghp.nokey.pub"}}</p><a href="` + githubTokenNewURL + `" class="lnk" rel="noopener noreferrer">{{t $.Lang "ghp.opengh"}}</a></section>
<p><button class="btn btn--primary" type="submit" id="pub-token-go" hidden>{{t $.Lang "ghp.save"}}</button> <a class="btn" href="` + publishingRoute + `">{{t $.Lang "ghp.cancel"}}</a></p>
</fieldset>
</form>
{{if .KeySet}}<p><button class="quiet" type="button" id="pub-token-clear" hidden>{{t $.Lang "ghp.key.remove"}}</button></p>
{{end}}<p class="label" id="pub-result" role="status" aria-live="polite"></p>
<p><a class="btn" id="pub-back" href="` + publishingRoute + `" hidden>{{t $.Lang "ghp.back"}}</a></p>
<noscript><p class="label">{{t $.Lang "ghp.noscript.save"}}</p></noscript>
{{end}}
{{else if eq .Kind "on"}}<p class="back"><a href="` + publishingRoute + `">{{t $.Lang "ghp.h"}}</a></p>
<h1 id="h-main">{{if .OperatorOn}}{{t $.Lang "ghp.turnoff.all"}}{{else}}{{t $.Lang "ghp.turnon.all"}}{{end}}</h1>
{{if .Note}}<p class="label">{{.Note}}</p>
{{else if not .FormOn}}<p class="label">{{t $.Lang "ghp.change.off"}}</p>
{{else}}<form id="pub-op-form" class="pform" data-next="1" action="/publish/switch" method="post" data-on="{{if .OperatorOn}}1{{else}}0{{end}}">
<fieldset>
{{if .ShowGuard}}<p class="label">{{t $.Lang "ghp.guard.text"}}</p>
<div class="field"><label class="check"><input id="pub-one-repo" type="checkbox"><span>{{t $.Lang "ghp.guard.one"}}</span></label></div>
<div class="field"><label class="check"><input id="pub-ruleset" type="checkbox"><span>{{t $.Lang "ghp.guard.ruleset"}}</span></label></div>
{{end}}<p><button class="btn btn--primary" type="submit" id="pub-op-go" hidden>{{if .OperatorOn}}{{t $.Lang "ghp.turnoff"}}{{else}}{{t $.Lang "ghp.turnon"}}{{end}}</button> <a class="btn" href="` + publishingRoute + `">{{t $.Lang "ghp.cancel"}}</a></p>
</fieldset>
</form>
<p class="label" id="pub-result" role="status" aria-live="polite"></p>
<p><a class="btn" id="pub-back" href="` + publishingRoute + `" hidden>{{t $.Lang "ghp.back"}}</a></p>
<noscript><p class="label">{{t $.Lang "ghp.noscript.this"}}</p></noscript>
{{end}}
{{else}}<p class="back"><a href="` + publishingRoute + `">{{t $.Lang "ghp.h"}}</a></p>
<h1 id="h-main">{{t $.Lang "ghp.pub.h"}}</h1>
{{if .Note}}<p class="label">{{.Note}}</p>
{{else if not .FormOn}}<p class="label">{{t $.Lang "ghp.change.off"}}</p>
{{else}}<p class="label">{{t $.Lang "ghp.pub.text"}}</p>
{{if .Projects}}<ul class="srows" id="pub-yes">
{{range $i, $p := .Projects}}<li><label class="srow" for="pub-yes-{{$i}}"><span class="sname">{{$p.Name}}<span class="sub">{{t $.Lang "ghp.pub.yes"}}</span></span><input id="pub-yes-{{$i}}" type="checkbox" data-pubyes="{{$p.Name}}"{{if $p.Yes}} checked{{end}}></label></li>
{{end}}</ul>
{{else}}<p class="label">{{t $.Lang "ghp.pub.none"}}</p>
{{end}}<p class="label" id="pub-result" role="status" aria-live="polite"></p>
{{end}}
{{end}}</section>
</main>` + sideClose + `
{{if .Script}}<script src="/` + scriptPublish + `"></script>
{{end}}</body>
</html>`))
