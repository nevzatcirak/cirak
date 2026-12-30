package dashboard

import (
	"bytes"
	"html/template"
	"net/http"
)

// PROJECT-REMOVE (D219 (8), D230): the page of its own, /projects/<project>/remove. It says what goes (the entry, its settings, its publishing records and the Bridge's own copy of the project), what has
// to be decided first (the workspaces and agents of the project, by name, with the way to archive or remove them), and what stays (the branch and pull requests at GitHub, the archives, and the new one:
// the copy is archived before it is removed). The one button is the page script's POST to the gate's template; the Bridge checks everything again and the button stands only when the project has no workspace.

type removeWS struct {
	Name, Href string
	Agents     int
}

type removePage struct {
	Title string
	topBar
	Name, Remote string
	Note         string
	Workspaces   []removeWS
	More         string
	FormOn       bool
	Script       bool
}

func (d *dash) projectRemovePage(w http.ResponseWriter, r *http.Request, name string) {
	v := removePage{Title: "Remove " + name + " - Cirak", topBar: d.topBarFor(r.Context(), "projects"), Name: name}
	status := http.StatusOK
	var m ProjectPagesModel
	var err error
	if os, ok := d.projects.(ProjectOneSource); ok {
		m, err = os.ProjectPagesOf(r.Context(), name)
	} else {
		m, err = d.projects.ProjectPages(r.Context())
	}
	var row *ProjectPageRow
	for i := range m.Rows {
		if m.Rows[i].Name == name {
			row = &m.Rows[i]
		}
	}
	switch {
	case err != nil:
		v.Note, status = "Could not be read just now. Nothing was changed.", http.StatusServiceUnavailable
	case row == nil:
		http.NotFound(w, r)
		return
	default:
		v.Remote = remoteNotName(name, capText(row.Remote, maxProjectField))
		for i, ws := range row.Workspaces {
			if i >= maxPageWorkspaces {
				v.More = "More workspaces are not listed."
				break
			}
			if !pageAgentName.MatchString(ws.Name) {
				continue
			}
			rw := removeWS{Name: ws.Name, Agents: clampInt(len(ws.Agents), 0, 1<<20)}
			if pageWorkspaceID.MatchString(ws.ID) {
				rw.Href = workspacesPrefix + ws.ID
			}
			v.Workspaces = append(v.Workspaces, rw)
		}
		v.FormOn = m.RemoveOn && m.FormOn
		v.Script = v.FormOn && len(v.Workspaces) == 0 && v.More == ""
	}
	var buf bytes.Buffer
	if removeTemplate.Execute(&buf, v) != nil {
		http.Error(w, "page unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

var removeTemplate = template.Must(template.New("remove").Parse(`<!doctype html>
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
<p class="back"><a href="/projects/{{.Name}}">{{.Name}}</a></p>
<h1 id="h-main">Remove {{.Name}}</h1>
{{if .Note}}<p class="label">{{.Note}}</p>
{{else}}{{if .Remote}}<p class="label">{{.Remote}}</p>
{{end}}<h2>What goes</h2>
<p class="label" id="pr-goes">The project's place in this list, its limits and settings, what Cirak keeps of its publishing, and Cirak's own copy of the project.</p>
<h2>What stays</h2>
<p class="label" id="pr-stays">The branch and the pull requests at GitHub, and the archives. Before the copy goes, Cirak archives it: every branch, the changes not yet committed and the new files (not what the project ignores). If that cannot be done, nothing is removed and you are told why.</p>
{{if .Workspaces}}<h2>Decide first</h2>
<p class="label" id="pr-first">These workspaces, and the agents in them, still belong to the project. Archive what you want to keep and remove them, then come back.</p>
<ul class="srows" id="pr-workspaces">
{{range .Workspaces}}<li>{{if .Href}}<a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.Agents}} agents</span></a>{{else}}<div class="srow"><span class="sname">{{.Name}}</span><span class="sval">{{.Agents}} agents</span></div>{{end}}</li>
{{end}}</ul>
{{if .More}}<p class="label">{{.More}}</p>
{{end}}{{else if not .FormOn}}<p class="label" id="pr-off">Removing a project from the console is not switched on.</p>
{{else}}<form id="pr-form" data-project="{{.Name}}" action="/projects/{{.Name}}/remove" method="post" class="pform">
<fieldset>
<p><button class="btn btn--primary" type="submit" id="pr-go" hidden>Remove {{.Name}}</button> <a class="btn" href="/projects/{{.Name}}">Cancel</a></p>
</fieldset>
</form>
<noscript><p class="label">Removing needs the page script.</p></noscript>
{{end}}<p class="label" id="pr-result" role="status" aria-live="polite"></p>
<p><a class="btn" id="pr-back" href="/projects" hidden>Back to Projects</a></p>
{{end}}</section>
</main>
{{if .Script}}<script src="/` + scriptRemove + `"></script>
{{end}}</body>
</html>`))
