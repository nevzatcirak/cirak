package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/cleanup"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/workstate"
)

// CLEAN-UP-REQUEST (task #2780): the world the clean-up service reads and acts on. The facts are read when asked and again when the page opens and when the yes comes; the yes runs the removal's own
// code: a project by the projects Remover, a workspace and an agent by the workspaces service's own handler (its checks, its export, its audit line), in this process, never over the socket.

// cleanupWorkReader is the provider's reading of an agent's work (WORK-STATE): live in a running workspace, and what the last stop saw for a sleeping one.
type cleanupWorkReader interface {
	AgentWork(ctx context.Context, id workspace.ID, dir, published string, known bool) (workstate.Work, bool)
	StoppedWork(id workspace.ID, dir string) (workstate.Work, time.Time, bool)
}

type cleanupWorld struct {
	// project says whether the registry has the project and what makes it THIS one: its remote and when it was registered (A's P3-1 of #2964: a project removed and registered again under
	// the same name is not the thing the request was made about).
	project func(name string) (identity string, ok bool)
	rows    func(ctx context.Context, project string) []dashboard.ProjectWorkspaceRow // nil: no workspace rows are known
	records func(ctx context.Context) ([]workspace.Record, error)
	work    cleanupWorkReader // nil: WORK-STATE is not read
	remover projects.ProjectRemover
	ws      http.Handler // the workspaces service: nil leaves a workspace and an agent unremovable by a request
}

var cleanupWSID = regexp.MustCompile(`^ws_[a-z2-7]{26}$`)
var cleanupAgentName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)
var cleanupWordShape = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)

func cleanupSplit(target string) (id, agent string) {
	id, agent, _ = strings.Cut(target, "/")
	return id, agent
}

const maxCleanupFacts = 8

func cleanupCount(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// workFacts are the lines of what stands against removing a folder: files not committed, commits that may be nowhere else. They say what the copy says; an unknown is said as unknown.
func workFacts(name string, w workstate.Work, known bool) []string {
	if !known {
		return []string{name + ": what is in its copy is not known while it sleeps"}
	}
	var out []string
	if w.Files.Known && w.Files.Count > 0 {
		out = append(out, name+": "+cleanupCount(w.Files.Count, "file is", "files are")+" not committed")
	}
	if w.Commits.Known && w.Commits.Count > 0 && w.Pub != workstate.PubSame {
		switch w.Pub {
		case workstate.PubNever, workstate.PubAhead, workstate.PubDiverge:
			out = append(out, name+": "+cleanupCount(w.Commits.Count, "commit is", "commits are")+" nowhere else (not published)")
		default:
			out = append(out, name+": "+cleanupCount(w.Commits.Count, "commit", "commits")+" since the work began; whether they are on GitHub is not known")
		}
	}
	return out
}

func (c *cleanupWorld) workOf(ctx context.Context, id workspace.ID, dir string, running bool) (workstate.Work, bool) {
	if c.work == nil || dir == "" {
		return workstate.Work{}, false
	}
	if running {
		return c.work.AgentWork(ctx, id, dir, "", false)
	}
	w, _, ok := c.work.StoppedWork(id, dir)
	return w, ok
}

func (c *cleanupWorld) facts(ctx context.Context, kind, target string) (cleanup.Facts, error) {
	var f cleanup.Facts
	var fp []string
	switch kind {
	case cleanup.KindProject:
		if c.project == nil {
			return f, nil
		}
		ident, ok := c.project(target)
		if !ok {
			return f, nil
		}
		f.Exists = true
		fp = append(fp, "p:"+ident)
		f.Goes = []string{"the project's entry in the list", "its clone on this machine (archived first)", "the publishing records and the key of its own"}
		f.Stays = []string{"the repository and every branch on GitHub", "the archive of the clone", "the archives of its workspaces"}
		var rows []dashboard.ProjectWorkspaceRow
		if c.rows != nil {
			rows = c.rows(ctx, target)
		}
		if len(rows) > 0 {
			ids := []string{}
			for _, r := range rows {
				ids = append(ids, r.Name)
			}
			f.Against = append(f.Against, cleanupCount(len(rows), "workspace still exists", "workspaces still exist")+" ("+strings.Join(ids, ", ")+"): the removal is refused until they are removed")
		}
		for _, r := range rows {
			fp = append(fp, "w:"+r.ID+":"+r.State)
			for _, a := range r.Agents {
				fp = append(fp, fmt.Sprintf("a:%s:%s:%v:%d", r.ID, a.Name, a.Running, a.LastRun.Unix()))
			}
		}
	case cleanup.KindWorkspace, cleanup.KindAgent:
		id, agent := cleanupSplit(target)
		if !cleanupWSID.MatchString(id) || (kind == cleanup.KindAgent) != (agent != "") || (agent != "" && !cleanupAgentName.MatchString(agent)) || c.records == nil {
			return f, nil
		}
		recs, err := c.records(ctx)
		if err != nil {
			return f, err
		}
		var rec *workspace.Record
		for i := range recs {
			if string(recs[i].ID) == id && recs[i].Status != workspace.StatusDeleted {
				rec = &recs[i]
			}
		}
		if rec == nil {
			return f, nil
		}
		var rows []dashboard.ProjectWorkspaceRow
		if c.rows != nil && rec.Binding.Project != "" {
			rows = c.rows(ctx, rec.Binding.Project)
		}
		var row *dashboard.ProjectWorkspaceRow
		for i := range rows {
			if rows[i].ID == id {
				row = &rows[i]
			}
		}
		running := rec.Status == workspace.StatusRunning
		fp = append(fp, "s:"+string(rec.Status), "u:"+rec.UpdatedAt.UTC().Format(time.RFC3339))
		if kind == cleanup.KindWorkspace {
			f.Goes = []string{"the workspace and its container", "every agent's copy in it (exported first)"}
			f.Stays = []string{"the export of the workspace, in the archive", "the project and its clone", "branches already pushed to GitHub"}
			if running {
				f.Against = append(f.Against, "the workspace is running now")
			}
			if row != nil {
				for _, a := range row.Agents {
					fp = append(fp, fmt.Sprintf("a:%s:%v:%d", a.Name, a.Running, a.LastRun.Unix()))
					if a.Running {
						f.Against = append(f.Against, "agent "+a.Name+" is working now")
					}
					if w, ok := c.workOf(ctx, rec.ID, a.Directory, running); true {
						f.Against = append(f.Against, workFacts(a.Name, w, ok)...)
						fp = append(fp, "h:"+a.Name+":"+w.Head)
					}
				}
			}
		} else {
			f.Goes = []string{"the agent's own copy (exported first)", "its sessions are archived"}
			f.Stays = []string{"the workspace and the other agents in it", "the export of the agent, in the archive", "branches already pushed to GitHub"}
			var found *dashboard.ProjectAgentRow
			if row != nil {
				for i := range row.Agents {
					if row.Agents[i].Name == agent {
						found = &row.Agents[i]
					}
				}
			}
			if found == nil {
				return cleanup.Facts{}, nil
			}
			fp = append(fp, fmt.Sprintf("a:%s:%v:%d", agent, found.Running, found.LastRun.Unix()))
			if found.Running {
				f.Against = append(f.Against, "the agent is working now")
			}
			w, ok := c.workOf(ctx, rec.ID, found.Directory, running)
			f.Against = append(f.Against, workFacts(agent, w, ok)...)
			fp = append(fp, "h:"+w.Head)
		}
		f.Exists = true
	default:
		return f, errors.New("kind")
	}
	if len(f.Against) > maxCleanupFacts {
		f.Against = f.Against[:maxCleanupFacts]
	}
	sort.Strings(fp)
	sum := sha256.Sum256([]byte(kind + "|" + target + "|" + strings.Join(fp, "|")))
	f.Print = hex.EncodeToString(sum[:16])
	return f, nil
}

// serveJSON runs the workspaces service's own handler in this process and returns the closed reason of its answer ("" for a success).
func (c *cleanupWorld) serveWorkspace(ctx context.Context, path, confirm, operator string) (string, error) {
	if c.ws == nil {
		return "cleanup_disabled", nil
	}
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodPost, path, strings.NewReader(`{"confirm":"`+confirm+`"}`))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cirak-Operator", operator)
	rec := &cleanupRecorder{h: http.Header{}, status: http.StatusOK}
	c.ws.ServeHTTP(rec, req)
	if rec.status >= 200 && rec.status < 300 {
		return "", nil
	}
	var a struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(rec.body, &a)
	if cleanupWordShape.MatchString(a.Reason) {
		return a.Reason, nil
	}
	return "cleanup_failed", nil
}

type cleanupRecorder struct {
	h      http.Header
	status int
	body   []byte
}

func (r *cleanupRecorder) Header() http.Header { return r.h }
func (r *cleanupRecorder) WriteHeader(s int)   { r.status = s }
func (r *cleanupRecorder) Write(b []byte) (int, error) {
	if len(r.body) < 4<<10 {
		r.body = append(r.body, b...)
	}
	return len(b), nil
}

func (c *cleanupWorld) exec(ctx context.Context, kind, target, operator string) (string, error) {
	switch kind {
	case cleanup.KindProject:
		if c.remover == nil {
			return "remove_disabled", nil
		}
		_, err := c.remover.Remove(ctx, target)
		if err != nil {
			var pe *projects.Error
			if errors.As(err, &pe) && cleanupWordShape.MatchString(pe.Reason) {
				return pe.Reason, nil
			}
			return "cleanup_failed", nil
		}
		return "", nil
	case cleanup.KindWorkspace:
		return c.serveWorkspace(ctx, "/workspaces/"+target+"/remove", target, operator)
	case cleanup.KindAgent:
		id, agent := cleanupSplit(target)
		return c.serveWorkspace(ctx, "/workspaces/"+id+"/agents/"+agent+"/archive", agent, operator)
	}
	return "", errors.New("kind")
}

func slogCleanup(e cleanup.Event) {
	attrs := []any{"event", e.Event, "source", "cleanup", "kind", e.Kind, "target", e.Target, "caller", e.Caller, "state", e.State}
	for _, kv := range [][2]string{{"reason", e.Word}, {"operator", e.By}, {"request", e.ID}} {
		if kv[1] != "" {
			attrs = append(attrs, kv[0], kv[1])
		}
	}
	slog.Info("clean-up request", attrs...)
}

var _ io.Writer = (*cleanupRecorder)(nil)

// cleanupAsks are the requests that wait, read afresh: each pending one is looked at again (its facts, its fall) when the page opens. At most the service's own bound.
func cleanupAsks(ctx context.Context, svc *cleanup.Service) []dashboard.CleanupAsk {
	if svc == nil {
		return nil
	}
	recs, err := svc.List()
	if err != nil {
		return nil
	}
	var out []dashboard.CleanupAsk
	for _, r := range recs {
		if r.State != cleanup.StatePending || len(out) >= 10 {
			continue
		}
		v, verr := svc.View(ctx, r.ID)
		if verr != nil || v.Record.State != cleanup.StatePending {
			continue
		}
		out = append(out, dashboard.CleanupAsk{Request: v.Record.ID, Kind: v.Record.Kind, Target: v.Record.Target, Caller: v.Record.Caller, Reason: v.Record.Reason,
			Goes: v.Facts.Goes, Stays: v.Facts.Stays, Against: v.Facts.Against, State: v.Record.State, Expires: v.Record.Expires})
	}
	return out
}

// cleanupTools is the service as the MCP tools hold it: Request and View only.
type cleanupTools struct{ s *cleanup.Service }

func (c cleanupTools) Request(ctx context.Context, caller, kind, target, reason, key string) (cleanup.Result, *cleanup.Error) {
	return c.s.Request(ctx, caller, kind, target, reason, key)
}
func (c cleanupTools) View(ctx context.Context, id string) (cleanup.Result, *cleanup.Error) {
	return c.s.View(ctx, id)
}

// wireCleanup builds the service for a process that writes the registry directory and is not read-only; any other process has none, so it has neither the tools, nor the routes, nor the cards.
func (w *projectsWiring) wireCleanup(env func(string) string, rt *workspaceRuntime, rm projects.ProjectRemover, readOnly bool) {
	if w == nil || w.reg == nil || w.cfg == nil || w.cfg.RegistryDir == "" || readOnly || !w.reg.Writable() {
		return
	}
	world := &cleanupWorld{project: func(name string) (string, bool) {
		e, ok := w.reg.Get(name)
		return e.Remote + "|" + e.CreatedAt, ok
	}, remover: rm}
	if rt != nil {
		if reg := rt.Registry(); reg != nil {
			world.records = reg.List
		}
		if svc := workspacesServiceFromEnv(env, rt); svc != nil {
			world.ws = svc
		}
		if wr, ok := rt.Provider().(cleanupWorkReader); ok {
			world.work = wr
		}
		if ens, prov := rt.Ensurer(), agentRunningOf(rt.Provider()); ens != nil && prov != nil {
			world.rows = func(ctx context.Context, project string) []dashboard.ProjectWorkspaceRow {
				return ens.projectWorkspaces(ctx, project, prov.AgentRunning)
			}
		}
	}
	w.cleanup = &cleanup.Service{Dir: w.cfg.RegistryDir, Facts: world.facts, Exec: world.exec, Audit: slogCleanup}
}
