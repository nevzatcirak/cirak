package dashboard

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// ADR-038 A6 TF1b: the workspace list and page, READ-ONLY. The pages come from a read-only source (one method, pinned by a test); they show names, states, counts and times, and
// nothing else: no path, no container, no mount, no daemon text, no value. They carry no script of their own, no form and no write control: start, stop, create and delete are
// later slices (TF1c to TF1h) with a write socket of their own. Without the docker provider the source is nil and both routes answer 404.

// WorkspaceRow is one workspace as the page shows it. Every string is a closed word or a short name the page re-checks; the page never trusts a source to have checked it.
type WorkspaceRow struct {
	ID       string
	Name     string
	Template string
	Project  string // CONSOLE-S3: the registry name of the project the workspace is bound to; empty: none ("No project")
	// WorkspaceName is the workspace's own name in its project ("main", "b"; CONSOLE-LIVE-27): Name is its folder, which two workspaces of one project share. Empty: the source does not know it.
	WorkspaceName string

	Record      string // the Bridge's record: creating, running, stopped, dormant, deleted, failed, unknown
	Daemon      string // the provider's word, same set
	DaemonKnown bool   // false: the daemon did not answer or does not know the workspace
	Drift       bool   // the record and the daemon disagree
	Reason      string // the closed word of the last refusal of a start, when the Bridge knows it; empty: none recorded

	LastUse time.Time

	SessionsKnown   bool
	Sessions        int
	SessionsRunning int

	Profile        string
	ProfileVersion int
	ProfileStale   bool
	Preparing      bool // the first-open toolchain installer is running (ADR-038 A11 slice 2 (b))
	// Editor (D212): the browser editor can open for THIS workspace: the Bridge's relay is on and the template has apps.code_server. Without it the page draws no editor button.
	Editor       bool
	ProfileFiles []string // names only
}

// WorkspacesModel is what a source of the pages returns, newest use first.
type WorkspacesModel struct {
	Rows []WorkspaceRow
	Now  time.Time
	// ActionsOn says the console's workspaces socket is on, so that the pages may offer Start and Stop (STOP-BTN, task #2123).
	ActionsOn bool
	// Limit is the server's max_workspaces (ROOM, D222): the list says "8 of 24" at the top. 0: not known, no count.
	Limit int
}

// WorkspacesSource is the read-only reader of the workspace pages. Its method set is one read, pinned by a test.
type WorkspacesSource interface {
	Workspaces(ctx context.Context) (WorkspacesModel, error)
}

// WorkspaceCache is what the page of one workspace shows of its download cache (WS-CLEAN-2, ADR-038 A12 section 4). Bytes is -1 when not measured; ClearOn says that the console's
// write socket for workspaces is on, so that the page may offer the Clear downloads button.
type WorkspaceCache struct {
	Mounted      bool
	Bytes, Limit int64
	Full         bool
	ClearOn      bool
}

// WorkspaceRemoveSwitch is the optional third read of a WorkspacesSource (WS-DELETE-2, ADR-038 A14 slice 3): whether the console's removal is on (the workspaces socket is configured and the
// Bridge has its lifecycle manager). A source without it shows no Remove part.
type WorkspaceRemoveSwitch interface {
	RemoveOn() bool
}

// WorkspaceRemovalNote is the optional fifth read (FIX-2063): the sentence about a removal that is running now or that an earlier Bridge left and this one gave back ("" for none).
type WorkspaceRemovalNote interface {
	RemovalNote(id string) string
}

// WorkspaceStashReader is the optional fourth read (FIX-2063, P3-4): how many stashes the workspace's repositories have, read only on that workspace's page. ok false is "could not be told".
type WorkspaceStashReader interface {
	WorkspaceStashes(id string) (n int, ok bool)
}

// WorkspaceCacheReader is the optional second read of a WorkspacesSource: the cache of ONE workspace, read only on that workspace's page (the list walks no cache). A source
// without it shows no Downloads part.
type WorkspaceCacheReader interface {
	WorkspaceCache(ctx context.Context, id string) (WorkspaceCache, error)
}

const (
	workspacesRoute   = "/workspaces"
	workspacesPrefix  = "/workspaces/"
	maxWorkspaceRows  = 200
	maxWorkspaceFiles = 32
	maxWorkspaceName  = 64
)

var (
	workspaceIDRe   = regexp.MustCompile(`^ws_[a-z2-7]{26}$`)
	workspaceWordRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	workspaceFileRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	workspaceStates = map[string]bool{"creating": true, "running": true, "stopped": true, "dormant": true, "deleted": true, "failed": true}
)

// workBodySentence is the same text as runner.WorkBodySentence (the MCP answer of the refusal); a test holds the two equal (the dashboard does not import the runner).
// workOldSentence is runner.WorkOldSentence in the same way.
const workBodySentence = "This workspace's container is not the one Cirak makes for runs that write and run commands (for example it was made before the /tmp fix), so no run starts in it. Its files are kept. " +
	"Delete the workspace and create it again: the console's Delete or `cirak workspace delete` (both need the delete gate; where delete is not switched on yet the operator removes it on the host)."

const workOldSentence = "This workspace's container was made by another release of Cirak (its parts folder, its /tmp, its git setup or its swap differ from what this release makes), so no run starts in it. Nothing of it was changed or removed: its files, sessions and download cache are where they were. " +
	"Stop the workspace and start it again: Cirak then makes the container again (what is in /tmp and any process left running are lost; the files, sessions and download cache are kept). If it is still refused after that, export what you need, then delete the workspace and create it again: the console's Delete or `cirak workspace delete` (delete is blocked while there are stashes or an unverified export)."

// workspaceReasonSentences are the words of A6 5.2: what happened and what to do, and who does it. The key is the closed word; the word itself is never shown where its sentence is.
// A reason that is not here shows the generic line. The list is pinned against the reasons a start or a delete can answer by a test.
var workspaceReasonSentences = map[string]string{
	"workspace_cache_full":            "The workspace's download cache is full. Stop the workspace, then clear its downloads: the Clear downloads button on its page, or `cirak workspace cache clear <id>` as the service user (nothing else is removed; the next run downloads again).",
	"workspace_image":                 "The worker image, or the egress proxy image, is not in the container daemon, and Cirak never pulls one. The operator pulls it as the daemon's user, by the digest the configuration names (the first-install script does it), or builds it once: deploy/cirak-worker/README.md.",
	"workspace_filter_refused":        "The filter between Cirak and the container daemon refused the call, so nothing was started. The filter's own log names the rule (mount-unseen: it may not look into a folder of the workspace; mount-link: a folder is a link).",
	"workspace_image_root":            "The worker image, or the egress proxy image, is in the container daemon, but it would run as root or as no numeric user, so nothing was started. The operator builds it with a numeric non-root USER: deploy/cirak-worker/README.md.",
	"apps_volume":                     "The volume with Cirak's parts is missing or is not the pinned one. The operator runs cirak workspace apps build and pins it once.",
	"daemon_socket":                   "The container daemon is not the private one Cirak needs. The operator checks the deployment (docs/runbooks/ADR-038-A1-docker-live-check.md).",
	"daemon_not_rootless":             "The container daemon is not the private one Cirak needs. The operator checks the deployment (docs/runbooks/ADR-038-A1-docker-live-check.md).",
	"daemon_unreachable":              "Cirak's filter could not reach the container daemon behind it. The operator checks that the rootless daemon runs and that the filter's user can open its socket (the filter's log says which).",
	"profile_missing":                 "The profile this template names is gone. Open Profiles and make it, or pick another template.",
	"secret_expired":                  "A key of the profile is out of date or gone. Open the profile and set it again, then restart the workspace.",
	"secret_missing":                  "A key of the profile is out of date or gone. Open the profile and set it again, then restart the workspace.",
	"profile_untrusted":               "An untrusted template may not use a profile with a key. Pick a profile without one.",
	"profile_secrets":                 "Keys in workspaces are not switched on yet. The operator opens that once (workspace.profile_secrets).",
	"claude_auth_default":             "Keys in workspaces are not switched on yet. The operator opens that once (workspace.profile_secrets).",
	"workspace_quota":                 "There is no room: the disk or the workspace count is at its limit. Delete a workspace you no longer need.",
	"workspace_busy":                  "An agent is still working in it. Wait, or stop the run first.",
	"workspace_ownership":             "The folders of this workspace are not owned the way Cirak expects, so it was not started. The operator checks the state directory once (docs/runbooks/ADR-038-A1-docker-live-check.md). A workspace made before CONTAINER-UID shows this too: delete it and create it again.",
	"app_cannot_run":                  "A Cirak part does not run in this workspace's image, so it was not started. Pick a template with the standard worker image, or have the operator rebuild the image (deploy/cirak-worker/README.md).",
	"container_exited":                "The workspace's container ended right after it started, so nothing was run by this start. Stop it and start it again once; if it ends again, the operator checks the worker image and the parts volume, and a workspace made before this release is deleted and made again, because its container cannot be changed (docs/runbooks/ADR-038-W7-live-check.md 3.1).",
	"wrapper_old":                     "The parts volume holds an older wrapper that cannot be the container's main process. The operator rebuilds the volume, pins it again and makes the workspace again (docs/runbooks/ADR-038-A1-docker-live-check.md 3.1).",
	"profile_invalid":                 "A setting of the profile is outside what a workspace accepts. Open the profile, fix the field named there, then start again.",
	"workspace_has_stashes":           "Delete is blocked: the workspace has stashed changes. Nothing was removed.",
	"workspace_export_unverified":     "Delete is blocked: the export of its files could not be verified. Nothing was removed.",
	"workspace_sessions_not_archived": "Delete is blocked: a session of this workspace is not archived yet. Nothing was removed.",
	"workspace_proxy":                 "The network proxy is not running. The operator restarts Cirak.",
	"workspace_no_model_host":         "This workspace could reach no model: its template names no host to allow, and its profile holds no key of a provider Cirak knows the host of. Add the provider's key on the profile page (Connections), or name the host in the template's egress.",
	"workspace_work_body":             workBodySentence,
	"workspace_work_old":              workOldSentence,
}

// wsState is what one row says in words: a label, a chip class, the sentence of the page and the one line of the list.
type wsState struct {
	Label, Class, Sentence string
}

func workspaceWord(s string) string {
	if workspaceStates[s] {
		return s
	}
	return ""
}

// workspaceReasonText is the sentence for a failed start: the table's, the generic line with the closed word, or "not recorded".
func workspaceReasonText(reason string) string {
	if s, ok := workspaceReasonSentences[reason]; ok {
		return s
	}
	if workspaceWordRe.MatchString(reason) {
		return "The workspace could not start. Reason: " + reason
	}
	return "The workspace could not start. Reason not recorded."
}

func workspaceStateOf(r WorkspaceRow) (st wsState, reasonText string) {
	rec := workspaceWord(r.Record)
	dmn := ""
	if r.DaemonKnown {
		dmn = workspaceWord(r.Daemon)
	}
	notFound := wsState{"Not found in the daemon", "chip chip--warn", "The daemon does not know this workspace" + recordSaid(rec) + ". The operator checks the daemon (docs/runbooks/ADR-038-A1-docker-live-check.md)."}
	switch {
	case rec == "failed" || (r.DaemonKnown && dmn == "failed"):
		return wsState{"Failed", "chip chip--error", "The workspace could not start."}, workspaceReasonText(r.Reason)
	case rec == "creating" || (r.DaemonKnown && dmn == "creating"):
		return wsState{"Creating", "chip chip--info", "The workspace is being made."}, ""
	case r.DaemonKnown && dmn == "":
		return wsState{"State not known", "chip chip--warn", "The state of this workspace is not known."}, ""
	case r.DaemonKnown && dmn == "running" && r.Preparing:
		return wsState{"Preparing", "chip chip--info", "The workspace is installing the toolchains its repository asks for. The first prompt waits for it."}, ""
	case r.DaemonKnown && dmn == "running":
		return wsState{"Running", "chip chip--ok", "The workspace is running."}, ""
	case r.DaemonKnown && dmn == "stopped" && rec == "dormant", !r.DaemonKnown && rec == "dormant":
		return wsState{"Dormant", "chip chip--secondary", "The workspace is dormant: its container is down and its files are kept."}, ""
	case r.DaemonKnown && dmn == "stopped":
		return wsState{"Stopped", "chip chip--secondary", "The workspace is stopped. It starts again when an agent is asked to work in it."}, ""
	case rec == "deleted" && !r.DaemonKnown:
		return wsState{"Deleted", "chip chip--secondary", "The workspace was deleted."}, ""
	case !r.DaemonKnown && rec == "":
		return wsState{"State not known", "chip chip--warn", "The state of this workspace is not known."}, ""
	}
	return notFound, ""
}

func recordSaid(rec string) string {
	if rec == "" {
		return ""
	}
	return " (the record says " + rec + ")"
}

type wsCard struct {
	ID, Href, Name, Template string
	// InProject is "in <project>" (CONSOLE-LIVE-27): the card is called by the workspace's own name and says its project, not the folder two workspaces share.
	InProject          string
	State              wsState
	Reason             string
	DriftText          string
	Used, SessionsText string
	Stale              bool
	Acts               *wsActs
	CanGo              string // ROOM item 7 (D222): "Can go: ..." for a workspace of no project, nothing running, asleep 5 days or more; empty otherwise. Nothing goes by itself.
}

// wsActs is the Start and Stop buttons of one workspace (STOP-BTN, task #2123): Start for a stopped one, Stop (and the hidden Stop anyway) for a running one; none for anything else
// (failed, being made, dormant, not known to the daemon).
type wsActs struct {
	ID, Name    string
	Label       string // the Stop button's words when not "Stop" (CONSOLE-FIT-2: "Stop Kindi" on the page of the one agent of a workspace)
	Start, Stop bool
	Running     int
	Lang        i18n.Lang // LANG-2b: the words of the buttons where a converted page draws them; "" is English
}

// workspaceActs is nil unless the socket is on and the workspace is, by the daemon's word, Running (or Preparing) or Stopped (not dormant).
func workspaceActs(r WorkspaceRow, on bool, name string) *wsActs {
	if !on || !workspaceIDRe.MatchString(r.ID) {
		return nil
	}
	st, _ := workspaceStateOf(r)
	a := &wsActs{ID: r.ID, Name: name}
	switch st.Label {
	case "Running", "Preparing":
		a.Stop = true
		if r.SessionsKnown {
			a.Running = clampInt(r.SessionsRunning, 0, 1<<20)
		}
	case "Stopped":
		a.Start = true
	default:
		return nil
	}
	return a
}

type wsPage struct {
	Title string
	topBar
	Note        string
	Groups      []wsGroup // WORKSPACES-PAGE: by project, the project used last first
	NoProject   *wsGroup  // the workspaces of no project, behind one closed line
	Empty       bool
	One         *wsOne
	More        int
	MoreText    string
	StaleText   string
	NoProfile   string
	ProfileHref string
	Script      bool // a button of Start or Stop is on the page: it loads dashboard-wsactions.js (STOP-BTN)
	ActionsOn   bool
	RoomText    string // ROOM (D222): "8 of 24: ...", the server's workspaces against its limit; empty when the limit is not known
}

type wsOne struct {
	wsCard
	Cache             *wsCache
	Remove            *wsRemove
	Disk, ActionsText string
	Profile           string
	ProfileVersion    int
	ProfileOdd        bool
	Files             []string
	// D212: the page of one workspace in the look of the list: its project, its quiet state word, its agents with their jobs.
	ProjectName, Word, Class string
	RemoveBack               bool // LIVE-EYES-31: opened from "Decide first" on the removal page of its project: a way back to it
	Agents                   []wsAgentView
}

// workspaceActionsText is what the Actions part of a workspace's page says besides its buttons.
func workspaceActionsText(on bool) string {
	if on {
		return "Start and stop are here. Removing the workspace is the Remove card below."
	}
	return "Start and stop from the console are not switched on (set console.workspaces_socket). Removing the workspace is the Remove card below."
}

const workspaceStaleText = "The profile changed after this workspace started. Restart it to apply."

func sessionsText(r WorkspaceRow) string {
	switch {
	case !r.SessionsKnown:
		return "" // nothing is said of what was not read: a stopped workspace has no count to give
	case r.Sessions <= 0:
		return "No sessions"
	case r.Sessions == 1:
		return "1 session, " + strconv.Itoa(clampInt(r.SessionsRunning, 0, 1)) + " running"
	}
	return fmt.Sprintf("%d sessions, %d running", clampInt(r.Sessions, 0, 1<<20), clampInt(r.SessionsRunning, 0, r.Sessions))
}

func clampInt(n, lo, hi int) int {
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}

func (d *dash) workspaceCard(now time.Time, r WorkspaceRow) wsCard {
	st, reason := workspaceStateOf(r)
	c := wsCard{ID: r.ID, Href: workspacesPrefix + r.ID, Name: capText(r.Name, maxWorkspaceName), Template: capText(r.Template, 40), State: st, Reason: reason,
		Used: "Never used", SessionsText: sessionsText(r), Stale: r.ProfileStale}
	if !r.LastUse.IsZero() {
		c.Used = "Used " + relTime(now, r.LastUse)
	}
	if rec, dmn := workspaceWord(r.Record), workspaceWord(r.Daemon); r.Drift && r.DaemonKnown && rec != "" && dmn != "" && rec != dmn {
		c.DriftText = "The record says " + rec + " but the daemon says " + dmn + "."
	}
	if n := capText(r.WorkspaceName, maxWorkspaceName); n != "" && r.Project != "" {
		c.Name, c.InProject = n, "in "+capText(r.Project, maxWorkspaceName)
	}
	if c.Name == "" {
		c.Name = "workspace"
	}
	c.CanGo = workspaceCanGo(now, r)
	return c
}

// canGoAfter is how long a workspace of no project sleeps before the page marks that it can go (D222).
const canGoAfter = 5 * 24 * time.Hour

// workspaceCanGo marks a workspace that can go: of no project, recorded stopped and not running by the daemon's word, no session running, and last used 5 days ago or more (a
// workspace never used is not known to sleep, and is not marked). It removes nothing: the person does, on its page, where the work is exported first.
func workspaceCanGo(now time.Time, r WorkspaceRow) string {
	if r.Project != "" || r.Record != "stopped" || (r.DaemonKnown && r.Daemon != "stopped") || r.SessionsRunning > 0 || r.LastUse.IsZero() {
		return ""
	}
	asleep := now.Sub(r.LastUse)
	if asleep < canGoAfter {
		return ""
	}
	return fmt.Sprintf("Can go: no project, nothing running, asleep for %d days. Removing it exports its work first (on its page); nothing is removed by itself.", int(asleep/(24*time.Hour)))
}

func (d *dash) workspacesHandler(one bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.workspaces == nil {
			http.NotFound(w, r)
			return
		}
		id := ""
		if one {
			id = strings.TrimPrefix(r.URL.Path, workspacesPrefix)
			if !workspaceIDRe.MatchString(id) {
				http.NotFound(w, r)
				return
			}
		}
		v := wsPage{Title: "Workspaces - Cirak", topBar: d.topBarIn(r.Context(), "workspaces", workspacesRoute)}
		status := http.StatusOK
		m, err := d.workspaces.Workspaces(r.Context())
		if err != nil {
			v.Note = "The workspaces could not be read just now. Nothing was changed."
			status = http.StatusServiceUnavailable
		} else {
			now := m.Now
			if now.IsZero() {
				now = time.Now()
			}
			rows := m.Rows
			v.RoomText = workspaceRoomText(len(rows), m.Limit)
			if len(rows) > maxWorkspaceRows {
				v.More = len(rows) - maxWorkspaceRows
				v.MoreText = fmt.Sprintf("%d more workspaces are not listed.", v.More)
				rows = rows[:maxWorkspaceRows]
			}
			if one {
				found := false
				for _, row := range rows {
					if row.ID != id {
						continue
					}
					found = true
					o := &wsOne{wsCard: d.workspaceCard(now, row), Disk: "not measured", ActionsText: workspaceActionsText(m.ActionsOn)}
					o.Acts = workspaceActs(row, m.ActionsOn, o.Name)
					agents, working, _ := d.workspaceAgents(r.Context())
					o.Agents, o.ProjectName = agents[row.ID], capText(row.Project, maxWorkspaceName)
					o.RemoveBack = o.ProjectName != "" && r.URL.Query().Get("from") == "remove"
					o.Word, o.Class = wsWord(o.State, working[row.ID] || row.SessionsRunning > 0)
					v.Script = o.Acts != nil
					if cr, ok := d.workspaces.(WorkspaceCacheReader); ok {
						o.Cache = workspaceCacheView(r.Context(), cr, row)
					}
					if rs, ok := d.workspaces.(WorkspaceRemoveSwitch); ok {
						o.Remove = workspaceRemoveView(row, rs.RemoveOn())
						if o.Remove != nil {
							if sr, ok := d.workspaces.(WorkspaceStashReader); ok {
								n, known := sr.WorkspaceStashes(row.ID)
								o.Remove.Stashes = stashText(n, known)
							}
							if nr, ok := d.workspaces.(WorkspaceRemovalNote); ok {
								o.Remove.Note2 = nr.RemovalNote(row.ID)
							}
						}
					}
					switch {
					case row.Profile == "":
					case profileNameRe.MatchString(row.Profile):
						o.Profile, o.ProfileVersion = row.Profile, clampInt(row.ProfileVersion, 0, 1<<30)
					default:
						o.ProfileOdd = true
					}
					for _, f := range row.ProfileFiles {
						if len(o.Files) >= maxWorkspaceFiles {
							break
						}
						if workspaceFileRe.MatchString(f) {
							o.Files = append(o.Files, f)
						}
					}
					v.One, v.Title = o, capText(o.Name, maxWorkspaceName)+" - Cirak"
				}
				if !found {
					http.NotFound(w, r)
					return
				}
			} else {
				cards := map[string]wsCard{}
				var shown []WorkspaceRow
				for _, row := range rows {
					if workspaceIDRe.MatchString(row.ID) {
						c := d.workspaceCard(now, row)
						c.Acts = workspaceActs(row, m.ActionsOn, c.Name)
						v.Script = v.Script || c.Acts != nil
						cards[row.ID] = c
						shown = append(shown, row)
					}
				}
				agents, working, noAgents := d.workspaceAgents(r.Context())
				v.Groups, v.NoProject = workspaceGroups(shown, cards, agents, working, noAgents)
				v.Empty = len(cards) == 0
			}
		}
		v.StaleText = workspaceStaleText
		var buf bytes.Buffer
		if workspacesTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	})
}

var workspacesTemplate = template.Must(template.Must(template.New("ws").Funcs(langFuncs).Parse(`{{define "wslist"}}<table class="wst"><thead><tr><th scope="col">Workspace</th><th scope="col">Agents</th><th scope="col">Working on</th><th scope="col">State</th><th scope="col"><span class="visually-hidden">Actions</span></th></tr></thead>
{{range .}}<tbody>{{$r := .}}{{range $i, $a := .Agents}}<tr>{{if eq $i 0}}{{template "wscell1" $r}}{{end}}<td><a class="wst-ag" href="{{$a.Href}}">{{if $a.FaceSrc}}<img class="face" src="{{$a.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{$a.Letter}}</span>{{end}}<span class="hrow-text"><span class="hrow-name">{{$a.Name}}</span>{{if $a.Gloss}}<span class="hrow-quiet">{{$a.Gloss}}</span>{{end}}</span></a></td><td>{{$a.Job}}</td>{{if eq $i 0}}{{template "wscell2" $r}}{{end}}</tr>
{{else}}<tr>{{template "wscell1" $r}}<td class="label" colspan="2">{{.NoAgents}}</td>{{template "wscell2" $r}}</tr>
{{end}}</tbody>
{{end}}</table>{{end}}{{define "wscell1"}}<td rowspan="{{.Span}}"><a href="{{.Href}}"><strong>{{.Name}}</strong></a>{{if .Stale}}<p class="chip chip--warn chip--wrap">{{.StaleText}}</p>{{end}}{{if .CanGo}}<p class="chip chip--warn chip--wrap ws-cango">{{.CanGo}}</p>{{end}}</td>{{end}}{{define "wscell2"}}<td rowspan="{{.Span}}"><span class="{{.Class}}">{{.Word}}</span><br><span class="label">{{.Used}}</span>{{if .Reason}}<br><span class="label">{{.Reason}}</span>{{end}}{{if .DriftText}}<br><span class="label">{{.DriftText}}</span>{{end}}</td><td rowspan="{{.Span}}">{{template "wsacts" .Acts}}</td>{{end}}{{define "wsacts"}}{{with .}}<p class="ws-acts">{{if .Stop}}<button class="btn" type="button" data-act="stop" data-ws="{{.ID}}" data-name="{{.Name}}" data-running="{{.Running}}">Stop</button> <button class="btn" type="button" data-act="stop-anyway" data-ws="{{.ID}}" data-name="{{.Name}}" hidden>Stop anyway</button>{{end}}{{if .Start}}<button class="btn" type="button" data-act="start" data-ws="{{.ID}}" data-name="{{.Name}}">Start</button>{{end}} <span class="label" data-out role="status"></span></p>
{{end}}{{end}}`)).Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
<link rel="stylesheet" href="/v6.css">
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + sideOpen + `<main id="content" tabindex="-1" class="wrap"{{with .ContentEN}} lang="{{.}}"{{end}}>
<section aria-labelledby="h-main" class="cards">
{{if .Note}}<h1 id="h-main">Workspaces</h1>
<div class="card"><div class="state"><h2>Nothing to show</h2><p>{{.Note}}</p></div></div>
{{else if .One}}<h1 id="h-main">{{.One.Name}}</h1>
<p class="label"><a href="/workspaces">All workspaces</a>{{if .One.ProjectName}} · {{.One.ProjectName}}{{end}}{{if .One.RemoveBack}} · <a href="/projects/{{.One.ProjectName}}/remove">Back to removing {{.One.ProjectName}}</a>{{end}}</p>
<div class="card ws-card">
<h2>State</h2>
<p><span class="{{.One.Class}}">{{.One.Word}}</span> <span class="label">{{.One.Used}}</span></p>
<p>{{.One.State.Sentence}}</p>
{{if .One.Reason}}<p>{{.One.Reason}}</p>
{{end}}{{if .One.DriftText}}<p class="label">{{.One.DriftText}}</p>
{{end}}{{if .One.Stale}}<p class="chip chip--warn chip--wrap">{{$.StaleText}}</p>
{{end}}</div>
{{if .One.Agents}}<div class="card">
<h2>Agents</h2>
<ul class="hrows">
{{range .One.Agents}}<li><a class="hrow" href="{{.Href}}">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="hrow-text"><span class="hrow-name">{{.Name}}</span><span class="hrow-quiet">{{if .Job}}{{.Job}}{{else if .Gloss}}{{.Gloss}}{{end}}</span></span></a></li>
{{end}}</ul>
</div>
{{end}}<div class="card">
<h2>Template</h2>
<p class="ws-meta"><span class="label">Template</span> {{.One.Template}}</p>
<h2>Disk</h2>
<p class="ws-meta"><span class="label">Disk</span> {{.One.Disk}}</p>
</div>
{{with .One.Cache}}<div class="card">
<h2>Downloads</h2>
<p class="ws-meta"><span class="label">Downloads</span> {{.Text}}</p>
{{if .FullText}}<p class="chip chip--warn chip--wrap">{{.FullText}}</p>
{{end}}{{if .Button}}<p class="label">What the workspace's tools downloaded (modules, packages): its tools download them again on their next run, and nothing else of the workspace is removed.</p>
<p><button class="btn" type="button" id="ws-clear" data-ws="{{.ID}}" data-name="{{.Name}}" data-size="{{.Size}}">Clear downloads</button></p>
<p class="label" id="ws-clear-out" role="status"></p>
{{else if .Note}}<p class="label">{{.Note}}</p>
{{end}}</div>
{{end}}<div class="card">
<h2>Sessions</h2>
<p>{{.One.SessionsText}}</p>
</div>
<div class="card">
<h2>Open ports</h2>
<p class="label" id="ws-ports">Not available yet</p>
<h2>VS Code</h2>
<p class="label" id="ws-vscode">Not available yet</p>
</div>
<div class="card">
<h2>Profile</h2>
{{if .One.Profile}}<p><a href="/profiles/{{.One.Profile}}">{{.One.Profile}}</a>, version {{.One.ProfileVersion}}</p>
{{if .One.Files}}<p class="label">Files bound under /run/secrets (names only):</p>
<ul>
{{range .One.Files}}<li><code>{{.}}</code></li>
{{end}}</ul>{{end}}{{else if .One.ProfileOdd}}<p class="label">A profile is recorded under a name this page does not show.</p>
{{else}}<p class="label">No profile was applied to this workspace.</p>
{{end}}{{if .One.Stale}}<p>{{$.StaleText}}</p>
{{end}}</div>
<div class="card">
<h2>Actions</h2>
{{template "wsacts" .One.Acts}}<p class="label">{{.One.ActionsText}}</p>
</div>
{{with .One.Remove}}<div class="card">
<h2>Remove this workspace</h2>
<p class="label">{{.Intro}}</p>
<ul>
<li><strong>Kept:</strong> {{.Kept}}</li>
<li><strong>Lost:</strong> {{.Lost}}</li>
<li>{{.Sessions}}</li>
<li>{{.Project}}</li>
{{if .Stashes}}<li><strong>Stashes:</strong> {{.Stashes}}</li>
{{end}}</ul>
{{if .Note2}}<p class="chip chip--warn chip--wrap">{{.Note2}}</p>
{{end}}
{{if .Button}}<p class="label">To remove <strong>{{.Name}}</strong> type its ID, <code>{{.ID}}</code>:</p>
<p><input type="text" id="ws-remove-id" autocomplete="off" spellcheck="false" maxlength="40" aria-label="The workspace ID"></p>
<p><button class="btn btn--danger" type="button" id="ws-remove" data-ws="{{.ID}}" disabled>Remove workspace</button></p>
<p class="label" id="ws-remove-out" role="status"></p>
{{else}}<p class="label">{{.Note}}</p>
{{end}}</div>
{{end}}
{{else if .Empty}}<h1 id="h-main">Workspaces</h1>
{{if .RoomText}}<p class="label" id="ws-room">{{.RoomText}}</p>
{{end}}<div class="card"><div class="state"><h2>No workspace yet.</h2><p>A workspace is a container where an agent works on one repository. Creating one from the console is not available yet; ask Chat to open a repository.</p></div></div>
{{else}}<h1 id="h-main">Workspaces</h1>
{{if .RoomText}}<p class="label" id="ws-room">{{.RoomText}}</p>
{{end}}{{range .Groups}}<section class="wsg" aria-label="{{.Project}}"><h2 class="home-h">{{.Project}} <span class="label">{{.Count}}</span></h2>
{{template "wslist" .Rows}}</section>
{{end}}{{with .NoProject}}<details class="wsg"><summary>{{.Count}}</summary>
{{template "wslist" .Rows}}</details>
{{end}}{{if .More}}<p class="label">{{.MoreText}}</p>{{end}}{{end}}</section>
</main>` + sideClose + `
{{if .One}}{{if .One.Script}}<script src="/` + scriptAsk + `"></script>
<script src="/` + scriptWorkspaces + `"></script>
{{end}}{{end}}{{if .Script}}<script src="/` + scriptAsk + `"></script>
<script src="/` + scriptWsActions + `"></script>
{{end}}</body>
</html>
`))

// Script is whether the page needs dashboard-workspaces.js: a button of either part is there.
func (o *wsOne) Script() bool {
	return (o.Cache != nil && o.Cache.Button) || (o.Remove != nil && o.Remove.Button)
}

// wsRemove is the Remove part of one workspace's page: the closed text of ADR-038 A14 section 3 (what is kept, what is lost), and the typed-ID field and button only when the console's
// removal is on and the daemon's word about the workspace is known.
type wsRemove struct {
	Intro, Kept, Lost, Sessions, Project, Note, Stashes, Note2 string
	Button                                                     bool
	ID, Name                                                   string
}

// workspaceRemoveView says what the page shows of the removal. It never names a path or a container.
func workspaceRemoveView(row WorkspaceRow, on bool) *wsRemove {
	v := &wsRemove{
		Intro:    "Removing a workspace is for good. The work tree is exported first (verified), then the container and the workspace's directory are deleted. A running workspace is stopped first.",
		Kept:     "an export in the artifact directory: a git bundle of every branch, the diff of the working tree, the untracked files, the session transcripts and a manifest with their hashes.",
		Lost:     "the container and its files, and what is not pushed and not in the export: ignored files, stashes (a workspace with stashes is refused until they are applied or dropped), changes inside a nested repository (an embedded repository or a gitlink: only the parent's own files are exported), special files (pipes, sockets, devices), the reflog, local git configuration and hooks, caches and downloads, anything over the export's bound.",
		Sessions: "The sessions of the workspace are archived.",
		Project:  "A project's workspace: the project, its clone and its registry entry stay; the next session of the project makes a new workspace.",
	}
	switch {
	case !on:
		v.Note = "Removing from the console is not switched on (console.workspaces_socket). As the service user on the host: cirak workspace delete " + row.ID + " --ticket <ticket>."
	case !row.DaemonKnown:
		v.Note = "The daemon does not answer for this workspace now, so it cannot be removed from here."
	default:
		v.Button, v.ID, v.Name = true, row.ID, capText(row.Name, maxWorkspaceName)
	}
	return v
}

// wsCache is the Downloads part of one workspace's page.
type wsCache struct {
	Text, FullText, Note string
	Button               bool
	ID, Name, Size       string
}

// workspaceCacheView reads the cache of the workspace of the page and says what the page shows: the size, whether it is full, and the button only for a workspace the daemon
// reports stopped (no drift), whose container mounts the cache, when the write socket is on. A reader's error is "not measured" and nothing of it is shown.
func workspaceCacheView(ctx context.Context, cr WorkspaceCacheReader, row WorkspaceRow) *wsCache {
	c, err := cr.WorkspaceCache(ctx, row.ID)
	if err != nil {
		return &wsCache{Text: "not measured"}
	}
	if !c.Mounted {
		return &wsCache{Text: "none", Note: "This workspace has no download cache: it was made before the cache existed (delete it and create it again to have one)."}
	}
	v := &wsCache{Text: "not measured", Size: "an unmeasured amount"}
	if c.Bytes >= 0 {
		v.Size = byteText(c.Bytes)
		v.Text = v.Size
		if c.Limit > 0 {
			v.Text += " of " + byteText(c.Limit)
		}
	}
	if c.Full {
		v.FullText = "The cache is full: the workspace will not start until its downloads are cleared."
	}
	stopped := row.DaemonKnown && row.Daemon == "stopped" && !row.Drift
	switch {
	case !c.ClearOn:
		v.Note = "Clearing downloads from the console is not switched on (console.workspaces_socket). As the service user on the host: cirak workspace cache clear " + row.ID + " --ticket <ticket>."
	case stopped:
		v.Button, v.ID, v.Name = true, row.ID, capText(row.Name, maxWorkspaceName)
	case row.DaemonKnown && row.Daemon == "running":
		v.Note = "Stop the workspace to clear its downloads."
	}
	return v
}

// stashText says, before the ID is typed, what a removal would find: the number of stashes (which it refuses over) or that they could not be counted.
func stashText(n int, known bool) string {
	switch {
	case !known:
		return "could not be counted here; a removal refuses a workspace that has stashes."
	case n == 0:
		return "none."
	case n == 1:
		return "1 stash: a removal is refused until it is applied or dropped."
	}
	return fmt.Sprintf("%d stashes: a removal is refused until they are applied or dropped.", n)
}

// byteText is a size for a person: KiB, MiB or GiB with one decimal.
func byteText(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

// workspaceRoomText is the server's workspaces against its limit (ROOM, D222), said as the server's limit, not a project's: "" when the limit is not known.
func workspaceRoomText(n, limit int) string {
	if limit < 1 || limit > 64 || n < 0 {
		return ""
	}
	if n >= limit {
		return fmt.Sprintf("%d of %d: this server is full, no new workspace can be made until one is removed (the operator sets the limit, max_workspaces in the lifecycle file). A project's own number of workspaces is on its page.", n, limit)
	}
	return fmt.Sprintf("%d of %d: this server has room for %d workspaces, running and stopped (the operator sets it, max_workspaces in the lifecycle file). A project's own number of workspaces is on its page.", n, limit, limit)
}
