package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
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
	// MemoryDefault is, for agents at once only, the default of the workspace's memory when the template says no max_runs (MEMORY-GATE, D224 (2)): one agent per GB, at most 4. 0: the
	// template says its own value (or another limit).
	MemoryDefault int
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
	// PublishOn (CONSOLE-FIT-5) is whether publishing is switched on for this project, read for every project of the list (Settings says "On for cirak"); Publish is the one project's whole card.
	PublishOn bool
	// Held (CONSOLE-LIVE-28) is how many workspaces and agents the project holds, counted without reading any of them (no transcript, no daemon): what the Projects list says, because the list
	// never reads a workspace's rows. nil: the source does not say, and a row with no Workspaces reads "No workspace yet".
	Held *ProjectHeld
	// Work (LIMITS-IN-CONSOLE) is the project's own value of how long agents work; zero in a field: the common value.
	Work ProjectWork
}

// ProjectHeld is what a project holds, as numbers.
type ProjectHeld struct{ Workspaces, Agents int }

// ProjectPagesModel is what a source returns. Template is workspace.default_template (the template the limits are checked against; empty: none, so no form); HostMemoryMiB is the bound on the
// sum of the running workspaces' memory limits (0: none); FormOn says that the console's write surface for projects is on.
type ProjectPagesModel struct {
	Rows          []ProjectPageRow
	Template      string
	HostMemoryMiB int
	FormOn        bool
	// ArchiveOn (AGENT-ARCHIVE-BTN) says the console's workspaces socket is on, so the page of one project may offer the archive of an agent.
	ArchiveOn bool
	// RemoveOn (PROJECT-REMOVE) says the console can take a project off the list: the projects socket is on and this process writes the registry.
	RemoveOn bool
	// Publish (PUB-3) is what the console tells of publishing on this Bridge; nil where publishing is not configured.
	Publish *PublishPage
	// ReadKey (CLONE-KEY) is the state of the key for reading private projects; nil where the Bridge has no store for it.
	ReadKey *ReadKeyPage
	// Merges (MRG-2) are the requests from Chat that wait for a person's yes, of every project whose merging is set to ask.
	Merges []ProjectMergeAsk
	// Work (LIMITS-IN-CONSOLE, D228) is how long agents work for the whole Cirak; nil where the Bridge does not say.
	Work *WorkPage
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

// ProjectRowsSource is optional on a source (FIX-2859, P2-1 of E's review #2862): the workspaces and agents of SEVERAL projects in one call, with no whole-model build per project. Home asks for
// its first few projects this way, so one render reads the registry once however many projects there are. A source without it is asked a project at a time (ProjectOneSource).
type ProjectRowsSource interface {
	ProjectWorkspacesOf(ctx context.Context, names []string) map[string][]ProjectWorkspaceRow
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
	Pair                   string // CONSOLE-S3b: "4 GB of 8 GB", the words of a person; the form keeps the raw numbers
	Hint                   string // MEMORY-GATE: what an empty field gives, beside the field (agents at once that follows the memory); empty: none
}

// notYetRow is one repository of the old Catalog that is not a registered project: its name and what the Bridge lists of it (CONSOLE-S3b).
type notYetRow struct{ Name, Href, Count string }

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
	Summary             string       // CONSOLE-FIT-4: the Limits row's value ("2 GB, 2 cores")
	Counts              string       // CONSOLE-S3: "2 workspaces, 4 agents, 1 running"
	// Work (LIMITS-IN-CONSOLE, D228) are the two rows of how long agents work in this project, with the value in force and where it comes from; nil where the Bridge does not say.
	Work []projLimitView
}

type projPage struct {
	Title string
	topBar
	Note         string
	Cards        []projCard
	Empty        bool
	One          *projOne
	Template     string
	HostText     string
	UseText      string
	FormOn       bool
	RemoveOn     bool // PROJECT-REMOVE: the page of one project links to the page that removes it
	FormNote     string
	ReachText    string
	More         string
	Script       bool
	ScriptName   string
	WsScript     bool           // CONSOLE-S3b: a Stop or Start button is on the page, so it loads dashboard-wsactions.js
	ArchScript   bool           // AGENT-ARCHIVE-BTN: an archive button is on the page, so it loads dashboard-agents.js
	PubScript    bool           // PUB-3: the page has a form or a button of the Publishing card, so it loads dashboard-publish.js
	PubKeyScript bool           // PROJECT-KEY: the page has the key section's form, so it loads dashboard-publish-key.js
	OnePub       *pubOneView    // PUB-3: the card of one project's page
	NoProject    []noProjectRow // CONSOLE-S3: the workspaces bound to no project
	NotYet       []notYetRow    // CONSOLE-S3b: the repositories of the catalog that are not a project yet
	Agent        *agentPageView // CONSOLE-S4: the page of one agent
	TimeScript   bool           // CONSOLE-S4: a <time data-loc> is on the page, so it loads dashboard-time.js
	MergeScript  bool           // MRG-2: the page has the buttons of a request or the merging setting, so it loads dashboard-merge.js
	WorkScript   bool           // LIMITS-IN-CONSOLE: the page has the form of how long agents work, so it loads dashboard-worklimits.js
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

func (d *dash) projectsHandler(one bool) http.Handler { return d.projectPagesHandler(one) }

func (d *dash) projectPagesHandler(one bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.projects == nil {
			http.NotFound(w, r)
			return
		}
		name, agentWS, agentName, open := "", "", "", -1
		if one {
			name = strings.TrimPrefix(r.URL.Path, projectsPrefix)
			if pn, ok := strings.CutSuffix(name, "/remove"); ok && projectName(pn) {
				d.projectRemovePage(w, r, pn) // PROJECT-REMOVE: the page of its own
				return
			}
			if strings.Contains(name, "/") { // CONSOLE-S4: /projects/<project>/<workspace>/<agent> is the page of one agent; CHANGED-LINES-1: .../changes/<n> opens one file's lines
				var ok bool
				if name, agentWS, agentName, open, ok = splitAgentLinesPath(name); !ok {
					http.NotFound(w, r)
					return
				}
			} else if !projectName(name) {
				http.NotFound(w, r)
				return
			}
		}
		v := projPage{Title: "Projects - Cirak", topBar: d.topBarFor(r.Context(), "projects"), ReachText: projectReachText}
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
			if one && agentName != "" {
				ap, ok := d.agentPageOf(r.Context(), m, name, agentWS, agentName, r.URL.Query().Get("tab"), open)
				if !ok {
					http.NotFound(w, r)
					return
				}
				v.Agent, v.WsScript, v.TimeScript = ap, ap.Acts != nil && ap.Tab == "", ap.LastISO != "" && ap.Tab == ""
				v.MergeScript = ap.Tab != "" && ap.Merge != nil // CONSOLE-FIT-3: the request's buttons stand on the Changes tab
				v.Title = ap.Name + " - Cirak"
			} else if one {
				found := false
				for _, row := range rows {
					if row.Name != name {
						continue
					}
					found = true
					o := &projOne{Name: row.Name, Remote: remoteNotName(row.Name, capText(row.Remote, maxProjectField)), State: projectStateText(row.State),
						Summary: limitPair(limMemory, ProjectLimit{Value: row.Limits[limMemory].Value}) + ", " + coresText(row.Limits[limCPUs].Value)}
					for i, l := range row.Limits {
						lv := projLimitView{Label: projectLimitLabels[i].Label, Field: projectLimitLabels[i].Field, Id: projectLimitLabels[i].Id, Unit: projectLimitLabels[i].Unit,
							InForce: limitInForce(i, l), Source: "from the template", Ceiling: limitCeiling(i, l), Pair: limitPair(i, l)}
						if i == limWorkspaces {
							lv.Source = "the default"
						}
						if i == limRuns && l.MemoryDefault > 0 {
							mem := limitPair(limMemory, ProjectLimit{Value: row.Limits[limMemory].Value})
							lv.Source = "the default for " + mem + " of memory"
							lv.Hint = "Empty: one agent per GB of the workspace's memory, at most 4 (" + strconv.Itoa(clampInt(l.MemoryDefault, 0, 16)) + " for " + mem + ")."
						}
						if l.FromProject {
							lv.Source = "set for this project"
							lv.Own = strconv.Itoa(clampInt(l.Value, 0, 1<<30))
						}
						o.Limits = append(o.Limits, lv)
					}
					if m.Work != nil {
						steps, hours, ss, sh := m.Work.workInForce(row.Work)
						cs2, ch2, _, _ := m.Work.workInForce(ProjectWork{}) // what a project with no value of its own has
						o.Work = []projLimitView{
							{Label: "Steps", Field: "max_steps", Id: "pl-steps", InForce: strconv.Itoa(steps), Pair: i18n.EN.N("wl.n.steps", steps), Source: i18n.EN.T(workSource(ss, "common")),
								Hint: "Empty: the common value (" + i18n.EN.N("wl.n.steps", cs2) + ")."},
							{Label: "Hours", Field: "max_hours", Id: "pl-hours", InForce: strconv.Itoa(hours), Pair: i18n.EN.N("wl.n.hours", hours), Source: i18n.EN.T(workSource(sh, "common")),
								Hint: "Empty: the common value (" + i18n.EN.N("wl.n.hours", ch2) + ")."},
						}
						if row.Work.Steps > 0 {
							o.Work[0].Own = strconv.Itoa(clampInt(row.Work.Steps, 0, workMaxSteps))
						}
						if row.Work.Hours > 0 {
							o.Work[1].Own = strconv.Itoa(clampInt(row.Work.Hours, 0, workMaxHours))
						}
					}
					o.Workspaces = projectWorkspaceViews(row.Workspaces, m.ArchiveOn, d.now())
					markWaitingAgents(o.Workspaces, row.Name, m.Merges, d.now())
					for wi := range o.Workspaces {
						for ai := range o.Workspaces[wi].Agents {
							o.Workspaces[wi].Agents[ai].Href = agentHref(row.Name, o.Workspaces[wi].Name, o.Workspaces[wi].Agents[ai].Name)
						}
					}
					o.Counts = projectCounts(o.Workspaces)
					v.WsScript = d.attachWorkspaceControls(r.Context(), o.Workspaces)
					for _, w := range o.Workspaces {
						for _, a := range w.Agents {
							v.ArchScript = v.ArchScript || a.Archive == archiveButton
						}
					}
					v.RemoveOn = m.RemoveOn
					v.OnePub = pubOneViewOf(row.Name, row.Remote, row.Publish, m.Publish, m.FormOn)
					v.TimeScript = v.TimeScript || (v.OnePub != nil && v.OnePub.hasTimes())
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
					v.WorkScript = v.One != nil && len(v.One.Work) > 0
				}
				v.PubScript = v.OnePub != nil && v.OnePub.FormOn
				v.PubKeyScript = v.OnePub != nil && v.OnePub.FormOn && v.OnePub.Key != nil
				v.MergeScript = v.OnePub != nil && v.OnePub.Merge != nil && v.OnePub.FormOn
			} else {
				for _, row := range rows {
					if !projectName(row.Name) {
						continue
					}
					v.Cards = append(v.Cards, projCard{Name: row.Name, Href: projectsPrefix + row.Name, Remote: capText(row.Remote, maxProjectField), State: projectStateText(row.State),
						Summary: listCounts(row, d.now())})
				}
				v.Empty = len(v.Cards) == 0
				v.NoProject = d.noProjectRows(r.Context())
				v.NotYet = d.notAProjectYet(r.Context(), m.Rows)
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

var projectsTemplate = template.Must(template.New("projects").Funcs(langFuncs).Parse(`{{define "wsacts"}}{{with .}}<p class="ws-acts">{{if .Stop}}<button class="btn" type="button" data-act="stop" data-ws="{{.ID}}" data-name="{{.Name}}" data-running="{{.Running}}">{{if .Label}}{{.Label}}{{else}}Stop{{end}}</button> <button class="btn" type="button" data-act="stop-anyway" data-ws="{{.ID}}" data-name="{{.Name}}" hidden>Stop anyway</button>{{end}}{{if .Start}}<button class="btn" type="button" data-act="start" data-ws="{{.ID}}" data-name="{{.Name}}">Start</button>{{end}} <span class="label" data-out role="status"></span></p>
{{end}}{{end}}<!doctype html>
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
` + siteHeader + `<main id="content" tabindex="-1" class="wrap"{{with .ContentEN}} lang="{{.}}"{{end}}>
<section aria-labelledby="h-main" class="cards">
{{if .Note}}<h1 id="h-main">Projects</h1>
<div class="card"><div class="state"><h2>Nothing to show</h2><p>{{.Note}}</p></div></div>
{{else if .Agent}}{{with .Agent}}{{if .Tab}}<p class="back"><a href="{{.Href}}">{{.Name}}</a></p>
<h1 id="h-main" class="agent-big">{{.ChangesTitle}}</h1>
{{with .Work}}{{if .Answer}}<p class="agent-sum">{{.Answer}}</p>{{end}}{{end}}{{$open := .Open}}
{{with .Work}}{{if .Changes}}<ul class="hrows agent-rows agent-files" aria-label="Changed files">{{range $i, $c := .Changes}}{{if and $open (eq $open.Index $i)}}<li class="hrow hrow-open" aria-current="true">{{with $open}}<section class="lines" aria-labelledby="lines-h"><h2 id="lines-h">{{.Path}}</h2>{{if .Own}}<p class="label">In the agent's own copy as it is now, not published{{if .Commit}}; against commit <code>{{.Commit}}</code>, where its work began{{end}}</p>{{else if .Differs}}<p class="label">As pushed, commit <code>{{.Commit}}</code>, not the commit Merge brings</p>{{end}}{{if .Sentence}}<p>{{.Sentence}}</p>{{end}}{{if .Lines}}<pre class="diff" tabindex="0" aria-label="Changed lines of {{.Path}}">{{range .Lines}}<span class="{{.Class}}">{{if .Gap}}<span class="visually-hidden">{{.Words}}</span>{{else}}<span class="mk">{{.Mark}}</span><span class="tx">{{.Text}}</span>{{end}}</span>{{end}}</pre>{{end}}{{range .Notes}}<p class="label">{{.}}</p>{{end}}</section>{{end}}</li>{{else}}<li class="hrow">{{if $c.Href}}<a class="hrow-text" href="{{$c.Href}}">{{$c.Path}}</a>{{else}}<span class="hrow-text">{{$c.Path}}</span>{{end}}{{if $c.Value}}<span class="hrow-when">{{$c.Value}}</span>{{end}}</li>{{end}}{{end}}</ul>{{end}}{{if .ChangesMore}}<p class="label">{{.ChangesMore}} more files are not listed.</p>{{end}}{{end}}
{{else}}<div class="agent-top"><p class="back"><a href="/">Back to home</a></p>
<header class="agent-head">{{if .FaceSrc}}<img class="face face--big" src="{{.FaceSrc}}" alt="" width="88" height="88">{{else}}<span class="face face--big face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<div><h1 id="h-main">{{.Name}}</h1>{{if .Craft}}<p class="agent-line">{{.Craft}}, in <a href="{{.ProjectHref}}">{{.Workspace}}</a></p>{{else}}<p class="agent-line">In <a href="{{.ProjectHref}}">{{.Workspace}}</a></p>{{end}}<p class="agent-state">{{.State}}{{if .LastISO}}. Last ran <time datetime="{{.LastISO}}" data-loc="dt">{{.LastRan}}</time>{{end}}</p></div></header></div>
{{if .ChangesLabel}}<nav class="agent-tabs" aria-label="{{.Name}}"><a href="{{.Href}}" aria-current="page">What it did</a><a href="{{.Href}}?tab=changes">{{.ChangesLabel}}</a></nav>{{end}}
{{if .Job}}<div class="agent-job"><p class="label">Its job, from Chat</p><p>{{.Job}}</p></div>{{end}}{{if .Quiet}}<p class="label agent-quiet">{{.Quiet}}</p>{{end}}
{{with .Work}}{{if .Answer}}<p>{{.Answer}}</p>{{end}}{{if .Steps}}<ul class="hrows agent-rows" aria-label="What it did">{{range .Steps}}<li class="hrow"><span class="hrow-text">{{.Text}}</span>{{if .Value}}<span class="hrow-when">{{.Value}}</span>{{end}}</li>{{end}}</ul>{{end}}{{if .Now}}<p class="agent-now">{{.Now}}</p>{{end}}{{end}}
{{end}}{{$merge := and .Tab .Merge}}{{if $merge}}{{with .Merge}}{{template "mergeQuiet" .}}
{{end}}{{end}}{{if or .EditorHref .Acts $merge}}<footer class="agent-acts">{{if $merge}}{{with .Merge}}<p class="agent-acts-line">All checks passed</p><button class="btn btn--primary" type="button" data-merge="merge" data-project="{{.Project}}" data-request="{{.Request}}" hidden>Merge</button>{{end}}{{end}}{{if .EditorHref}}<a class="btn" href="{{.EditorHref}}" rel="noopener">Open in VS Code</a>{{end}}{{if not .Tab}}{{template "wsacts" .Acts}}{{end}}{{if $merge}}<p class="label" role="status" aria-live="polite" data-merge-result></p>{{end}}</footer>{{end}}{{end}}
{{else if .One}}<p class="back"><a href="/projects">All projects</a></p>
<h1 id="h-main">{{.One.Name}}</h1>
<p class="label pj-sub">{{.One.Counts}}{{if and .One.Counts .One.Remote}} · {{end}}{{.One.Remote}}{{if .One.State}} · {{.One.State}}{{end}}</p>
{{range .One.Workspaces}}<section class="ws" aria-label="{{.Name}}">
<div class="ws-head"><h2>{{.Name}}</h2>{{if and (ne .State "running") (ne .State "stopped")}}<span class="chip">{{.State}}</span>{{end}}<span class="ws-tools">{{if .EditorHref}}<a class="btn" href="{{.EditorHref}}" rel="noopener">Open in VS Code</a>{{end}}{{template "wsacts" .Acts}}</span></div>
{{if eq .State "stopped"}}<p class="label">{{if .StopNote}}{{.StopNote}}{{else}}Nothing is lost; it starts again when an agent is asked to work in it.{{end}}</p>{{end}}
<ul class="arows" aria-label="Agents of {{.Name}}">
{{range .Agents}}<li><a class="arow{{if eq .State "Running"}} arow--on{{end}}{{if .Ask}} arow--ask{{end}}" href="{{.Href}}{{if .Ask}}?tab=changes{{end}}">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="atext"><span class="sname">{{.Display}}</span>{{if .Quiet}}<span class="label">{{.Quiet}}</span>{{end}}</span><span class="sval">{{.Right}}</span></a></li>
{{else}}<li class="arow"><span class="label">No agent yet.</span></li>
{{end}}</ul>
{{if .More}}<p class="label">{{.More}}</p>{{end}}
{{if .HasArch}}{{$ws := .}}<details class="drow aarch"><summary><span class="sname">Archive an agent</span></summary>
{{range .Agents}}{{if eq .Archive "button"}}<details><summary>Archive {{.Name}}</summary>
<p class="label">Its work is exported first: every commit of its branches and HEAD, its changes and its untracked files. <strong>Not kept:</strong> the files git ignores (an .env, build outputs, caches), linked worktrees, hooks, the reflog, the repository's own configuration. Then its directory is removed.</p>
<label for="ar-{{$ws.ID}}-{{.Name}}">Type {{.Name}} to archive it</label>
<input id="ar-{{$ws.ID}}-{{.Name}}" class="input" type="text" data-arch-in autocomplete="off" autocapitalize="none" spellcheck="false">
<button class="btn" type="button" data-arch data-ws="{{$ws.ID}}" data-agent="{{.Name}}" disabled>Archive {{.Name}}</button>
<p class="label" data-arch-out role="status" aria-live="polite"></p>
<noscript><p class="label">The button needs the page script.</p></noscript></details>{{else if .Archive}}<p class="label">{{.Display}}: {{.Archive}}</p>{{end}}{{end}}</details>{{end}}
</section>
{{end}}{{if .ArchScript}}<details class="aterms"><summary>What archiving keeps and what it drops</summary><p class="label" id="pl-archive-terms">Archiving an agent (only in a stopped workspace) first exports its repository: every commit of its branches and HEAD, its changes and its untracked files. The export does not keep the files git ignores (an .env, build outputs, caches), linked worktrees, hooks, the reflog or the repository's own configuration. A stash or a repository inside the agent's refuses the archive, and so does any change after the export; then nothing is removed.</p></details>
{{end}}<details class="drow limits"><summary><span class="sname">Limits</span><span class="sval">{{.One.Summary}}</span></summary>
<p class="label">The limits of every workspace of this project{{if .Template}}, checked against the ceilings of the template <code>{{.Template}}</code>{{end}}.</p>
<ul class="srows" id="pl-limits" aria-label="Limits of {{.One.Name}}">
{{range .One.Limits}}<li><div class="srow"><span class="sname">{{.Label}}</span><span class="sval">{{.Pair}}<span class="label"> · {{.Source}}</span></span></div></li>
{{end}}</ul>
{{if .One.Work}}<ul class="srows" id="pl-work" aria-label="How long agents work in {{.One.Name}}">
{{range .One.Work}}<li><div class="srow"><span class="sname">{{.Label}}</span><span class="sval">{{.Pair}}<span class="label"> · {{.Source}}</span></span></div></li>
{{end}}</ul>
{{end}}{{if .HostText}}<p class="label">{{.HostText}}</p>
{{end}}{{if .UseText}}<p class="label" id="pl-use">{{.UseText}}</p>
{{end}}<p class="chip chip--wrap">{{.ReachText}}</p>
{{if .FormOn}}<div class="card">
<form id="pl-form" data-project="{{.One.Name}}" action="/projects/{{.One.Name}}/limits" method="post" class="pform">
<fieldset>
<legend>Change the limits</legend>
<p class="label">Leave a field empty, or 0, to use the template's own value.</p>
{{range .One.Limits}}<div class="field"><label for="{{.Id}}">{{.Label}}{{if .Unit}} ({{.Unit}}){{end}}</label><input id="{{.Id}}" name="{{.Field}}" type="number" inputmode="numeric" min="0" step="1" value="{{.Own}}" autocomplete="off" class="input"{{if .Hint}} aria-describedby="{{.Id}}-hint"{{end}}>{{if .Hint}}<p class="label" id="{{.Id}}-hint">{{.Hint}}</p>{{end}}</div>
{{end}}<p><button class="btn btn--primary" type="submit" id="pl-go" hidden>Save the limits</button></p>
</fieldset>
</form>
<p class="label" id="pl-result" role="status" aria-live="polite"></p>
<noscript><p class="label">The form needs the page script.</p></noscript>
</div>
{{if .WorkScript}}<div class="card">
<form id="wl-form" data-project="{{.One.Name}}" action="/projects/{{.One.Name}}/limits" method="post" class="pform" data-saving="Saving..." data-saved="Saved. It counts from the next run." data-bad="Whole numbers or empty only. Nothing was saved." data-refused="Refused: every value is a whole number up to its ceiling." data-down="The console cannot reach the Bridge." data-none="Nothing was saved.">
<fieldset>
<legend>How long agents work</legend>
<p class="label">Leave a field empty, or 0, to use the common value (Settings, How long agents work). A change counts from the next run.</p>
{{range .One.Limits}}<input type="hidden" name="{{.Field}}" value="{{.Own}}">
{{end}}{{range .One.Work}}<div class="field"><label for="{{.Id}}">{{.Label}}</label><input id="{{.Id}}" name="{{.Field}}" type="number" inputmode="numeric" min="0" step="1" value="{{.Own}}" autocomplete="off" class="input" aria-describedby="{{.Id}}-hint"><p class="label" id="{{.Id}}-hint">{{.Hint}}</p></div>
{{end}}<p><button class="btn btn--primary" type="submit" hidden>Save</button></p>
</fieldset>
</form>
<p class="label" id="wl-result" role="status" aria-live="polite"></p>
</div>
{{end}}{{else}}<div class="card"><p class="label" id="pl-note">{{.FormNote}}</p></div>
{{end}}</details>
{{if .RemoveOn}}<p class="label"><a class="lnk" id="pr-link" href="/projects/{{.One.Name}}/remove">Remove this project</a></p>
{{end}}{{if .OnePub}}<details class="drow pubrow"><summary><span class="sname">Publishing</span><span class="sval">{{if .OnePub.Problem}}Not readable{{else if .OnePub.On}}On{{else}}Off{{end}}</span></summary>{{template "pubOneCard" .}}</details>{{end}}{{else if .Empty}}<h1 id="h-main">Projects</h1>
<div class="card"><div class="state"><h2>No project yet.</h2><p>Register a project to set its limits here.</p></div></div>
{{if or .NotYet .NoProject}}<details class="rest" id="pj-rest"><summary>Not in a project</summary>
{{if .NotYet}}<h2 id="h-notyet">Not a project yet</h2>
<p class="label">Repositories the Bridge has sessions in that are not registered as a project.</p>
<ul class="srows" id="pj-notyet">
{{range .NotYet}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.Count}}</span></a></li>
{{end}}</ul>
{{end}}{{if .NoProject}}<h2 id="h-noproject">No project</h2>
<ul class="srows" id="pj-noproject">
{{range .NoProject}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.State}}</span></a></li>
{{end}}</ul>
{{end}}</details>
{{end}}
{{else}}<h1 id="h-main">Projects</h1>
<ul class="srows" id="pj-list">
{{range .Cards}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{if .State}}{{.State}} · {{end}}{{.Summary}}</span></a></li>
{{end}}</ul>
{{if .More}}<p class="label">{{.More}}</p>{{end}}
{{if or .NotYet .NoProject}}<details class="rest" id="pj-rest"><summary>Not in a project</summary>
{{if .NotYet}}<h2 id="h-notyet">Not a project yet</h2>
<p class="label">Repositories the Bridge has sessions in that are not registered as a project.</p>
<ul class="srows" id="pj-notyet">
{{range .NotYet}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.Count}}</span></a></li>
{{end}}</ul>
{{end}}{{if .NoProject}}<h2 id="h-noproject">No project</h2>
<p class="label">Workspaces that belong to no project.</p>
<ul class="srows" id="pj-noproject">
{{range .NoProject}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.State}}</span></a></li>
{{end}}</ul>
{{end}}</details>
{{end}}{{end}}</section>
{{if and .Workspaces (not .Note) (not .One) (not .Agent)}}<p class="foot label" id="projects-foot"><a href="/workspaces">Workspaces</a></p>
{{end}}</main>
{{if .Script}}<script src="/{{.ScriptName}}"></script>
{{end}}{{if .TimeScript}}<script src="/` + scriptTime + `"></script>
{{end}}{{if .WsScript}}<script src="/` + scriptAsk + `"></script>
<script src="/` + scriptWsActions + `"></script>
{{end}}{{if .ArchScript}}<script src="/` + scriptAgents + `"></script>
{{end}}{{if .PubKeyScript}}<script src="/` + scriptPublishKey + `"></script>
{{end}}{{if .PubScript}}<script src="/` + scriptPublish + `"></script>
{{end}}{{if .MergeScript}}<script src="/` + scriptMerge + `"></script>
{{end}}{{if .WorkScript}}<script src="/` + scriptWorkLimits + `"></script>
{{end}}</body>
</html>
`))

// projectCounts is the line under the project's name (CONSOLE-S3): what the page below holds, counted from what it shows.
func projectCounts(ws []projWSView) string {
	agents := 0
	for _, w := range ws {
		agents += len(w.Agents)
	}
	return countsLine(len(ws), agents) // CONSOLE-FIT-7: the line under the name does not say how many run (the rows say it)
}

// countsLine is the one wording of what a project holds, for the project's page and for the Projects list (CONSOLE-LIVE-28: one count for both).
func countsLine(workspaces, agents int) string {
	plural := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return strconv.Itoa(n) + " " + many
	}
	return plural(workspaces, "workspace", "workspaces") + ", " + plural(agents, "agent", "agents")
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

// limitPair says a limit as a person does: "4 GB of 8 GB" for memory and disk (MiB and GiB are the form's units), "2 of 4" for a count; with no ceiling, the value alone (CONSOLE-S3b).
func limitPair(i int, l ProjectLimit) string {
	say := func(n int) string {
		n = clampInt(n, 0, 1<<30)
		switch projectLimitLabels[i].Field {
		case "memory_mib":
			if n%1024 == 0 {
				return strconv.Itoa(n/1024) + " GB"
			}
			return strconv.FormatFloat(float64(n)/1024, 'f', 1, 64) + " GB"
		case "disk_gib":
			return strconv.Itoa(n) + " GB"
		}
		return strconv.Itoa(n)
	}
	if l.Ceiling <= 0 {
		return say(l.Value)
	}
	return say(l.Value) + " of " + say(l.Ceiling)
}

// attachWorkspaceControls gives each workspace of the project page the Stop or Start button of the Workspaces page (the same buttons, script and routes) and, for a running one, the link of its
// browser editor when that is switched on (CONSOLE-S3b). A source that cannot be read gives no controls, never an error. It reports whether a button was drawn.
func (d *dash) attachWorkspaceControls(ctx context.Context, ws []projWSView) bool {
	if d.workspaces == nil {
		return false
	}
	m, err := d.workspaces.Workspaces(ctx)
	if err != nil {
		return false
	}
	rows := map[string]WorkspaceRow{}
	for _, r := range m.Rows {
		rows[r.ID] = r
	}
	script := false
	for i := range ws {
		r, ok := rows[ws[i].WID]
		if !ok || ws[i].WID == "" {
			continue
		}
		if a := workspaceActs(r, m.ActionsOn, ws[i].Name); a != nil {
			ws[i].Acts, script = a, true
		}
		if st, _ := workspaceStateOf(r); st.Label == "Running" && r.Editor && d.wsCodeLink != nil {
			if href, ok := d.wsCodeLink(ws[i].WID); ok {
				ws[i].EditorHref = href
			}
		}
	}
	return script
}

const maxNotYetRows = 50

// holdsAnotherRoot says some other group's root lies below root: root is then a folder of repositories, not a repository.
func holdsAnotherRoot(root string, groups []catalogGroup) bool {
	prefix := strings.TrimSuffix(root, "/") + "/"
	for _, o := range groups {
		if o.Root != root && strings.HasPrefix(o.Root, prefix) {
			return true
		}
	}
	return false
}

// notAProjectYet lists the repositories of the old Catalog (the lifecycle roots the Bridge has sessions in) whose name is not a registered project's: a project's clone is <clone_root>/<name>, so
// the last element of the root is compared with the names of the projects (CONSOLE-S3b). Archived sessions are not read here (they are History's); a source that cannot be read gives no rows.
func (d *dash) notAProjectYet(ctx context.Context, projects []ProjectPageRow) []notYetRow {
	if _, none := d.src.(NullSource); none {
		return nil
	}
	rows, err := d.src.Sessions(ctx)
	if err != nil {
		return nil
	}
	known := map[string]bool{}
	for _, p := range projects {
		known[p.Name] = true
	}
	groups, _ := groupCatalog(rows, d.red)
	// CONSOLE-LIVE-27, item 8: a root that holds other roots is a folder of repositories (the workspace root itself), and the folder of a workspace is a place an agent works in: neither is a
	// repository, so neither is offered as one.
	folders := map[string]bool{}
	if d.workspaces != nil {
		if m, err := d.workspaces.Workspaces(ctx); err == nil {
			for _, w := range m.Rows {
				folders[w.Name] = true
			}
		}
	}
	var out []notYetRow
	for _, g := range groups {
		if g.Root == "" {
			continue
		}
		name := capText(path.Base(g.Root), maxProjectField)
		if name == "" || name == "." || name == "/" || known[name] || folders[name] || holdsAnotherRoot(g.Root, groups) {
			continue
		}
		if len(out) == maxNotYetRows {
			break
		}
		out = append(out, notYetRow{Name: name, Href: "/sessions", Count: g.CountTxt})
	}
	return out
}

// catalogRoute is the old address /catalog (CONSOLE-S3b): the Catalog tab is gone and its repositories stand on Projects, so where the console has the project pages the old address answers with
// that page; a Bridge without them keeps the old page.
func (d *dash) catalogRoute() http.Handler {
	if d.projects == nil {
		return d.catalogHandler()
	}
	return d.projectsHandler(false)
}

// coresText is the CPU limit as a person says it: "2 cores" (CONSOLE-S4, from the desk's look at S3b: "4 GB, 2 cores", not "4096 MiB memory, 2 CPUs").
func coresText(n int) string {
	n = clampInt(n, 0, 1<<20)
	if n == 1 {
		return "1 core"
	}
	return strconv.Itoa(n) + " cores"
}

// projectStateText is a project's state as a person reads it (CONSOLE-LIVE-27, item 1): the words of the registry (session_ready, clone_failed) are the Bridge's, not a person's. A project that is
// ready (cloned, or with its sessions ready) says nothing; the others say what is going on. A word nobody named says nothing.
func projectStateText(s string) string {
	switch s {
	case "registered":
		return "Not cloned yet"
	case "cloning":
		return "Being cloned"
	case "clone_failed":
		return "The clone failed"
	case "paused":
		return "Paused"
	case "removing":
		return "Being removed"
	}
	return "" // cloned and session_ready are the usual state: a plain word or nothing
}

// remoteNotName is the repository where it is not the project's own name ("acme/cirak" under the project cirak says nothing new).
func remoteNotName(project, remote string) string {
	if i := strings.LastIndexByte(remote, '/'); i >= 0 && remote[i+1:] == project || remote == project {
		return ""
	}
	return remote
}

// markWaitingAgents marks the agent whose request to merge waits for the person: its row is yellow, says "Merge" at the right and opens the Changes tab (CONSOLE-FIT-7).
func markWaitingAgents(ws []projWSView, project string, asks []ProjectMergeAsk, now time.Time) {
	for _, a := range asks {
		if a.Project != project || !askWaits(a, now) {
			continue
		}
		for i := range ws {
			for j := range ws[i].Agents {
				if ws[i].Name == a.Workspace && ws[i].Agents[j].Name == a.Agent {
					ws[i].Agents[j].Right, ws[i].Agents[j].Ask = "Merge", true
				}
			}
		}
	}
}

// listCounts is the right of a row of the Projects list: what the project holds ("2 workspaces, 4 agents"), not its limits (CONSOLE-FIT-7).
func listCounts(row ProjectPageRow, now time.Time) string {
	ws := projectWorkspaceViews(row.Workspaces, false, now)
	if len(ws) == 0 {
		if h := row.Held; h != nil && h.Workspaces > 0 && h.Workspaces <= maxPageWorkspaces && h.Agents >= 0 { // the list reads no rows: the numbers the source counted, in the same words
			return countsLine(h.Workspaces, min(h.Agents, h.Workspaces*maxPageAgents))
		}
		return "No workspace yet"
	}
	return projectCounts(ws)
}
