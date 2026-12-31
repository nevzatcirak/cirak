package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"sort"
)

// SETTINGS-S4 (D200, D202): the read-only list of the settings the console may change without a second yes, in the look of F-Settings. It changes nothing: the change is the Bridge's settings
// socket, which no page of this slice reaches. Its texts are the catalogue's (LANG-1); the table holds the key of each state's sentence.

const settingsKeysRoute = "/settings/keys"

// SettingsRow is one free key: its name, the value in force as shown (a secret only as set or unset), where it comes from and its state as a closed word.
type SettingsRow struct{ Key, Value, Source, State string }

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

type settingsKeyRow struct{ Name, Value, Source, State string }

type settingsKeysPage struct {
	Title string
	topBar
	Rows []settingsKeyRow
	Note string
}

func (d *dash) settingsKeysHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.settingsList == nil {
			http.NotFound(w, r)
			return
		}
		ctx := r.Context()
		v := settingsKeysPage{topBar: d.topBarFor(ctx, "")}
		v.Title = v.Lang.T("skeys.title")
		for _, row := range d.settingsList.SettingsRows(ctx) {
			key, ok := settingsKeyTexts[row.State]
			if !ok {
				key = "skeys.state.unknown"
			}
			st := v.Lang.T(key)
			v.Rows = append(v.Rows, settingsKeyRow{Name: capText(row.Key, 80), Value: capText(row.Value, 120), Source: capText(row.Source, 20), State: st})
		}
		if len(v.Rows) == 0 {
			v.Note = v.Lang.T("skeys.none")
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
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + `<main id="content" tabindex="-1" class="wrap">
<section aria-labelledby="h-main" class="cards">
<p class="back"><a href="/settings">{{t .Lang "skeys.back"}}</a></p>
<h1 id="h-main">{{t .Lang "skeys.h"}}</h1>
{{if .Note}}<p class="label">{{.Note}}</p>{{end}}<ul class="srows">{{range .Rows}}<li><div class="srow"><span class="sname">{{.Name}}</span><span class="sval">{{.Value}}</span></div>
<p class="label snote">{{t $.Lang "skeys.from" .State .Source}}</p></li>
{{end}}</ul>
</section>
</main>
</body>
</html>
`))
