package dashboard

import (
	"bytes"
	"html/template"
	"net/http"
	"strconv"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// LIMITS-IN-CONSOLE (D228, D233): how long agents work. Settings has a row and this page for the whole Cirak (the common value); a project's page has two fields for its own value ("use the
// common value" when they are empty). The dashboard READS the values through the projects source; a change is the page script's POST to the console gate (`POST /work-limits`, and the
// project's own `POST /projects/{name}/limits`), which forwards it to the Bridge's projects socket, where the Bridge checks every number again. It counts from the next run of an agent.

const (
	workRoute = settingsRoute + "/work"
	// the bounds of the form, the same as the Bridge's (D233: a day, and the turns bound of a run)
	workMaxSteps = 1000
	workMaxHours = 24
	// what a run has when nothing is set: the worker's own 300 steps and 3 hours, unless the source says the operator's file names more
	workBuiltSteps = 300
	workBuiltHours = 3
)

// ProjectWork is a project's own value of how long agents work: zero in a field means "the common value".
type ProjectWork struct{ Steps, Hours int }

// WorkPage is what the console tells of how long agents work for the whole Cirak. Steps and Hours are the common value (0: none set); BuiltSteps and BuiltHours are what a run has when none is
// set (0: the page says 300 steps and 3 hours).
type WorkPage struct {
	Steps, Hours           int
	BuiltSteps, BuiltHours int
}

func (w WorkPage) built() (steps, hours int) {
	steps, hours = w.BuiltSteps, w.BuiltHours
	if steps < 1 || steps > workMaxSteps {
		steps = workBuiltSteps
	}
	if hours < 1 || hours > workMaxHours {
		hours = workBuiltHours
	}
	return steps, hours
}

// workInForce is the value a run of a project has and where it comes from: "own", "common" or "built" for each of the two. own is the project's own value, zero for the common one.
func (w WorkPage) workInForce(own ProjectWork) (steps, hours int, srcSteps, srcHours string) {
	steps, hours = w.built()
	srcSteps, srcHours = "built", "built"
	if w.Steps > 0 && w.Steps <= workMaxSteps {
		steps, srcSteps = w.Steps, "common"
	}
	if w.Hours > 0 && w.Hours <= workMaxHours {
		hours, srcHours = w.Hours, "common"
	}
	if own.Steps > 0 && own.Steps <= workMaxSteps {
		steps, srcSteps = own.Steps, "own"
	}
	if own.Hours > 0 && own.Hours <= workMaxHours {
		hours, srcHours = own.Hours, "own"
	}
	return steps, hours, srcSteps, srcHours
}

// workWords is "300 steps, 3 hours" in a language.
func workWords(l i18n.Lang, steps, hours int) string {
	return l.N("wl.n.steps", steps) + ", " + l.N("wl.n.hours", hours)
}

type workProject struct{ Name, Href, Text string }

type workPageView struct {
	Title string
	topBar
	Note                   string
	FormOn                 bool
	NowSteps, NowHours     string
	SrcSteps, SrcHours     string
	OwnSteps, OwnHours     string // the value set here for the form: empty when none is set
	HintSteps, HintHours   string
	Projects               []workProject
	Saving, Saved, Bad     string
	Refused, Down, None    string
	Script                 bool
	Next, Change, Save, No string
}

func (d *dash) workPageHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		l := langFrom(ctx)
		v := workPageView{Title: l.T("wl.title") + " - Cirak", topBar: d.topBarIn(ctx, "settings", "")}
		status := http.StatusOK
		if d.projects == nil {
			v.Note = l.T("wl.unknown")
		} else if m, err := d.projects.ProjectPages(ctx); err != nil || m.Work == nil {
			v.Note = l.T("wl.unknown")
			if err != nil {
				status = http.StatusServiceUnavailable
			}
		} else {
			wp := *m.Work
			steps, hours, ss, sh := wp.workInForce(ProjectWork{})
			v.NowSteps, v.NowHours = l.N("wl.n.steps", steps), l.N("wl.n.hours", hours)
			v.SrcSteps, v.SrcHours = l.T(workSource(ss, "set")), l.T(workSource(sh, "set"))
			bs, bh := wp.built()
			v.HintSteps = l.T("wl.hint", l.N("wl.n.steps", workMaxSteps), l.N("wl.n.steps", bs))
			v.HintHours = l.T("wl.hint", l.N("wl.n.hours", workMaxHours), l.N("wl.n.hours", bh))
			if wp.Steps > 0 {
				v.OwnSteps = strconv.Itoa(clampInt(wp.Steps, 0, workMaxSteps))
			}
			if wp.Hours > 0 {
				v.OwnHours = strconv.Itoa(clampInt(wp.Hours, 0, workMaxHours))
			}
			for i, row := range m.Rows {
				if i >= maxProjectPageRows {
					break
				}
				if !projectName(row.Name) || (row.Work.Steps <= 0 && row.Work.Hours <= 0) {
					continue
				}
				text := ""
				if row.Work.Steps > 0 {
					text = l.N("wl.n.steps", clampInt(row.Work.Steps, 0, workMaxSteps))
				}
				if row.Work.Hours > 0 {
					if text != "" {
						text += ", "
					}
					text += l.N("wl.n.hours", clampInt(row.Work.Hours, 0, workMaxHours))
				}
				v.Projects = append(v.Projects, workProject{Name: capText(row.Name, maxProjectField), Href: projectsPrefix + row.Name, Text: text})
			}
			if m.FormOn {
				v.FormOn, v.Script = true, true
				v.Saving, v.Saved, v.Bad = l.T("wl.js.saving"), l.T("wl.js.saved"), l.T("wl.js.bad")
				v.Refused, v.Down, v.None = l.T("wl.js.refused"), l.T("wl.js.down"), l.T("wl.js.none")
			} else {
				v.Note = l.T("wl.off")
			}
		}
		var buf bytes.Buffer
		if workTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	})
}

// workSource is the catalogue key of where a value comes from, for the page of the whole Cirak ("set" is what a common value is called there).
func workSource(src, common string) string {
	switch src {
	case "own":
		return "wl.src.own"
	case "common":
		if common == "set" {
			return "wl.src.set"
		}
		return "wl.src.common"
	}
	return "wl.src.built"
}

var workTemplate = template.Must(template.New("work").Funcs(langFuncs).Parse(`<!doctype html>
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
<p class="back"><a href="` + settingsRoute + `">{{t .Lang "wl.back"}}</a></p>
<h1 id="h-main">{{t .Lang "wl.title"}}</h1>
{{if and .Note (not .NowSteps)}}<p class="label">{{.Note}}</p>
{{else}}<p class="label">{{t .Lang "wl.lead"}}</p>
<h2>{{t .Lang "wl.now"}}</h2>
<ul class="srows" id="wl-now">
<li><div class="srow"><span class="sname">{{t .Lang "wl.steps"}}</span><span class="sval">{{.NowSteps}}<span class="label"> · {{.SrcSteps}}</span></span></div></li>
<li><div class="srow"><span class="sname">{{t .Lang "wl.hours"}}</span><span class="sval">{{.NowHours}}<span class="label"> · {{.SrcHours}}</span></span></div></li>
</ul>
{{if .FormOn}}<div class="card">
<form id="wl-form" class="pform" action="/work-limits" method="post" data-saving="{{.Saving}}" data-saved="{{.Saved}}" data-bad="{{.Bad}}" data-refused="{{.Refused}}" data-down="{{.Down}}" data-none="{{.None}}">
<fieldset>
<legend>{{t .Lang "wl.change"}}</legend>
<div class="field"><label for="wl-steps">{{t .Lang "wl.steps"}}</label><input id="wl-steps" name="steps" type="number" inputmode="numeric" min="0" max="` + strconv.Itoa(workMaxSteps) + `" step="1" value="{{.OwnSteps}}" autocomplete="off" class="input" aria-describedby="wl-steps-hint"><p class="label" id="wl-steps-hint">{{.HintSteps}}</p></div>
<div class="field"><label for="wl-hours">{{t .Lang "wl.hours"}}</label><input id="wl-hours" name="hours" type="number" inputmode="numeric" min="0" max="` + strconv.Itoa(workMaxHours) + `" step="1" value="{{.OwnHours}}" autocomplete="off" class="input" aria-describedby="wl-hours-hint"><p class="label" id="wl-hours-hint">{{.HintHours}}</p></div>
<p><button class="btn btn--primary" type="submit" hidden>{{t .Lang "wl.save"}}</button></p>
</fieldset>
</form>
<p class="label" id="wl-result" role="status" aria-live="polite"></p>
<p class="label">{{t .Lang "wl.next"}}</p>
<noscript><p class="label">{{t .Lang "wl.noscript"}}</p></noscript>
</div>
{{else}}<p class="label">{{.Note}}</p>
{{end}}<h2>{{t .Lang "wl.projects.h"}}</h2>
{{if .Projects}}<ul class="srows" id="wl-projects">
{{range .Projects}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.Text}}</span></a></li>
{{end}}</ul>
{{else}}<p class="label">{{t .Lang "wl.projects.none"}}</p>
{{end}}{{end}}</section>
</main>` + sideClose + `
{{if .Script}}<script src="/` + scriptWorkLimits + `"></script>
{{end}}</body>
</html>
`))
