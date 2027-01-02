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
	// Archived (PROJECT-PAGE) is how many agents of the project are archived; nil: the source does not tell, and the page has no row for them.
	Archived *int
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
	// Cleanups (CLEAN-UP-REQUEST) are the requests from Chat to clean something up that wait for a person's yes, each with its facts read when the page opened.
	Cleanups []CleanupAsk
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
	Line, Dot                 string     // LAYOUT-4 (D254 point 8): one line on its state, and the class of the dot before it ("" when asleep)
	Faces                     []cardFace // the faces of its agents, a few
}

type cardFace struct{ Src, Letter string }

const maxCardFaces = 3

// projectFaces are the faces of a project's first agents.
func projectFaces(row ProjectPageRow) (faces []cardFace) {
	for _, w := range row.Workspaces {
		for _, a := range w.Agents {
			if len(faces) < maxCardFaces {
				src, letter := agentFace(strings.ToLower(a.Name))
				faces = append(faces, cardFace{src, letter})
			}
		}
	}
	return faces
}

// projectLine is the one line under a project's name in the list (D254 point 8): it waits for you, N agents work, or it sleeps.
func projectLine(l i18n.Lang, row ProjectPageRow) (line, dot string, faces []cardFace) {
	if st := projectStateText(l, row.State); st != "" { // a clone that failed and the like: the state is the line
		return st, "prj-waits", projectFaces(row)
	}
	faces = projectFaces(row)
	waits, works := false, 0
	for _, w := range row.Workspaces {
		for _, a := range w.Agents {
			if a.Waiting {
				waits = true
			}
			if a.Running {
				works++
			}
		}
	}
	switch {
	case waits:
		return l.T("proj.line.waits"), "prj-waits", faces
	case works > 0:
		return l.N("proj.line.works", works), "prj-works", faces
	}
	return l.T("proj.line.asleep"), "", faces
}

type projOne struct {
	Name, Remote, State string
	Limits              []projLimitView
	Workspaces          []projWSView // SHARE-2: the project's workspaces with their agents
	Summary             string       // CONSOLE-FIT-4: the Limits row's value ("2 GB, 2 cores")
	Counts              string       // CONSOLE-S3: "2 workspaces, 4 agents, 1 running"
	Cleanup             string       // PROJECT-PAGE: "2 agents not used for 7 days"; "" when none (no row)
	Archived            string       // PROJECT-PAGE: the number of archived agents; "" when the source does not tell
	ArchivedHref        string       // ARCHIVE-PAGES: G-Archived, when the source lists the archives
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
	Frame        *agentFrame    // AGENT-WIDE: the agents by project at the left of a wide screen; nil: no frame
	Arch         *archView      // ARCHIVE-PAGES: G-Archive, G-Cleanup or G-Archived
	TimeScript   bool           // CONSOLE-S4: a <time data-loc> is on the page, so it loads dashboard-time.js
	MergeScript  bool           // MRG-2: the page has the buttons of a request or the merging setting, so it loads dashboard-merge.js
	WorkScript   bool           // LIMITS-IN-CONSOLE: the page has the form of how long agents work, so it loads dashboard-worklimits.js
	StoryScript  bool           // V6-2: the agent's page has its steps: it loads the sheet (a step opens its input and output there)
	LiveScript   bool           // LIVE-3: the agent's own live map is on the page, so it loads the core, dashboard-live.js (the drawing) and dashboard-agent-live.js, and dashboard-live.css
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

func useText(l i18n.Lang, u ProjectUse) string {
	if u.Running <= 0 {
		return l.T("proj.use.none")
	}
	return l.T("proj.use", clampInt(u.MemoryMiB, 0, 1<<30), clampInt(u.MemoryLimit, 0, 1<<30), clampInt(u.PIDs, 0, 1<<30), clampInt(u.PIDsLimit, 0, 1<<30),
		l.N("proj.use.ws", clampInt(u.Running, 0, 1<<20)))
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
		archKind := ""
		if one {
			name = strings.TrimPrefix(r.URL.Path, projectsPrefix)
			if pn, ok := strings.CutSuffix(name, "/remove"); ok && projectName(pn) {
				d.projectRemovePage(w, r, pn) // PROJECT-REMOVE: the page of its own
				return
			}
			if k, p, ws, ag, ok := archivePath(name); ok { // ARCHIVE-PAGES: G-Archive, G-Cleanup, G-Archived
				archKind, name, agentWS, agentName = k, p, ws, ag
			} else if strings.Contains(name, "/") { // CONSOLE-S4: /projects/<project>/<workspace>/<agent> is the page of one agent; CHANGED-LINES-1: .../changes/<n> opens one file's lines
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
		v := projPage{topBar: d.topBarFor(r.Context(), "projects")}
		l := v.Lang
		v.Title, v.ReachText = l.T("proj.title"), l.T("proj.reach")
		status := http.StatusOK
		var m ProjectPagesModel
		var err error
		if os, ok := d.projects.(ProjectOneSource); ok && one {
			m, err = os.ProjectPagesOf(r.Context(), name)
		} else {
			m, err = d.projects.ProjectPages(r.Context())
		}
		if err != nil {
			v.Note = l.T("proj.unread")
			status = http.StatusServiceUnavailable
		} else {
			rows := m.Rows
			if len(rows) > maxProjectPageRows {
				v.More = l.T("proj.more", len(rows)-maxProjectPageRows)
				rows = rows[:maxProjectPageRows]
			}
			v.Template = capText(m.Template, maxProjectField)
			if m.HostMemoryMiB > 0 {
				v.HostText = l.T("proj.host", clampInt(m.HostMemoryMiB, 0, 1<<30))
			}
			if one && archKind != "" {
				av, ok := d.archiveView(r.Context(), l, m, archKind, name, agentWS, agentName)
				if !ok {
					http.NotFound(w, r)
					return
				}
				v.Arch, v.Title, v.ArchScript = av, av.H1+" - Cirak", av.Button != ""
			} else if one && agentName != "" {
				ap, ok := d.agentPageOf(r.Context(), l, m, name, agentWS, agentName, r.URL.Query().Get("tab"), open)
				if !ok {
					http.NotFound(w, r)
					return
				}
				v.Agent, v.WsScript, v.TimeScript = ap, ap.Acts != nil && ap.Tab == "", (ap.LastISO != "" || ap.JobISO != "" || (ap.Work != nil && len(ap.Work.Runs) > 0)) && ap.Tab == ""
				v.Frame = d.frameFor(r.Context(), l, m, name, agentWS, agentName) // AGENT-WIDE item 1
				v.MergeScript = ap.Tab != "" && ap.Merge != nil                   // CONSOLE-FIT-3: the request's buttons stand on the Changes tab
				v.Title = ap.Name + " - Cirak"
				if (ap.Say != "" || ap.Live) && !v.Script { // AGENT-PAGE item 3: the copy button of the sentence for Chat is the core script's; LIVE-3: the map polls through the core
					v.Script, v.ScriptName = true, scriptCore
				}
				v.LiveScript = ap.Live
				v.StoryScript = ap.Story() != nil && ap.Tab == ""
				v.TimeScript = v.TimeScript || (v.StoryScript && len(ap.Story().Steps) > 0)
			} else if one {
				found := false
				for _, row := range rows {
					if row.Name != name {
						continue
					}
					found = true
					o := &projOne{Name: row.Name, Remote: remoteNotName(row.Name, capText(row.Remote, maxProjectField)), State: projectStateText(l, row.State),
						Summary: l.T("count.list", limitPair(l, limMemory, ProjectLimit{Value: row.Limits[limMemory].Value}), coresText(l, row.Limits[limCPUs].Value))}
					for i, lim := range row.Limits {
						lv := projLimitView{Label: l.T("proj.limit." + projectLimitLabels[i].Field), Field: projectLimitLabels[i].Field, Id: projectLimitLabels[i].Id, Unit: projectLimitLabels[i].Unit,
							InForce: limitInForce(i, lim), Source: l.T("proj.source.template"), Ceiling: limitCeiling(i, lim), Pair: limitPair(l, i, lim)}
						if i == limWorkspaces {
							lv.Source = l.T("proj.source.default")
						}
						if i == limRuns && lim.MemoryDefault > 0 {
							mem := limitPair(l, limMemory, ProjectLimit{Value: row.Limits[limMemory].Value})
							lv.Source = l.T("proj.source.memdefault", mem)
							lv.Hint = l.T("proj.hint.memdefault", strconv.Itoa(clampInt(lim.MemoryDefault, 0, 16)), mem)
						}
						if lim.FromProject {
							lv.Source = l.T("proj.source.project")
							lv.Own = strconv.Itoa(clampInt(lim.Value, 0, 1<<30))
						}
						o.Limits = append(o.Limits, lv)
					}
					if m.Work != nil {
						steps, hours, ss, sh := m.Work.workInForce(row.Work)
						cs2, ch2, _, _ := m.Work.workInForce(ProjectWork{}) // what a project with no value of its own has
						o.Work = []projLimitView{
							{Label: l.T("wl.steps"), Field: "max_steps", Id: "pl-steps", InForce: strconv.Itoa(steps), Pair: l.N("wl.n.steps", steps), Source: l.T(workSource(ss, "common")),
								Hint: l.T("wl.proj.hint", l.N("wl.n.steps", cs2))}, // CHAIN-31c: in the page's language (A's/E's P3-1 on #2952)
							{Label: l.T("wl.hours"), Field: "max_hours", Id: "pl-hours", InForce: strconv.Itoa(hours), Pair: l.N("wl.n.hours", hours), Source: l.T(workSource(sh, "common")),
								Hint: l.T("wl.proj.hint", l.N("wl.n.hours", ch2))},
						}
						if row.Work.Steps > 0 {
							o.Work[0].Own = strconv.Itoa(clampInt(row.Work.Steps, 0, workMaxSteps))
						}
						if row.Work.Hours > 0 {
							o.Work[1].Own = strconv.Itoa(clampInt(row.Work.Hours, 0, workMaxHours))
						}
					}
					o.Workspaces = projectWorkspaceViews(l, row.Workspaces, m.ArchiveOn, d.now())
					markWaitingAgents(l, o.Workspaces, row.Name, m.Merges, d.now())
					for wi := range o.Workspaces {
						for ai := range o.Workspaces[wi].Agents {
							o.Workspaces[wi].Agents[ai].Href = agentHref(row.Name, o.Workspaces[wi].Name, o.Workspaces[wi].Agents[ai].Name)
						}
					}
					o.Counts = projectCounts(l, o.Workspaces)
					if n := cleanupCount(o.Workspaces, d.now()); n > 0 {
						o.Cleanup = l.N("proj.cleanup.n", n)
					}
					if row.Archived != nil && *row.Archived >= 0 {
						o.Archived = strconv.Itoa(*row.Archived)
					}
					if src, ok := d.projects.(ArchivedSource); ok { // ARCHIVE-PAGES: the count and the link of G-Archived
						if list, err := src.ArchivedAgents(r.Context(), row.Name); err == nil {
							o.ArchivedHref = projectsPrefix + row.Name + "/" + archKindArchived
							if o.Archived == "" && len(list) > 0 {
								o.Archived = strconv.Itoa(len(list))
							}
						}
					}
					v.WsScript = d.attachWorkspaceControls(r.Context(), l, o.Workspaces)
					v.RemoveOn = m.RemoveOn
					v.OnePub = pubOneViewOf(row.Name, row.Remote, row.Publish, m.Publish, m.FormOn)
					v.TimeScript = v.TimeScript || (v.OnePub != nil && v.OnePub.hasTimes())
					v.One, v.Title = o, capText(o.Name, maxProjectField)+" - Cirak"
					v.Frame = d.frameFor(r.Context(), l, m, row.Name, "", "") // AGENT-WIDE item 5: the same frame, no agent open
					if us, ok := d.projects.(ProjectUseSource); ok {
						if u, err := us.ProjectUse(r.Context(), row.Name); err != nil {
							v.UseText = l.T("proj.use.unread")
						} else {
							v.UseText = useText(l, u)
						}
					}
				}
				if !found {
					http.NotFound(w, r)
					return
				}
				switch {
				case m.Template == "":
					v.FormNote = l.T("proj.form.noTemplate")
				case !m.FormOn:
					v.FormNote = l.T("proj.form.off")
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
					line, dot, faces := projectLine(l, row)
					v.Cards = append(v.Cards, projCard{Name: row.Name, Href: projectsPrefix + row.Name, Remote: capText(row.Remote, maxProjectField), State: projectStateText(l, row.State),
						Summary: listCounts(l, row, d.now()), Line: line, Dot: dot, Faces: faces})
				}
				v.Empty = len(v.Cards) == 0
				v.Frame = d.frameFor(r.Context(), l, m, "", "", "") // AGENT-WIDE item 5
				v.NoProject = d.noProjectRows(r.Context(), l)
				v.NotYet = d.notAProjectYet(r.Context(), l, m.Rows)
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

var projectsTemplate = template.Must(template.New("projects").Funcs(langFuncs).Funcs(template.FuncMap{"liveWords": liveWordsOf}).Parse(`{{define "wsacts"}}{{with .}}<p class="ws-acts">{{if .Stop}}<button class="btn" type="button" data-act="stop" data-ws="{{.ID}}" data-name="{{.Name}}" data-running="{{.Running}}">{{if .Label}}{{.Label}}{{else}}{{t .Lang "ws.stop"}}{{end}}</button> <button class="btn" type="button" data-act="stop-anyway" data-ws="{{.ID}}" data-name="{{.Name}}" hidden>{{t .Lang "ws.stopAnyway"}}</button>{{end}}{{if .Start}}<button class="btn" type="button" data-act="start" data-ws="{{.ID}}" data-name="{{.Name}}">{{t .Lang "ws.start"}}</button>{{end}} <span class="label" data-out role="status"></span></p>
{{end}}{{end}}<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">{{if not .Arch}}
<link rel="stylesheet" href="/dashboard-layout.css">{{end}}{{if not (or .One .Agent .Note)}}<link rel="stylesheet" href="/dashboard-days.css">{{end}}{{if .LiveScript}}
<link rel="stylesheet" href="/dashboard-live.css">{{end}}
<script src="/theme.js"></script>{{with words .Lang}}
<script type="application/json" id="i18n-words">{{.}}</script>{{end}}
<link rel="stylesheet" href="/v6.css">
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + frameOpen + `<main id="content" tabindex="-1" class="wrap">
<section aria-labelledby="h-main" class="cards">
{{if .Note}}<h1 id="h-main">{{t $.Lang "menu.projects"}}</h1>
<div class="card"><div class="state"><h2>{{t $.Lang "proj.nothing"}}</h2><p>{{.Note}}</p></div></div>
{{else if .Arch}}{{with .Arch}}<p class="back"><a href="/projects/{{.Project}}">{{.Project}}</a></p>
<h1 id="h-main">{{.H1}}</h1>
{{if .Intro}}<p class="label">{{.Intro}}</p>
{{end}}{{if .Summary}}<p class="label">{{.Summary}}</p>
{{end}}{{if .Facts}}<ul class="srows">{{range .Facts}}<li><div class="srow"><span class="sname">{{.Name}}</span><span class="sval">{{.Value}}</span></div></li>{{end}}</ul>
{{end}}{{if .Rows}}<ul class="arows" data-arch-list{{if .Button}} data-words="{{.Words}}"{{end}}>
{{range .Rows}}<li{{if .WID}} data-arch-row data-ws="{{.WID}}" data-agent="{{.Agent}}"{{end}}><div class="arow">{{if .Tick}}<input type="checkbox" data-arch-tick aria-label="{{t $.Lang "arch.one.go" .Display}}"{{if .Ticked}} checked{{end}}>{{end}}{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="atext"><span class="sname">{{.Display}}</span>{{if .Kind}}<span class="akind"{{if not .KindOwn}} lang="en"{{end}}>{{.Kind}}</span>{{end}}<span class="label">{{.Label}}</span>{{if .Work}}<span class="label">{{.Work}}</span>{{end}}</span><span class="sval" data-arch-out role="status">{{.Why}}</span></div></li>
{{end}}</ul>
{{end}}{{if eq .Kind "archived"}}{{if not .Off}}<ul class="srows"><li><div class="srow"><span class="sname">{{t $.Lang "arch.deleteBy"}}</span><span class="sval">{{t $.Lang "arch.never"}}</span></div></li></ul>
{{end}}{{end}}{{if .Kept}}<ul class="srows"><li><div class="srow"><span class="sname">{{t $.Lang "arch.h.kept"}}</span><span class="sval">{{.Kept}}</span></div></li><li><div class="srow"><span class="sname">{{t $.Lang "arch.h.gone"}}</span><span class="sval">{{.Gone}}</span></div></li></ul>
<p class="label" id="arch-rules">{{t $.Lang "arch.rules"}}</p>
{{end}}{{if .Off}}<p class="label">{{.Off}}</p>
{{end}}{{if ne .Kind "archived"}}<footer class="agent-acts">{{if .Button}}<button class="btn btn--primary" type="button" data-arch-go{{if .ButtonOff}} disabled{{end}}>{{.Button}}</button> {{end}}<a class="btn" href="{{.Cancel}}">{{t $.Lang "arch.cancel"}}</a>{{if .Button}}<p class="label" data-arch-end role="status" aria-live="polite"></p>{{end}}</footer>
{{if and .Leave .Button}}<p class="label">{{.Leave}}</p>
{{end}}{{end}}{{end}}
{{else if .Agent}}{{with .Agent}}{{if .Tab}}<p class="back"><a href="{{.Href}}">{{.Name}}</a></p>
<h1 id="h-main" class="agent-big">{{.ChangesTitle}}</h1>
{{with .Work}}{{if .Answer}}<p class="agent-sum">{{.Answer}}</p>{{end}}{{end}}{{$open := .Open}}
{{with .Work}}{{if .Changes}}<ul class="hrows agent-rows agent-files" aria-label="{{t $.Lang "agent.changedFiles"}}">{{range $i, $c := .Changes}}{{if and $open (eq $open.Index $i)}}<li class="hrow hrow-open" aria-current="true">{{with $open}}<section class="lines" aria-labelledby="lines-h"><h2 id="lines-h">{{.Path}}</h2>{{if .Own}}<p class="label">{{t $.Lang "agent.own"}}{{if .Commit}}{{t $.Lang "agent.own.commit"}} <code>{{.Commit}}</code>{{t $.Lang "agent.own.commit.after"}}{{end}}</p>{{else if .Differs}}<p class="label">{{t $.Lang "agent.pushed"}} <code>{{.Commit}}</code>{{t $.Lang "agent.pushed.after"}}</p>{{end}}{{if .Sentence}}<p>{{.Sentence}}</p>{{end}}{{if .Lines}}<pre class="diff" tabindex="0" aria-label="{{t $.Lang "agent.linesOf" .Path}}">{{range .Lines}}<span class="{{.Class}}">{{if .Gap}}<span class="visually-hidden">{{.Words}}</span>{{else}}<span class="mk">{{.Mark}}</span><span class="tx">{{.Text}}</span>{{end}}</span>{{end}}</pre>{{end}}{{range .Notes}}<p class="label">{{.}}</p>{{end}}</section>{{end}}</li>{{else}}<li class="hrow">{{if $c.Href}}<a class="hrow-text" href="{{$c.Href}}">{{$c.Path}}</a>{{else}}<span class="hrow-text">{{$c.Path}}</span>{{end}}{{if $c.Value}}<span class="hrow-when">{{$c.Value}}</span>{{end}}</li>{{end}}{{end}}</ul>{{end}}{{if .ChangesMore}}<p class="label">{{t $.Lang "agent.moreFiles" .ChangesMore}}</p>{{end}}{{end}}
{{else}}<div class="agent-grid"><div class="agent-mid"><div class="agent-top"><p class="back"><a href="{{.ProjectHref}}">{{.Project}}</a></p>
<header class="agent-head">{{if .FaceSrc}}<img class="face face--big" src="{{.FaceSrc}}" alt="" width="88" height="88">{{else}}<span class="face face--big face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<div><h1 id="h-main">{{.Name}}</h1>{{with .Craft}}<p class="agent-kind" lang="en">{{.}}</p>{{end}}<p class="agent-state">{{.State}}{{if .LastISO}}. {{t $.Lang "agent.lastRan"}} <time datetime="{{.LastISO}}" data-loc="dt">{{.LastRan}}</time>{{end}}</p></div>{{if not .Tab}}{{if or .EditorHref .Acts .ArchiveHref .Say}}<footer class="agent-acts">{{with .Say}}<button class="btn btn--primary" type="button" id="copy" data-copy="{{.}}" hidden>{{t $.Lang "agent.chat"}}</button>{{end}}{{if .EditorHref}}<a class="btn" href="{{.EditorHref}}" rel="noopener">{{t $.Lang "ws.editor"}}</a>{{end}}{{template "wsacts" .Acts}}{{if .ArchiveHref}}<a class="btn" href="{{.ArchiveHref}}" data-sheet="{{t $.Lang "sheet.close"}}"{{if .ProjectHref}} data-back="{{.ProjectHref}}"{{end}}>{{t $.Lang "arch.link"}}</a>{{end}}</footer>{{end}}{{end}}</header></div>
{{if .WorkIs}}<section class="agent-work agent-work--phone">` + agentWorkBlock + `</section>
{{end}}{{if .Job}}<div class="agent-job"><p class="label">{{t $.Lang "agent.job"}}{{if .JobISO}}, <time datetime="{{.JobISO}}" data-loc="dt">{{.JobWhen}}</time>{{end}}</p><p>{{.Job}}</p></div>{{end}}{{if .Quiet}}<p class="label agent-quiet">{{.Quiet}}</p>{{end}}{{if .Live}}
<section id="agent-live" class="live agent-live" aria-labelledby="h-alive" data-href="{{.Href}}" hidden><h2 id="h-alive" class="agent-h">{{t $.Lang "live.h"}}</h2><div id="al-map"><svg id="al-svg" viewBox="-30 -36 420 418" role="group" aria-label="{{t $.Lang "live.agent.aria" .Name}}"></svg></div><p id="al-now"></p><p id="al-count" class="label"></p><p id="al-red" class="label live-bad" hidden></p><div id="al-latest" hidden><h3 class="agent-h">{{t $.Lang "live.latest"}}</h3><ul id="al-feed"></ul></div><script type="application/json" id="live-words">{{liveWords $.Lang}}</script></section>{{end}}
{{if .Story}}{{template "astory" .}}{{end}}{{with .Say}}<section class="home-say" aria-labelledby="h-say"><h2 id="h-say" class="home-say-h">{{t $.Lang "agent.say.h"}}</h2><p class="home-say-text">“{{.}}”</p></section>{{end}}
{{with .Work}}{{if .Memory}}<p class="agent-oom" role="status">{{.Memory}} <a href="{{$.Agent.ProjectHref}}#pl-limits">{{t $.Lang "proj.limits"}}</a></p>{{end}}{{if .Answer}}<section class="agent-said"><h2 class="agent-h">{{t $.Lang "agent.saidLast"}}</h2><p>{{.Answer}}</p></section>{{end}}{{if .Now}}<p class="agent-now">{{.Now}}</p>{{end}}{{if .Steps}}<details class="drow agent-did"><summary><span class="sname">{{tn $.Lang "agent.didN" .Calls}}</span></summary><ul class="hrows agent-rows" aria-label="{{t $.Lang "agent.tab.did"}}">{{range .Steps}}<li class="hrow"><span class="hrow-text">{{.Text}}</span>{{if .Value}}<span class="hrow-when">{{.Value}}</span>{{end}}</li>{{end}}</ul></details>{{end}}{{end}}
{{with .Work}}{{if .Runs}}<section class="arun" aria-labelledby="h-runs"><h2 id="h-runs" class="agent-h">{{t $.Lang "agent.tab.did"}}</h2><ol class="arun-rows">{{range .Runs}}<li><span class="arun-when">{{if .WhenISO}}<time datetime="{{.WhenISO}}" data-loc="dt">{{.When}}</time>{{end}}</span><span class="arun-what">{{if .Line}}<span class="arun-line">{{.Line}}</span>{{else}}<span class="arun-known">{{.Known}}</span>{{end}}</span><span class="arun-size">{{.Size}}</span></li>{{end}}</ol></section>
{{end}}{{end}}{{with .Why}}<section class="agent-why"><h2 class="agent-h">{{t $.Lang "agent.whyName" $.Agent.Name}}</h2><p>{{.}}</p></section>{{end}}
</div><aside class="agent-aside" aria-label="{{t $.Lang "agent.about" .Name}}">{{if .WorkIs}}<section class="agent-work agent-work--wide">` + agentWorkBlock + `</section>{{end}}{{if .Story}}{{template "aresult" .}}{{end}}{{if or .ChangesLabel .Facts}}{{if .Story}}<details class="atech"><summary class="fold"><b>{{t $.Lang "as.tech"}}</b></summary>{{end}}<dl class="agent-dl">{{if .ChangesLabel}}<div class="agent-dl-changes"><dt><a href="{{.Href}}?tab=changes" title="{{.ChangesTitle}}">{{t $.Lang "agent.changes"}}</a></dt><dd>{{if .ChangesCount}}{{.ChangesCount}}{{else}}{{t $.Lang "agent.changes.view"}}{{end}}</dd></div>{{end}}{{range .Facts}}<div><dt>{{.Name}}</dt><dd>{{.Value}}</dd></div>{{end}}</dl>{{if .Story}}</details>{{end}}{{end}}
{{end}}
{{$merge := and .Tab .Merge}}{{if $merge}}{{with .Merge}}{{template "mergeQuiet" .}}
{{end}}{{end}}{{if and .Tab (or .EditorHref .Acts $merge .ArchiveHref)}}<footer class="agent-acts">{{if $merge}}{{with .Merge}}<p class="agent-acts-line">{{t $.Lang "merge.allPassed"}}</p><button class="btn btn--primary" type="button" data-merge="merge" data-project="{{.Project}}" data-request="{{.Request}}" hidden>{{t $.Lang "home.merge"}}</button>{{end}}{{end}}{{if .EditorHref}}<a class="btn" href="{{.EditorHref}}" rel="noopener">{{t $.Lang "ws.editor"}}</a>{{end}}{{if not .Tab}}{{template "wsacts" .Acts}}{{if .ArchiveHref}}<a class="btn" href="{{.ArchiveHref}}" data-sheet="{{t $.Lang "sheet.close"}}"{{if .ProjectHref}} data-back="{{.ProjectHref}}"{{end}}>{{t $.Lang "arch.link"}}</a>{{end}}{{end}}{{if $merge}}<p class="label" role="status" aria-live="polite" data-merge-result></p>{{end}}</footer>{{end}}{{if not .Tab}}</aside></div>{{end}}{{end}}
{{else if .One}}<p class="back"><a href="/projects">{{t $.Lang "frame.allProjects"}}</a></p>
<h1 id="h-main">{{.One.Name}}</h1>
<p class="label pj-sub">{{.One.Counts}}{{if and .One.Counts .One.Remote}} · {{end}}{{.One.Remote}}{{if .One.State}} · {{.One.State}}{{end}}</p>
{{range .One.Workspaces}}<section class="ws" aria-label="{{.Name}}" id="ws-{{.Name}}">
<div class="ws-head"><h2>{{.Name}}</h2>{{if .StateWords}}<span class="label ws-state">{{.StateWords}}</span>{{else if and (ne .State "running") (ne .State "stopped")}}<span class="chip">{{.State}}</span>{{end}}<span class="ws-tools">{{template "wsacts" .Acts}}</span></div>
{{if eq .State "stopped"}}<p class="label">{{if .StopNote}}{{.StopNote}}{{else}}{{t $.Lang "proj.stoppedNote"}}{{end}}</p>{{end}}
<ul class="arows" aria-label="{{t $.Lang "proj.agentsOf" .Name}}">
{{range .Agents}}<li><a class="arow{{if eq .State "Running"}} arow--on{{end}}{{if .Ask}} arow--ask{{end}}{{if or .Ask .Waits}} arow--wait{{end}}" href="{{.Href}}{{if .Ask}}?tab=changes{{end}}">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="atext"><span class="sname">{{.Display}}</span>{{if .Kind}}<span class="akind"{{if not .KindOwn}} lang="en"{{end}}>{{.Kind}}</span>{{end}}{{if .Quiet}}<span class="label">{{.Quiet}}</span>{{end}}</span><span class="sval">{{.Right}}</span></a></li>
{{else}}<li class="arow"><span class="label">{{t $.Lang "proj.noAgent"}}</span></li>
{{end}}</ul>
{{if .More}}<p class="label">{{.More}}</p>{{end}}

</section>
{{end}}<section class="pj-this" aria-labelledby="h-this"><h2 id="h-this">{{t $.Lang "proj.this"}}</h2>
{{if or .One.Cleanup .One.Archived}}<ul class="srows pj-more">
{{with .One.Cleanup}}<li><a class="srow pj-cleanup" href="/projects/{{$.One.Name}}/cleanup"><span class="sname">{{t $.Lang "proj.cleanup"}}</span><span class="sval">{{.}}</span></a></li>
{{end}}{{with .One.Archived}}<li>{{if $.One.ArchivedHref}}<a class="srow pj-archived" href="{{$.One.ArchivedHref}}">{{else}}<div class="srow pj-archived">{{end}}<span class="sname">{{t $.Lang "proj.archived"}}</span><span class="sval">{{.}}</span>{{if $.One.ArchivedHref}}</a>{{else}}</div>{{end}}</li>
{{end}}</ul>
{{end}}{{if .OnePub}}<details class="drow pubrow"><summary><span class="sname">{{t $.Lang "proj.pub"}}</span><span class="sval">{{if .OnePub.Problem}}{{t $.Lang "proj.pub.unread"}}{{else if .OnePub.On}}{{t $.Lang "proj.pub.on"}}{{else}}{{t $.Lang "proj.pub.off"}}{{end}}</span></summary><div{{with $.ContentEN}} lang="{{.}}"{{end}}>{{template "pubOneCard" .}}</div></details>{{end}}
<details class="drow limits"><summary><span class="sname">{{t $.Lang "proj.limits"}}</span><span class="sval">{{.One.Summary}}</span></summary>
<p class="label">{{t $.Lang "proj.limits.all"}}{{if .Template}}{{t $.Lang "proj.limits.tpl"}} <code>{{.Template}}</code>{{end}}.</p>
<ul class="srows" id="pl-limits" aria-label="{{t $.Lang "proj.limits.of" .One.Name}}">
{{range .One.Limits}}<li><div class="srow"><span class="sname">{{.Label}}</span><span class="sval">{{.Pair}}<span class="label"> · {{.Source}}</span></span></div></li>
{{end}}</ul>
{{if .One.Work}}<ul class="srows" id="pl-work" aria-label="{{t .Lang "wl.proj.list" .One.Name}}">
{{range .One.Work}}<li><div class="srow"><span class="sname">{{.Label}}</span><span class="sval">{{.Pair}}<span class="label"> · {{.Source}}</span></span></div></li>
{{end}}</ul>
{{end}}{{if .HostText}}<p class="label">{{.HostText}}</p>
{{end}}{{if .UseText}}<p class="label" id="pl-use">{{.UseText}}</p>
{{end}}<p class="chip chip--wrap">{{.ReachText}}</p>
{{if .FormOn}}<div class="card">
<form id="pl-form" data-project="{{.One.Name}}" action="/projects/{{.One.Name}}/limits" method="post" class="pform">
<fieldset>
<legend>{{t $.Lang "proj.form.h"}}</legend>
<p class="label">{{t $.Lang "proj.form.empty"}}</p>
{{range .One.Limits}}<div class="field"><label for="{{.Id}}">{{.Label}}{{if .Unit}} ({{.Unit}}){{end}}</label><input id="{{.Id}}" name="{{.Field}}" type="number" inputmode="numeric" min="0" step="1" value="{{.Own}}" autocomplete="off" class="input"{{if .Hint}} aria-describedby="{{.Id}}-hint"{{end}}>{{if .Hint}}<p class="label" id="{{.Id}}-hint">{{.Hint}}</p>{{end}}</div>
{{end}}<p><button class="btn btn--primary" type="submit" id="pl-go" hidden>{{t $.Lang "proj.form.save"}}</button></p>
</fieldset>
</form>
<p class="label" id="pl-result" role="status" aria-live="polite"></p>
<noscript><p class="label">{{t $.Lang "proj.needsScript.form"}}</p></noscript>
</div>
{{if .WorkScript}}<div class="card">
<form id="wl-form" data-project="{{.One.Name}}" action="/projects/{{.One.Name}}/limits" method="post" class="pform" data-saving="{{t .Lang "wl.js.saving"}}" data-saved="{{t .Lang "wl.js.saved"}}" data-bad="{{t .Lang "wl.js.bad"}}" data-refused="{{t .Lang "wl.js.refused"}}" data-down="{{t .Lang "wl.js.down"}}" data-none="{{t .Lang "wl.js.none"}}">
<fieldset>
<legend>{{t .Lang "wl.title"}}</legend>
<p class="label">{{t .Lang "wl.proj.lead"}}</p>
{{range .One.Limits}}<input type="hidden" name="{{.Field}}" value="{{.Own}}">
{{end}}{{range .One.Work}}<div class="field"><label for="{{.Id}}">{{.Label}}</label><input id="{{.Id}}" name="{{.Field}}" type="number" inputmode="numeric" min="0" step="1" value="{{.Own}}" autocomplete="off" class="input" aria-describedby="{{.Id}}-hint"><p class="label" id="{{.Id}}-hint">{{.Hint}}</p></div>
{{end}}<p><button class="btn btn--primary" type="submit" hidden>{{t .Lang "wl.save"}}</button></p>
</fieldset>
</form>
<p class="label" id="wl-result" role="status" aria-live="polite"></p>
</div>
{{end}}{{else}}<div class="card"><p class="label" id="pl-note">{{.FormNote}}</p></div>
{{end}}</details>
{{if .RemoveOn}}<p class="label"><a class="lnk lnk--danger" id="pr-link" href="/projects/{{.One.Name}}/remove" data-sheet="{{t $.Lang "sheet.close"}}" data-back="/projects">{{t $.Lang "proj.remove.link"}}</a></p>
{{end}}</section>
{{else if .Empty}}<h1 id="h-main">{{t $.Lang "menu.projects"}}</h1>
<div class="card"><div class="state"><h2>{{t $.Lang "proj.none.h"}}</h2><p>{{t $.Lang "proj.none"}}</p></div></div>
{{if or .NotYet .NoProject}}<details class="rest" id="pj-rest"><summary>{{t $.Lang "proj.rest"}}</summary>
{{if .NotYet}}<h2 id="h-notyet">{{t $.Lang "proj.notYet.h"}}</h2>
<p class="label">{{t $.Lang "proj.notYet"}}</p>
<ul class="srows" id="pj-notyet">
{{range .NotYet}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.Count}}</span></a></li>
{{end}}</ul>
{{end}}{{if .NoProject}}<h2 id="h-noproject">{{t $.Lang "proj.noProject.h"}}</h2>
<ul class="srows" id="pj-noproject">
{{range .NoProject}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.State}}</span></a></li>
{{end}}</ul>
{{end}}</details>
{{end}}
{{else}}<h1 id="h-main">{{t $.Lang "menu.projects"}}</h1>
<ul class="prj-rows" id="pj-list">
{{range .Cards}}<li><a class="prj-row" href="{{.Href}}"><span class="prj-text"><span class="prj-name">{{.Name}}</span><span class="prj-state">{{if .Dot}}<span class="prj-dot {{.Dot}}" aria-hidden="true"></span>{{end}}{{.Line}}</span></span>{{if .Faces}}<span class="prj-faces" aria-hidden="true">{{range .Faces}}{{if .Src}}<img class="face" src="{{.Src}}" alt="" width="32" height="32">{{else}}<span class="face face--letter">{{.Letter}}</span>{{end}}{{end}}</span>{{end}}<span class="prj-chev" aria-hidden="true">&rsaquo;</span></a></li>
{{end}}</ul>
{{if .More}}<p class="label">{{.More}}</p>{{end}}
{{if or .NotYet .NoProject}}<details class="rest" id="pj-rest"><summary>{{t $.Lang "proj.rest"}}</summary>
{{if .NotYet}}<h2 id="h-notyet">{{t $.Lang "proj.notYet.h"}}</h2>
<p class="label">{{t $.Lang "proj.notYet"}}</p>
<ul class="srows" id="pj-notyet">
{{range .NotYet}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.Count}}</span></a></li>
{{end}}</ul>
{{end}}{{if .NoProject}}<h2 id="h-noproject">{{t $.Lang "proj.noProject.h"}}</h2>
<p class="label">{{t $.Lang "proj.noProject"}}</p>
<ul class="srows" id="pj-noproject">
{{range .NoProject}}<li><a class="srow" href="{{.Href}}"><span class="sname">{{.Name}}</span><span class="sval">{{.State}}</span></a></li>
{{end}}</ul>
{{end}}</details>
{{end}}{{end}}</section>
{{if and .Workspaces (not .Note) (not .One) (not .Agent)}}<p class="foot label" id="projects-foot"><a href="/workspaces">{{t $.Lang "proj.foot"}}</a></p>
{{end}}</main>` + frameClose + `
{{if .Script}}<script src="/{{.ScriptName}}"></script>
{{end}}{{if .StoryScript}}<script src="/` + scriptSheet + `"></script>
{{end}}{{if .LiveScript}}<script src="/` + scriptLive + `"></script>
<script src="/` + scriptAgentLive + `"></script>
{{end}}{{if .TimeScript}}<script src="/` + scriptTime + `"></script>
{{end}}{{if .WsScript}}<script src="/` + scriptAsk + `"></script>
<script src="/` + scriptWsActions + `"></script>
{{end}}{{if .ArchScript}}<script src="/` + scriptAgents + `"></script>
{{end}}{{if .PubKeyScript}}<script src="/` + scriptPublishKey + `"></script>
{{end}}{{if .PubScript}}<script src="/` + scriptPublish + `"></script>
{{end}}{{if .MergeScript}}<script src="/` + scriptMerge + `"></script>
{{end}}{{if and (not .StoryScript) (or (and .One .RemoveOn) (and .Agent .Agent.ArchiveHref))}}<script src="/` + scriptSheet + `"></script>
{{end}}{{if .WorkScript}}<script src="/` + scriptWorkLimits + `"></script>
{{end}}</body>
</html>
`))

// projectCounts is the line under the project's name (CONSOLE-S3): what the page below holds, counted from what it shows.
func projectCounts(l i18n.Lang, ws []projWSView) string {
	agents := 0
	for _, w := range ws {
		agents += len(w.Agents)
	}
	return countsLine(l, len(ws), agents) // CONSOLE-FIT-7: the line under the name does not say how many run (the rows say it)
}

// countsLine is the one wording of what a project holds, for the project's page and for the Projects list (CONSOLE-LIVE-28: one count for both).
func countsLine(l i18n.Lang, workspaces, agents int) string {
	return l.T("count.list", l.N("count.workspace", workspaces), l.N("count.agent", agents))
}

// noProjectRows are the workspaces that belong to no project (CONSOLE-S3), read where the console has the workspace pages; an unreadable list is no rows, never an error on the Projects page.
func (d *dash) noProjectRows(ctx context.Context, l i18n.Lang) []noProjectRow {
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
		out = append(out, noProjectRow{Name: name, Href: workspacesPrefix + w.ID, State: l.T("proj.ws." + state)})
	}
	return out
}

const maxNoProjectRows = 50

// limitPair says a limit as a person does: "4 GB of 8 GB" for memory and disk (MiB and GiB are the form's units), "2 of 4" for a count; with no ceiling, the value alone (CONSOLE-S3b).
func limitPair(lang i18n.Lang, i int, l ProjectLimit) string {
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
	return lang.T("proj.limit.of", say(l.Value), say(l.Ceiling))
}

// attachWorkspaceControls gives each workspace of the project page the Stop or Start button of the Workspaces page (the same buttons, script and routes) and, for a running one, the link of its
// browser editor when that is switched on (CONSOLE-S3b). A source that cannot be read gives no controls, never an error. It reports whether a button was drawn.
func (d *dash) attachWorkspaceControls(ctx context.Context, l i18n.Lang, ws []projWSView) bool {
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
			a.Lang = l // LANG-2b: the buttons' words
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
func (d *dash) notAProjectYet(ctx context.Context, l i18n.Lang, projects []ProjectPageRow) []notYetRow {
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
		out = append(out, notYetRow{Name: name, Href: "/sessions", Count: l.N("count.session", len(g.Rows))})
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
func coresText(l i18n.Lang, n int) string {
	return l.N("count.core", clampInt(n, 0, 1<<20))
}

// projectStateText is a project's state as a person reads it (CONSOLE-LIVE-27, item 1): the words of the registry (session_ready, clone_failed) are the Bridge's, not a person's. A project that is
// ready (cloned, or with its sessions ready) says nothing; the others say what is going on. A word nobody named says nothing.
func projectStateText(l i18n.Lang, s string) string {
	switch s {
	case "registered", "cloning", "clone_failed", "paused", "removing":
		return l.T("proj.state." + s)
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
func markWaitingAgents(l i18n.Lang, ws []projWSView, project string, asks []ProjectMergeAsk, now time.Time) {
	for _, a := range asks {
		if a.Project != project || !askWaits(a, now) {
			continue
		}
		for i := range ws {
			for j := range ws[i].Agents {
				if ws[i].Name == a.Workspace && ws[i].Agents[j].Name == a.Agent {
					ws[i].Agents[j].Right, ws[i].Agents[j].Ask = l.T("home.merge"), true
				}
			}
		}
	}
}

// listCounts is the right of a row of the Projects list: what the project holds ("2 workspaces, 4 agents"), not its limits (CONSOLE-FIT-7).
func listCounts(l i18n.Lang, row ProjectPageRow, now time.Time) string {
	ws := projectWorkspaceViews(l, row.Workspaces, false, now)
	if len(ws) == 0 {
		if h := row.Held; h != nil && h.Workspaces > 0 && h.Workspaces <= maxPageWorkspaces && h.Agents >= 0 { // the list reads no rows: the numbers the source counted, in the same words
			return countsLine(l, h.Workspaces, min(h.Agents, h.Workspaces*maxPageAgents))
		}
		return l.T("proj.noWorkspace")
	}
	return projectCounts(l, ws)
}
