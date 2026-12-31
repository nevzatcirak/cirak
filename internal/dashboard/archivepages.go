package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/crafts"
	"github.com/nevzatcirak/cirak/internal/i18n"
)

// ARCHIVE-PAGES (task #2722 items 2 to 4, D213; approved look G-Archive, G-Cleanup, G-Archived of PR #2718): archiving is a page of its own. G-Archive opens from an agent's page and
// G-Cleanup from the project's "Clean up" row; nothing is typed, the page is the second yes. Several agents are archived one after another by the page's script (dashboard-agents.js), each
// with the same POST as before (AGENT-ARCHIVE-BTN); one that is refused says why beside its name and the others go on. G-Archived lists the archived agents with date and size; its
// "Download" waits for ARCHIVE-DOWNLOAD, so a row has no button.

// ArchivedAgent is one archived agent of a project: its name, the name of the workspace it was in, when it was archived and the size of its export on the server.
type ArchivedAgent struct {
	Name, Workspace string
	At              time.Time
	Bytes           int64
}

// ErrNoArchives is an ArchivedSource's answer when the Bridge keeps no archives (no artifact directory): there is no G-Archived page and no count.
var ErrNoArchives = errors.New("no archives on this Bridge")

// ArchivedSource is optional on a ProjectPagesSource: the archived agents of one project, read from their exports. A source without it has no G-Archived page and no count.
type ArchivedSource interface {
	ArchivedAgents(ctx context.Context, project string) ([]ArchivedAgent, error)
}

const (
	archKindOne      = "one"
	archKindCleanup  = "cleanup"
	archKindArchived = "archived"
	maxArchivedRows  = 200
)

// archivePath reads <project>/cleanup, <project>/archived and <project>/<workspace>/<agent>/archive; ok is false for anything else.
func archivePath(rest string) (kind, project, ws, agent string, ok bool) {
	p := strings.Split(rest, "/")
	switch {
	case len(p) == 2 && projectName(p[0]) && (p[1] == archKindCleanup || p[1] == archKindArchived):
		return p[1], p[0], "", "", true
	case len(p) == 4 && p[3] == "archive" && projectName(p[0]) && !projectWriteWords[p[1]] && pageAgentName.MatchString(p[1]) && pageAgentName.MatchString(p[2]):
		return archKindOne, p[0], p[1], p[2], true
	}
	return "", "", "", "", false
}

type archView struct {
	Kind, Project, H1, Intro string
	Facts                    []archFact // G-Archive: the project, the last job, when it worked
	Rows                     []archRow
	Kept, Gone               string
	Button                   string // the one button's words; "" when nothing can be archived
	ButtonOff                bool   // G-Cleanup: no box is ticked, so the button waits for one (FIX-2847, D235)
	Cancel                   string // where Cancel goes
	Words                    string // the script's words (JSON), in the page's language
	Off                      string // archiving is not switched on, or nothing to clean up: one sentence instead of the button
	Leave                    string // G-Cleanup: what leaving the page does
	Summary                  string // G-Archived: "3 agents, 4 MB on this server."
}

type archFact struct{ Name, Value string }

type archRow struct {
	Display, FaceSrc, Letter, Kind string
	KindOwn                        bool
	Label                          string // the job and the date, or the date and the size
	WID, Agent                     string // a row the button archives: both set
	Why                            string // why this one cannot be archived now
	Work                           string // G-Cleanup: "its work" under the job (FIX-2847, D235)
	Tick, Ticked                   bool   // G-Cleanup: the row has a box (it can be archived), ticked when its work is saved
}

// archiveWrite is the write an archive page's button makes (console write template); the person of the request may archive when the access table lets them make it.
const archiveWrite = "/workspaces/{id}/agents/{agent}/archive"

// mayArchive says the person of the request may archive (FIX-2847, D235): who may not sees no button and no box. The gate and the Bridge still check the write itself.
func mayArchive(ctx context.Context) bool {
	p, ok := access.PersonFrom(ctx)
	return ok && access.WriteAllowed(p, "", archiveWrite)
}

// archiveView builds the page of the kind; ok is false when the project or the agent is not there (404).
func (d *dash) archiveView(ctx context.Context, l i18n.Lang, m ProjectPagesModel, kind, project, ws, agent string) (*archView, bool) {
	var row *ProjectPageRow
	for i := range m.Rows {
		if m.Rows[i].Name == project {
			row = &m.Rows[i]
		}
	}
	if row == nil {
		return nil, false
	}
	now := d.now()
	v := &archView{Kind: kind, Project: project, Cancel: projectsPrefix + project, Words: archWords(l, false)}
	views := projectWorkspaceViews(l, row.Workspaces, m.ArchiveOn, now)
	switch kind {
	case archKindOne:
		for _, w := range views {
			if w.Name != ws {
				continue
			}
			for _, a := range w.Agents {
				if a.Name != agent {
					continue
				}
				v.H1, v.Cancel = l.T("arch.one.h", a.Display), agentHref(project, ws, a.Name)
				worked := l.T("proj.right.never")
				if !a.lastRun.IsZero() {
					worked = dayWord(l, a.lastRun, now)
				}
				v.Facts = []archFact{{l.T("arch.project"), project}, {l.T("arch.lastJob"), a.Quiet}, {l.T("arch.worked"), worked}, {l.T("arch.work"), l.Capital(agentWorkWords(l, a.work))}}
				v.Kept, v.Gone = l.T("arch.kept.one"), l.T("arch.gone")
				r := archRowOf(a, w, l.T("arch.row.job", a.Quiet, worked))
				v.Rows = []archRow{r}
				switch {
				case !m.ArchiveOn:
					v.Off = l.T("arch.off")
				case r.WID != "" && !mayArchive(ctx):
					v.Rows[0].WID, v.Rows[0].Agent, v.Off = "", "", l.T("arch.noRight")
				case r.WID != "":
					v.Button = l.T("arch.one.go", a.Display)
				case r.Why == "":
					v.Off = l.T("arch.layout")
				}
				return v, true
			}
		}
		return nil, false
	case archKindCleanup:
		v.H1, v.Intro, v.Leave = l.T("proj.cleanup"), l.T("arch.cleanup.intro"), l.T("arch.cleanup.leave")
		v.Kept, v.Gone = l.T("arch.kept.many"), l.T("arch.gone")
		may := mayArchive(ctx)
		targets, ticked := 0, 0
		for _, w := range views {
			for _, a := range w.Agents {
				if a.isRunning || !a.ownDir || a.lastRun.IsZero() || now.Sub(a.lastRun) < cleanupAfter {
					continue
				}
				r := archRowOf(a, w, l.T("arch.row.job", a.Quiet, dayWord(l, a.lastRun, now)))
				r.Work = l.T("arch.work.row", agentWorkWords(l, a.work))
				switch {
				case r.WID != "" && !may: // D235: who may not archive gets no box and no target
					r.WID, r.Agent = "", ""
				case r.WID != "":
					targets++
					r.Tick, r.Ticked = true, a.work.saved() // D235: ticked when its work is on GitHub or it changed nothing; not known is not ticked
					if r.Ticked {
						ticked++
					}
				}
				v.Rows = append(v.Rows, r)
			}
		}
		switch {
		case len(v.Rows) == 0:
			v.Off, v.Kept, v.Gone, v.Leave = l.T("arch.cleanup.none"), "", "", ""
		case !m.ArchiveOn:
			v.Off = l.T("arch.off")
		case !may:
			v.Off = l.T("arch.noRight")
		case ticked > 0:
			v.Button = l.N("arch.cleanup.go", ticked)
		case targets > 0:
			v.Button, v.ButtonOff = l.T("arch.cleanup.pick"), true
		}
		if v.Button != "" {
			v.Words = archWords(l, true)
		}
		return v, true
	case archKindArchived:
		src, ok := d.projects.(ArchivedSource)
		if !ok {
			return nil, false
		}
		list, err := src.ArchivedAgents(ctx, project)
		if errors.Is(err, ErrNoArchives) {
			return nil, false
		}
		if err != nil {
			v.H1, v.Off = l.T("proj.archived"), l.T("arch.archived.unread")
			return v, true
		}
		sort.SliceStable(list, func(i, j int) bool { return list[i].At.After(list[j].At) })
		v.H1 = l.T("proj.archived")
		var total int64
		for _, a := range list {
			if !pageAgentName.MatchString(a.Name) || a.Bytes < 0 {
				continue
			}
			total += a.Bytes
			if len(v.Rows) >= maxArchivedRows {
				continue
			}
			r := archRow{Display: displayName(a.Name), Kind: displayName(crafts.Gloss(a.Name)), Label: l.T("arch.archived.row", dateWord(l, a.At, now), archSize(l, a.Bytes))}
			r.FaceSrc, r.Letter = agentFace(a.Name)
			if r.Kind == "" {
				r.Kind, r.KindOwn = l.T("proj.kind.agent"), true
			}
			v.Rows = append(v.Rows, r)
		}
		v.Summary = l.N("arch.archived.sum", len(v.Rows), archSize(l, total))
		return v, true
	}
	return nil, false
}

// archRowOf is one agent as a row of an archive page: a row the button archives (a stopped workspace, a directory of its own, archiving on) or the reason why not.
func archRowOf(a projAgentView, w projWSView, label string) archRow {
	r := archRow{Display: a.Display, FaceSrc: a.FaceSrc, Letter: a.Letter, Kind: a.Kind, KindOwn: a.KindOwn, Label: label}
	switch a.Archive {
	case archiveButton:
		r.WID, r.Agent = w.ID, a.Name
	default:
		r.Why = a.Archive
	}
	return r
}

// archSize is a size as the archive pages say it: whole megabytes (at least 1), gigabytes with one decimal from 1 GB.
func archSize(l i18n.Lang, b int64) string {
	if b >= 1<<30 {
		return l.T("size.gb", strconv.FormatFloat(float64(b)/(1<<30), 'f', 1, 64))
	}
	mb := (b + 1<<19) >> 20
	if mb < 1 {
		mb = 1
	}
	return l.T("size.mb", mb)
}

// archReasons are the closed words of a refused archive the script translates (the Bridge's reason); any other word is said as "not archived".
var archReasons = []string{"workspace_not_stopped", "workspace_busy", "workspace_agent_running", "workspace_agent_archiving", "workspace_agent_changed", "workspace_agent_nested_repo",
	"workspace_has_stashes", "workspace_receipt", "workspace_export_over_bound", "workspace_export_unverified", "workspace_agent_layout", "workspace_agent_unknown", "workspace_delete_off",
	"workspace_export_off", "workspace_storage", "workspace_unknown"}

// archWords is the script's words in the page's language: the progress, the end and every refusal in plain words; with ticks, the button's words for none, one and {n} ticked agents.
func archWords(l i18n.Lang, ticks bool) string {
	w := map[string]string{"working": l.T("arch.js.working"), "done": l.T("arch.js.done"), "no": l.T("arch.js.no"), "quiet": l.T("arch.js.quiet"),
		"bridge": l.T("arch.js.bridge"), "end": l.T("arch.js.end")}
	if f, ok := i18n.Raw(l, "arch.cleanup.go"); ticks && ok {
		w["go0"], w["go1"], w["goN"] = l.T("arch.cleanup.pick"), l.N("arch.cleanup.go", 1), f[len(f)-1]
	}
	for _, r := range archReasons {
		w[r] = l.T("arch.why." + r)
	}
	b, _ := json.Marshal(w)
	return string(b)
}

// dateWord is a day as a date, never "Today": "29 Dec", with the year when it is not this one (UTC). An archive's date is said inside a sentence ("Archived 29 Dec").
func dateWord(l i18n.Lang, t, now time.Time) string {
	t = t.UTC()
	if t.Year() != now.UTC().Year() {
		return l.T("day.date.year", t.Day(), l.T("month."+strconv.Itoa(int(t.Month()))), t.Year())
	}
	return l.T("day.date", t.Day(), l.T("month."+strconv.Itoa(int(t.Month()))))
}
