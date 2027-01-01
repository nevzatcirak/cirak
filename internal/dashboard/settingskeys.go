package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// SETTINGS-S4 (D200, D202): the list of the settings the console may change without a second yes, in the look of F-Settings. SETTINGS-S5 (task #2941): each in plain words, with its value and
// where it comes from, and for one that can be changed here a Change in the look of F-Apply (what changes, when it takes effect, what happens when Cirak does not start with it). The change is
// one POST to the gate's settings template, which reaches only the Bridge's settings socket; the Bridge's Changer decides everything again. A change that widens is refused there
// (second_yes_needed) and the page says what that needs (D200 (1)): a fresh sign-in, which this console cannot ask yet. Its texts are the catalogue's (LANG-1).

const settingsKeysRoute = "/settings/keys"

// SettingsRow is one free key: its name, the value in force as shown (a secret only as set or unset), where it comes from and its state as a closed word. Kind is the value's kind as the
// Change takes it (bool, int, text or list; any other word: no Change); Field is the whole value the Change's field starts with (a non-secret key's), Items the entries of a list.
type SettingsRow struct {
	Key, Value, Source, State string
	Kind, Field               string
	Default                   string // what applies when it is not set, where the program knows it (a non-secret key's documented default); "" when it does not
	Items                     []string
}

// SettingsListSource is the read-only reader of that list. It carries no write method. Nil: the route answers 404.
type SettingsListSource interface {
	SettingsRows(ctx context.Context) []SettingsRow
}

// settingsKeyTexts say each closed state in one short sentence.
var settingsKeyTexts = map[string]string{
	"changeable":         "skeys.state.changeable",
	"set_where_started":  "skeys.state.set_where_started",
	"locked_by_operator": "skeys.state.locked_by_operator",
	"restart_needed":     "skeys.state.restart_needed",
	"no_settings_dir":    "skeys.state.no_settings_dir",
}

// SettingsStateWords are the closed states the page has a sentence for, sorted; a test of the command ties them to the states of the core.
func SettingsStateWords() []string {
	var out []string
	for k := range settingsKeyTexts {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// settingsSources say where a value comes from (config.Source's closed words).
var settingsSources = map[string]string{
	"default": "skeys.src.default", "config file": "skeys.src.file", "overlay": "skeys.src.overlay", "environment": "skeys.src.started", "flag": "skeys.src.started",
}

// settingsKinds are the kinds the Change has a field for.
var settingsKinds = map[string]bool{"bool": true, "int": true, "text": true, "list": true}

// settingsRefusals are the closed words a change can be refused with: the Changer's codes (config.Change*) and the gate's word for a body of another shape. The script has a sentence for each.
var settingsRefusals = []string{"unknown_key", "not_changeable", "second_yes_needed", "set_where_started", "locked_by_operator", "invalid_value", "unchanged", "restart_pending", "no_settings_dir",
	"write_failed", "overlay_unreadable", "json"}

// SettingsRefusalWords are those words; a test of the command ties them to the Changer's.
func SettingsRefusalWords() []string { return append([]string(nil), settingsRefusals...) }

// settingsScriptWords are the other words of the script: what it says while it sends, after a change, after nothing was changed, and when nothing answered.
var settingsScriptWords = []string{"saving", "saved", "nothing", "network", "unreachable", "refused"}

// settingsWordKey is the part of a catalogue key that names a setting: its path with "_" for ".".
func settingsWordKey(path string) string { return strings.ReplaceAll(path, ".", "_") }

// settingsText is the text of a setting's own key in l, or "" when the catalogue has none.
func settingsText(l i18n.Lang, family, path string) string {
	k := family + settingsWordKey(path)
	if s := l.T(k); s != k {
		return s
	}
	return ""
}

func (d *dash) changeOn() bool { return d.settingsChangeOn != nil && d.settingsChangeOn() }

// canChange says the row has a Change: it is changeable and its kind has a field.
func canChange(r SettingsRow) bool {
	return r.State == "changeable" && settingsKinds[r.Kind] && !tooLong(r)
}

// maxSettingsField is the size of the Change's text field (its maxlength).
const maxSettingsField = 1024

// tooLong is a text value longer than the Change's field (FIX-2958, E's P3-1 in #2965): the field would cut it and a save would write it cut, so it is offered no Change; the row says why.
func tooLong(r SettingsRow) bool { return r.Kind == "text" && len(fieldOf(r)) > maxSettingsField }

// fieldOf is what the Change's field starts with: the whole value, else the shown one.
func fieldOf(r SettingsRow) string {
	if r.Field != "" {
		return r.Field
	}
	return r.Value
}

// countChangeable is the number of rows with a Change.
func countChangeable(rows []SettingsRow) int {
	n := 0
	for _, r := range rows {
		if canChange(r) {
			n++
		}
	}
	return n
}

type settingsKeyRow struct {
	ID, Key, Name, Value, State string
	Change                      bool
	Kind, What, Wider, Field    string
	TooLong                     string // a text value longer than the field: why it has no Change
	On                          bool
}

type settingsKeysPage struct {
	Title string
	topBar
	Rows   []settingsKeyRow
	Note   string
	Script bool
	Words  string
}

// settingsShown is the value as the list says it: on or off for a switch, the entries of a list, "not set" for nothing.
func settingsShown(l i18n.Lang, r SettingsRow) string {
	v := r.Value
	switch {
	case r.Kind == "bool" && v == "1":
		v = l.T("skeys.on")
	case r.Kind == "bool" && v == "0":
		v = l.T("skeys.off")
	case r.Kind == "list":
		v = strings.Join(r.Items, ", ")
	}
	if v == "" {
		if d := r.Default; d != "" {
			switch {
			case r.Kind == "bool" && d == "1":
				d = l.T("skeys.on")
			case r.Kind == "bool" && d == "0":
				d = l.T("skeys.off")
			}
			return l.T("skeys.unset.default", capText(d, 80))
		}
		return l.T("skeys.unset")
	}
	return capText(v, 120)
}

func (d *dash) settingsKeysHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.settingsList == nil {
			http.NotFound(w, r)
			return
		}
		ctx := r.Context()
		v := settingsKeysPage{topBar: d.topBarIn(ctx, "settings", settingsKeysRoute)}
		l := v.Lang
		v.Title = l.T("skeys.title")
		on := d.changeOn()
		for i, row := range d.settingsList.SettingsRows(ctx) {
			key, ok := settingsKeyTexts[row.State]
			if !ok {
				key = "skeys.state.unknown"
			}
			src, ok := settingsSources[row.Source]
			if !ok {
				src = "skeys.src.unknown"
			}
			name := settingsText(l, "skeys.name.", row.Key)
			if name == "" {
				name = row.Key
			}
			kr := settingsKeyRow{ID: "sk" + strconv.Itoa(i), Key: capText(row.Key, 80), Name: capText(name, 120), Value: settingsShown(l, row), State: l.T("skeys.from", l.T(key), l.T(src))}
			if on && canChange(row) {
				kr.Change, kr.Kind, v.Script = true, row.Kind, true
				kr.What, kr.Wider = settingsText(l, "skeys.what.", row.Key), settingsText(l, "skeys.wider.", row.Key)
				switch row.Kind {
				case "bool":
					kr.On = row.Value == "1"
				case "list":
					kr.Field = strings.Join(row.Items, "\n")
				default:
					kr.Field = fieldOf(row) // never longer than the field: a longer one has no Change
				}
			} else if on && row.State == "changeable" && tooLong(row) {
				kr.TooLong = l.T("skeys.toolong", maxSettingsField)
			}
			v.Rows = append(v.Rows, kr)
		}
		if len(v.Rows) == 0 {
			v.Note = l.T("skeys.none")
		}
		if v.Script {
			words := map[string]string{}
			for _, k := range settingsScriptWords {
				words[k] = l.T("skeys.w." + k)
			}
			for _, k := range settingsRefusals {
				words["r."+k] = l.T("skeys.r." + k)
			}
			b, _ := json.Marshal(words)
			v.Words = string(b)
		}
		var buf bytes.Buffer
		if settingsKeysTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(buf.Bytes())
	})
}

var settingsKeysTemplate = template.Must(template.New("settingskeys").Funcs(langFuncs).Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
<link rel="stylesheet" href="/look.css">
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + sideOpen + `<main id="content" tabindex="-1" class="wrap">
<section aria-labelledby="h-main" class="cards">
<p class="back"><a href="/settings">{{t .Lang "skeys.back"}}</a></p>
<h1 id="h-main">{{t .Lang "skeys.h"}}</h1>
{{if .Note}}<p class="label">{{.Note}}</p>{{end}}<ul class="srows">{{range .Rows}}<li id="{{.ID}}"><div class="srow"><span class="sname">{{.Name}}</span><span class="sval">{{.Value}}</span></div>
{{if not .Change}}<p class="label snote">{{.State}} <code>{{.Key}}</code></p>
{{end}}{{with .TooLong}}<p class="label">{{.}}</p>
{{end}}{{if .Change}}<details class="skc"><summary class="lnk">{{t $.Lang "skeys.change"}}</summary>
<form class="skform" id="{{.ID}}-form" data-key="{{.Key}}" data-kind="{{.Kind}}">
<p class="label snote">{{.State}} <code>{{.Key}}</code></p>
{{with .What}}<p>{{.}}</p>
{{end}}{{with .Wider}}<p class="label">{{.}}</p>
{{end}}<p><label for="{{.ID}}-v">{{t $.Lang "skeys.newvalue"}}</label><br>
{{if eq .Kind "bool"}}<select id="{{.ID}}-v" name="v"><option value="1"{{if .On}} selected{{end}}>{{t $.Lang "skeys.on"}}</option><option value="0"{{if not .On}} selected{{end}}>{{t $.Lang "skeys.off"}}</option></select></p>
{{else if eq .Kind "int"}}<input id="{{.ID}}-v" name="v" type="number" step="1" inputmode="numeric" value="{{.Field}}"></p>
{{else if eq .Kind "list"}}<textarea id="{{.ID}}-v" name="v" rows="4" aria-describedby="{{.ID}}-lh">{{.Field}}</textarea></p>
<p class="label" id="{{.ID}}-lh">{{t $.Lang "skeys.oneperline"}}</p>
{{else}}<input id="{{.ID}}-v" name="v" type="text" maxlength="1024" value="{{.Field}}"></p>
{{end}}<p class="label">{{t $.Lang "skeys.when"}}</p>
<p class="label">{{t $.Lang "skeys.putback"}}</p>
<p><button class="btn" type="submit">{{t $.Lang "skeys.save"}}</button></p>
<p class="label" id="{{.ID}}-out" role="status" aria-live="polite"></p>
</form></details>
{{end}}</li>
{{end}}</ul>
</section>
</main>` + sideClose + `
{{if .Script}}<div id="sk-words" hidden data-words="{{.Words}}"></div>
<script src="/` + scriptSettings + `"></script>
{{end}}</body>
</html>
`))
