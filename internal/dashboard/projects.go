package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// LIMITS-FORM (task #2030, ADR-022 A2 section 5.1): the project pages. The dashboard READS the projects and their limits through a read-only source; a change is the page script's POST to
// the console gate (`POST /projects/{name}/limits`), which forwards it to the Bridge's projects socket, where the Bridge checks every value again against the template's ceilings and the
// host's memory. The pages carry the limits in force, where each comes from, its ceiling, and (when the write surface is on) the form.

// ProjectLimit is one limit of a project as the page shows it: the value in force, whether the project set it (else the template's own value applies) and its ceiling.
type ProjectLimit struct {
	Value       int
	FromProject bool
	Ceiling     int
}

// The six values of the form, in the order of ProjectPageRow.Limits.
const (
	limMemory = iota
	limCPUs
	limPIDs
	limDisk
	limRuns
	limWorkspaces // D136 (SPLIT-1): not a template's value; 1 unless the project sets more
)

// ProjectPageRow is one project. Remote is <org>/<repo>; State is the project's closed state word.
type ProjectPageRow struct {
	Name, Remote, State string
	Limits              [6]ProjectLimit
	// Workspaces are the project's workspaces with their agents (SHARE-2, projects_agents.go); nil: the source tells none.
	Workspaces []ProjectWorkspaceRow
	// Publish (PUB-3) is the project's publishing state; nil on a Bridge without publishing.
	Publish *ProjectPublish
}

// ProjectPagesModel is what a source returns. Template is workspace.default_template (the template the limits are checked against; empty: none, so no form); HostMemoryMiB is the bound on the
// sum of the running workspaces' memory limits (0: none); FormOn says that the console's write surface for projects is on.
type ProjectPagesModel struct {
	Rows          []ProjectPageRow
	Template      string
	HostMemoryMiB int
	FormOn        bool
	// ArchiveOn (AGENT-ARCHIVE-BTN) says the console's workspaces socket is on, so the page of one project may offer the archive of an agent.
	ArchiveOn bool
	// Publish (PUB-3) is what the console tells of publishing on this Bridge; nil where publishing is not configured.
	Publish *PublishPage
}

// ProjectPagesSource is the read-only reader of the project pages. Its method set is one read.
type ProjectPagesSource interface {
	ProjectPages(ctx context.Context) (ProjectPagesModel, error)
}

// ProjectOneSource is optional on a source: the page of ONE project asks for its own workspaces and agents, so that the list of projects never reads a workspace (SHARE-2 review #2076 P2-2:
// what a workspace costs to read is the container's to make big). A source without it is asked for the whole model, as before.
type ProjectOneSource interface {
	ProjectPagesOf(ctx context.Context, name string) (ProjectPagesModel, error)
}

const (
	projectsRoute      = "/projects"
	projectsPrefix     = "/projects/"
	maxProjectPageRows = 200
	maxProjectField    = 64
)

// projectName is the registry's own name rule, the one the gate's routes use too (projects.ValidName): one pattern in the page, the script and the tests (review #2036 P2-1; a narrower
// one of the page's own made a project named my.repo or my_repo invisible).
func projectName(n string) bool { return projects.ValidName(n) == nil }

var projectLimitLabels = [6]struct{ Label, Field, Unit, Id string }{
	{"Memory", "memory_mib", "MiB", "pl-memory"}, {"CPUs", "cpus", "", "pl-cpus"}, {"Processes", "pids", "", "pl-pids"}, {"Disk", "disk_gib", "GiB", "pl-disk"}, {"Agents at once", "max_runs", "", "pl-runs"},
	{"Workspaces", "max_workspaces", "", "pl-workspaces"}, // D136 (SPLIT-1): how many containers Chat may make for the project; set here only
}

type projLimitView struct {
	Label, Field, Id, Unit string
	InForce, Source        string
	Ceiling                string
	Own                    string // the project's own value for the form: empty when the template's applies
}

// noProjectRow is one workspace bound to no project, as a row of the Projects page.
type noProjectRow struct{ Name, Href, State string }

type projCard struct {
	Name, Href, Remote, State string
	Summary                   string
}

type projOne struct {
	Name, Remote, State string
	Limits              []projLimitView
	Workspaces          []projWSView // SHARE-2: the project's workspaces with their agents
	Counts              string       // CONSOLE-S3: "2 workspaces, 4 agents, 1 running"
}

type projPage struct {
	Title string
	topBar
	Note       string
	Cards      []projCard
	Empty      bool
	One        *projOne
	Template   string
	HostText   string
	UseText    string
	FormOn     bool
	FormNote   string
	ReachText  string
	More       string
	Script     bool
	ScriptName string
	ArchScript bool           // AGENT-ARCHIVE-BTN: an archive button is on the page, so it loads dashboard-agents.js
	PubScript  bool           // PUB-3: the page has a form or a button of the Publishing card, so it loads dashboard-publish.js
	Pub        *pubListView   // PUB-3: the card of the list page; nil when the Bridge has no publishing
	OnePub     *pubOneView    // PUB-3: the card of one project's page
	NoProject  []noProjectRow // CONSOLE-S3: the workspaces bound to no project
	PubPage    bool           // CONSOLE-S2: the page is Settings > GitHub publishing (the token and the operator's switch left the list of projects)
}

const projectReachText = "A raised limit reaches a running workspace at once, and fewer CPUs or processes too. A lower memory waits: it is applied when the workspace is stopped and started again, never under a run that is going. The number of agents at once counts at the next run, in the same container."

// ProjectUse is what the running workspaces of one project use now against the limits their containers carry (LIMITS-2, ADR-022 A2 5.5): one sample of each, summed. Running 0: nothing runs.
type ProjectUse struct {
	Running                int
	MemoryMiB, MemoryLimit int
	PIDs, PIDsLimit        int
}

// ProjectUseSource is the optional second method of a source: the use of one project's running workspaces, read from the daemon when the one-project page is asked for (never for the list).
type ProjectUseSource interface {
	ProjectUse(ctx context.Context, name string) (ProjectUse, error)
}

func useText(u ProjectUse) string {
	if u.Running <= 0 {
		return "No workspace of this project is running, so there is no use to show."
	}
	ws := "workspace"
	if u.Running > 1 {
		ws = "workspaces"
	}
	return "In use now: " + strconv.Itoa(clampInt(u.MemoryMiB, 0, 1<<30)) + " of " + strconv.Itoa(clampInt(u.MemoryLimit, 0, 1<<30)) + " MiB of memory and " + strconv.Itoa(clampInt(u.PIDs, 0, 1<<30)) + " of " +
		strconv.Itoa(clampInt(u.PIDsLimit, 0, 1<<30)) + " processes, in " + strconv.Itoa(clampInt(u.Running, 0, 1<<20)) + " running " + ws + "."
}

func limitInForce(i int, l ProjectLimit) string {
	s := strconv.Itoa(clampInt(l.Value, 0, 1<<30))
	if u := projectLimitLabels[i].Unit; u != "" {
		s += " " + u
	}
	return s
}

func limitCeiling(i int, l ProjectLimit) string {
	s := strconv.Itoa(clampInt(l.Ceiling, 0, 1<<30))
	if u := projectLimitLabels[i].Unit; u != "" {
		s += " " + u
	}
	return s
}

func (d *dash) projectsHandler(one bool) http.Handler { return d.projectPagesHandler(one, false) }

// publishingHandler is Settings > GitHub publishing (CONSOLE-S2): the card of the token and the operator's switch that used to sit under the list of projects.
func (d *dash) publishingHandler() http.Handler { return d.projectPagesHandler(false, true) }

func (d *dash) projectPagesHandler(one, publishing bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.projects == nil {
			http.NotFound(w, r)
			return
		}
		name := ""
		if one {
			name = strings.TrimPrefix(r.URL.Path, projectsPrefix)
			if !projectName(name) {
				http.NotFound(w, r)
				return
			}
		}
		v := projPage{Title: "Projects - Cirak", topBar: d.topBarFor(r.Context(), "projects"), ReachText: projectReachText}
		if publishing {
			v.Title, v.topBar = "GitHub publishing - Cirak", d.topBarFor(r.Context(), "publishing")
		}
		status := http.StatusOK
		var m ProjectPagesModel
		var err error
		if os, ok := d.projects.(ProjectOneSource); ok && one {
			m, err = os.ProjectPagesOf(r.Context(), name)
		} else {
			m, err = d.projects.ProjectPages(r.Context())
		}
		if err != nil {
			v.Note = "The projects could not be read just now. Nothing was changed."
			status = http.StatusServiceUnavailable
		} else {
			rows := m.Rows
			if len(rows) > maxProjectPageRows {
				v.More = strconv.Itoa(len(rows)-maxProjectPageRows) + " more projects are not listed."
				rows = rows[:maxProjectPageRows]
			}
			v.Template = capText(m.Template, maxProjectField)
			if m.HostMemoryMiB > 0 {
				v.HostText = "The memory limits of the running workspaces may add up to " + strconv.Itoa(clampInt(m.HostMemoryMiB, 0, 1<<30)) + " MiB (workspace.host_memory_mib)."
			}
			if one {
				found := false
				for _, row := range rows {
					if row.Name != name {
						continue
					}
					found = true
					o := &projOne{Name: row.Name, Remote: capText(row.Remote, maxProjectField), State: capText(row.State, 20)}
					for i, l := range row.Limits {
						lv := projLimitView{Label: projectLimitLabels[i].Label, Field: projectLimitLabels[i].Field, Id: projectLimitLabels[i].Id, Unit: projectLimitLabels[i].Unit,
							InForce: limitInForce(i, l), Source: "from the template", Ceiling: limitCeiling(i, l)}
						if i == limWorkspaces {
							lv.Source = "the default"
						}
						if l.FromProject {
							lv.Source = "set for this project"
							lv.Own = strconv.Itoa(clampInt(l.Value, 0, 1<<30))
						}
						o.Limits = append(o.Limits, lv)
					}
					o.Workspaces = projectWorkspaceViews(row.Workspaces, m.ArchiveOn)
					o.Counts = projectCounts(o.Workspaces)
					for _, w := range o.Workspaces {
						for _, a := range w.Agents {
							v.ArchScript = v.ArchScript || a.Archive == archiveButton
						}
					}
					v.OnePub = pubOneViewOf(row.Publish, m.Publish, m.FormOn)
					v.One, v.Title = o, capText(o.Name, maxProjectField)+" - Cirak"
					if us, ok := d.projects.(ProjectUseSource); ok {
						if u, err := us.ProjectUse(r.Context(), row.Name); err != nil {
							v.UseText = "The use could not be read just now."
						} else {
							v.UseText = useText(u)
						}
					}
				}
				if !found {
					http.NotFound(w, r)
					return
				}
				switch {
				case m.Template == "":
					v.FormNote = "No limits can be set: workspace.default_template is not set, so there is no template whose ceilings the values could be checked against."
				case !m.FormOn:
					v.FormNote = "Changing limits from the console is not switched on (console.projects_socket)."
				default:
					v.FormOn, v.Script, v.ScriptName = true, true, scriptProjects
				}
				v.PubScript = v.OnePub != nil && v.OnePub.FormOn
			} else {
				for _, row := range rows {
					if !projectName(row.Name) {
						continue
					}
					v.Cards = append(v.Cards, projCard{Name: row.Name, Href: projectsPrefix + row.Name, Remote: capText(row.Remote, maxProjectField), State: capText(row.State, 20),
						Summary: limitInForce(limMemory, row.Limits[limMemory]) + " memory, " + strconv.Itoa(clampInt(row.Limits[limCPUs].Value, 0, 1<<20)) + " CPUs"})
				}
				v.Empty = len(v.Cards) == 0
				if !publishing {
					v.NoProject = d.noProjectRows(r.Context())
				}
				if publishing {
					v.PubPage = true
					v.Pub = pubListViewOf(m.Publish, m.FormOn)
					v.PubScript = v.Pub != nil && v.Pub.FormOn
				}
			}
		}
		var buf bytes.Buffer
		if projectsTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	})
}

var projectsTemplate = template.Must(template.New("projects").Parse(`<!doctype html>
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
{{if .PubPage}}<h1 id="h-main">GitHub publishing</h1>
{{if .Note}}<div class="card"><div class="state"><h2>Nothing to show</h2><p>{{.Note}}</p></div></div>
{{else}}{{template "pubListCard" .}}{{end}}
{{else if .Note}}<h1 id="h-main">Projects</h1>
<div class="card"><div class="state"><h2>Nothing to show</h2><p>{{.Note}}</p></div></div>
{{else if .One}}<h1 id="h-main">{{.One.Name}}</h1>
<p class="label"><a href="/projects">All projects</a> · {{.One.Remote}} · {{.One.State}}{{if .One.Counts}} · {{.One.Counts}}{{end}}</p>
{{if .One.Workspaces}}<div class="card">
<h2>Workspaces</h2>
<p class="label">Chat names a workspace after its task (login-keycloak, docs-traefik) and an agent after a scientist by the kind of work, never a letter or a number; a scientist's name has the work beside it, in English.</p>
<p class="label">Each agent works in its own copy of the repository, on its own branch, in its workspace's container; a workspace made before agents has one agent, main, on the repository's own branch.</p>
<p class="label" id="pl-archive-terms">Archiving an agent (only in a stopped workspace) first exports its repository: every commit of its branches and HEAD, its changes and its untracked files. The export does not keep the files git ignores (an .env, build outputs, caches), linked worktrees, hooks, the reflog or the repository's own configuration. A stash or a repository inside the agent's refuses the archive, and so does any change after the export; then nothing is removed.</p>
{{range .One.Workspaces}}<h3>{{.Name}} <span class="chip">{{.State}}</span></h3>
<ul class="arows" aria-label="Agents of {{.Name}}">
{{$ws := .}}{{range .Agents}}<li class="arow"><div class="arow-main">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="atext"><span class="sname">{{.Name}}</span>{{if .Gloss}}<span class="label">{{.Gloss}}</span>{{end}}</span><span class="sval">{{.State}}</span></div>
<p class="label ameta">{{.Directory}} · branch {{.Branch}} · last run {{.LastRun}}</p>
{{if $ws.Arch}}<div class="aarch">{{if eq .Archive "button"}}<details><summary>Archive {{.Name}}</summary>
<p class="label">Its work is exported first: every commit of its branches and HEAD, its changes and its untracked files. <strong>Not kept:</strong> the files git ignores (an .env, build outputs, caches), linked worktrees, hooks, the reflog, the repository's own configuration. Then its directory is removed.</p>
<label for="ar-{{$ws.ID}}-{{.Name}}">Type {{.Name}} to archive it</label>
<input id="ar-{{$ws.ID}}-{{.Name}}" class="input" type="text" data-arch-in autocomplete="off" autocapitalize="none" spellcheck="false">
<button class="btn" type="button" data-arch data-ws="{{$ws.ID}}" data-agent="{{.Name}}" disabled>Archive {{.Name}}</button>
<p class="label" data-arch-out role="status" aria-live="polite"></p>
<noscript><p class="label">The button needs the page script.</p></noscript></details>{{else}}{{.Archive}}{{end}}</div>
{{end}}</li>
{{else}}<li class="arow"><span class="label">No agent yet.</span></li>
{{end}}</ul>
{{if .More}}<p class="label">{{.More}}</p>{{end}}
{{end}}</div>
{{end}}<div class="card">
<h2>Limits</h2>
<p class="label">The limits of every workspace of this project{{if .Template}}, checked against the ceilings of the template <code>{{.Template}}</code>{{end}}.</p>
<ul class="srows" id="pl-limits" aria-label="Limits of {{.One.Name}}">
{{range .One.Limits}}<li><div class="srow"><span class="sname">{{.Label}}</span><span class="sval">{{.InForce}} · {{.Source}} · ceiling {{.Ceiling}}</span></div></li>
{{end}}</ul>
{{if .HostText}}<p class="label">{{.HostText}}</p>
{{end}}{{if .UseText}}<p class="label" id="pl-use">{{.UseText}}</p>
{{end}}<p class="chip chip--wrap">{{.ReachText}}</p>
</div>
{{template "pubOneCard" .}}{{if .FormOn}}<div class="card">
<form id="pl-form" data-project="{{.One.Name}}" action="/projects/{{.One.Name}}/limits" method="post" class="pform">
<fieldset>
<legend>Change the limits</legend>
<p class="label">Leave a field empty, or 0, to use the template's own value.</p>
{{range .One.Limits}}<div class="field"><label for="{{.Id}}">{{.Label}}{{if .Unit}} ({{.Unit}}){{end}}</label><input id="{{.Id}}" name="{{.Field}}" type="number" inputmode="numeric" min="0" step="1" value="{{.Own}}" autocomplete="off" class="input"></div>
{{end}}<p><button class="btn btn--primary" type="submit" id="pl-go" hidden>Save the limits</button></p>
</fieldset>
</form>
<p class="label" id="pl-result" role="status" aria-live="polite"></p>
<noscript><p class="label">The form needs the page script.</p></noscript>
</div>
{{else}}<div class="card"><p class="label" id="pl-note">{{.FormNote}}</p></div>
{{end}}{{else if .Empty}}<h1 id="h-main">Projects</h1>
<div class="card"><div class="state"><h2>No project yet.</h2><p>Register a project to set its limits here.</p></div></div>
{{if .NoProject}}<h2 id="h-noproject">No project</h2>
<ul class="srows" id="pj-noproject">
{{range .NoProject}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.State}}</span></a></li>
{{end}}</ul>
{{end}}
{{else}}<h1 id="h-main">Projects</h1>
<ul class="srows" id="pj-list">
{{range .Cards}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.Remote}} · {{.State}} · {{.Summary}}</span></a></li>
{{end}}</ul>
{{if .More}}<p class="label">{{.More}}</p>{{end}}
{{if .NoProject}}<h2 id="h-noproject">No project</h2>
<p class="label">Workspaces that belong to no project.</p>
<ul class="srows" id="pj-noproject">
{{range .NoProject}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.State}}</span></a></li>
{{end}}</ul>
{{end}}{{end}}</section>
</main>
{{if .Script}}<script src="/{{.ScriptName}}"></script>
{{end}}{{if .ArchScript}}<script src="/` + scriptAgents + `"></script>
{{end}}{{if .PubScript}}<script src="/` + scriptPublish + `"></script>
{{end}}</body>
</html>
`))

// projectCounts is the line under the project's name (CONSOLE-S3): what the page below holds, counted from what it shows.
func projectCounts(ws []projWSView) string {
	agents, running := 0, 0
	for _, w := range ws {
		for _, a := range w.Agents {
			agents++
			if a.State == "Running" {
				running++
			}
		}
	}
	plural := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return strconv.Itoa(n) + " " + many
	}
	out := plural(len(ws), "workspace", "workspaces") + ", " + plural(agents, "agent", "agents")
	if running > 0 {
		out += ", " + strconv.Itoa(running) + " running"
	}
	return out
}

// noProjectRows are the workspaces that belong to no project (CONSOLE-S3), read where the console has the workspace pages; an unreadable list is no rows, never an error on the Projects page.
func (d *dash) noProjectRows(ctx context.Context) []noProjectRow {
	if d.workspaces == nil {
		return nil
	}
	m, err := d.workspaces.Workspaces(ctx)
	if err != nil {
		return nil
	}
	var out []noProjectRow
	for _, w := range m.Rows {
		if w.Project != "" || !pageWorkspaceID.MatchString(w.ID) || w.Record == "deleted" {
			continue
		}
		if len(out) == maxNoProjectRows {
			break
		}
		state := w.Record
		if !workspaceStates[state] {
			state = "unknown"
		}
		name := capText(w.Name, maxProjectField)
		if name == "" {
			name = w.ID
		}
		out = append(out, noProjectRow{Name: name, Href: workspacesPrefix + w.ID, State: state})
	}
	return out
}

const maxNoProjectRows = 50
