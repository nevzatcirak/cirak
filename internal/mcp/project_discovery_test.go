package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/security"
)

// R4-DISC (rc.5): OpenCode 1.19.4 exposes GET /project (all projects, independent of the server cwd) and
// GET /session?scope=project&directory=<worktree> (all sessions of that project). Discovery must therefore list the
// sessions of every project whose worktree is under an allowed root, not only the server's current project. The
// per-session calls still carry the session's own directory (the existing authorized()/WithDirectory path).
//
// The fake models the live server: a plain GET /session (no scope) answers the server's own project (the global one);
// only scope=project with a directory answers another project.

type projectUpstream struct {
	mu          sync.Mutex
	projects    []opencode.Project
	sessions    map[string]opencode.Session
	lists       []string
	statuses    []string
	permissions []string
	messages    []string
	prompts     []string
	aborts      []string
	failProject string
	noProjects  bool
}

func (u *projectUpstream) setFailProject(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.failProject = id
}

func (u *projectUpstream) projectSessions(pid string) []opencode.Session {
	out := []opencode.Session{}
	for _, s := range u.sessions {
		if s.ProjectID == pid {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (u *projectUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	defer u.mu.Unlock()
	q := r.URL.Query()
	switch {
	case r.URL.Path == "/project" && r.Method == http.MethodGet:
		if u.noProjects {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(u.projects)
	case r.URL.Path == "/session" && r.Method == http.MethodGet:
		dir, scope, limit := q.Get("directory"), q.Get("scope"), q.Get("limit")
		u.lists = append(u.lists, dir+"|"+scope+"|"+limit)
		if scope != "project" {
			// The live plain list is the server's own project (the global one); it never sees the git project.
			_ = json.NewEncoder(w).Encode(u.projectSessions("global"))
			return
		}
		// The live resolver picks the project that contains the directory (the longest matching worktree; the
		// global project's literal "/" contains every absolute directory), not an exact worktree match.
		pid, best := "", ""
		for _, p := range u.projects {
			if p.Worktree != "/" && dir != p.Worktree && !strings.HasPrefix(dir, strings.TrimSuffix(p.Worktree, "/")+"/") {
				continue
			}
			if len(p.Worktree) > len(best) {
				pid, best = p.ID, p.Worktree
			}
		}
		if pid == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if u.failProject == pid {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(u.projectSessions(pid))
	case r.URL.Path == "/session/status" && r.Method == http.MethodGet:
		u.statuses = append(u.statuses, q.Get("directory"))
		_, _ = w.Write([]byte(`{}`))
	case r.URL.Path == "/permission" && r.Method == http.MethodGet:
		u.permissions = append(u.permissions, q.Get("directory"))
		_, _ = w.Write([]byte(`[]`))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/prompt_async"):
		u.prompts = append(u.prompts, q.Get("directory"))
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/abort"):
		u.aborts = append(u.aborts, q.Get("directory"))
		_, _ = w.Write([]byte(`true`))
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/message"):
		u.messages = append(u.messages, q.Get("directory"))
		_, _ = w.Write([]byte(`[]`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/session/") && !strings.Contains(strings.TrimPrefix(r.URL.Path, "/session/"), "/"):
		id := strings.TrimPrefix(r.URL.Path, "/session/")
		s, ok := u.sessions[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(s)
	default:
		http.Error(w, "unexpected endpoint "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}
}

func hasString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// newProjectServer builds the fake with three projects: global (/w), git (/w/repo), out (/outside). The out project's
// session is placed UNDER the root on purpose: dropping the project-worktree filter would admit it, although its
// project is outside every root.
func newProjectServer(t *testing.T) (*Server, *projectUpstream, string, string, string) {
	t.Helper()
	root := t.TempDir()
	outside := t.TempDir()
	gitDir := filepath.Join(root, "repo")
	inside := filepath.Join(root, "inside")
	for _, d := range []string{gitDir, inside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	u := &projectUpstream{
		projects: []opencode.Project{
			{ID: "global", Worktree: "/"},
			{ID: "git", Worktree: gitDir},
			{ID: "out", Worktree: outside},
		},
		sessions: map[string]opencode.Session{
			"ses_hello":  {ID: "ses_hello", Directory: root, ProjectID: "global"},
			"ses_shyntr": {ID: "ses_shyntr", Directory: gitDir, ProjectID: "git"},
			"ses_out":    {ID: "ses_out", Directory: inside, ProjectID: "out"},
		},
	}
	ts := httptest.NewServer(u)
	t.Cleanup(ts.Close)
	c, err := opencode.New(ts.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := security.NewRootAdmitting([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Client: c, Policy: p, ReadOnly: true}, u, root, gitDir, outside
}

func TestRootModeDiscoveryListsEveryProjectUnderTheRoots(t *testing.T) {
	s, u, root, gitDir, outside := newProjectServer(t)
	list, err := s.discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, v := range list {
		ids = append(ids, v.NativeID)
	}
	if got := strings.Join(ids, ","); got != "ses_hello,ses_shyntr" {
		t.Fatalf("discovered %s, want the two sessions of the root projects (not the out project)", got)
	}
	for _, v := range list {
		if v.NativeID == "ses_out" {
			t.Fatalf("a session of a project whose worktree is outside the roots was listed: %+v", v)
		}
	}
	// The global and git projects are listed explicitly with scope=project; the out project is never read.
	if !hasString(u.lists, root+"|project|1001") || !hasString(u.lists, gitDir+"|project|1001") {
		t.Fatalf("project-scoped list calls = %v", u.lists)
	}
	for _, l := range u.lists {
		if strings.HasPrefix(l, outside+"|") {
			t.Fatalf("a project outside the roots was listed: %v", u.lists)
		}
	}

	ctx := context.Background()
	// get_session on the non-default project: its own directory rides on the status and permission reads.
	v, e := s.call(ctx, "get_session", args{SessionID: "opencode:ses_shyntr"})
	if e != nil {
		t.Fatal(e)
	}
	if sc := v.(Session); sc.Directory != gitDir {
		t.Fatalf("session directory = %q, want %q", sc.Directory, gitDir)
	}
	if !hasString(u.statuses, gitDir) || !hasString(u.permissions, gitDir) {
		t.Fatalf("status/permission reads did not carry %q: %v / %v", gitDir, u.statuses, u.permissions)
	}

	// read_session_history on the non-default project carries its directory.
	if _, e := s.call(ctx, "read_session_history", args{SessionID: "opencode:ses_shyntr", Limit: 1}); e != nil {
		t.Fatal(e)
	}
	if !hasString(u.messages, gitDir) {
		t.Fatalf("history read did not carry %q: %v", gitDir, u.messages)
	}

	// send / abort / read through the same authorized client on the second project.
	_, c, e := s.authorized(ctx, "ses_shyntr")
	if e != nil {
		t.Fatal(e)
	}
	if e := c.Prompt(ctx, "ses_shyntr", "hello", "msg_r4disc"); e != nil {
		t.Fatal(e)
	}
	if e := c.Abort(ctx, "ses_shyntr"); e != nil {
		t.Fatal(e)
	}
	if _, e := c.History(ctx, "ses_shyntr"); e != nil {
		t.Fatal(e)
	}
	if !hasString(u.prompts, gitDir) || !hasString(u.aborts, gitDir) || !hasString(u.messages, gitDir) {
		t.Fatalf("send/abort/history did not carry %q: %v / %v / %v", gitDir, u.prompts, u.aborts, u.messages)
	}

	// The dashboard's own Source (Sessions/Detail/Timeline) uses the same discovery and authorized client; the second
	// project's row, detail and native window must carry its directory too.
	src := s.DashboardSource(nil)
	rows, err := src.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var rowIDs []string
	for _, r := range rows {
		rowIDs = append(rowIDs, r.ID)
	}
	if strings.Join(rowIDs, ",") != "ses_hello,ses_shyntr" {
		t.Fatalf("dashboard sessions = %v", rowIDs)
	}
	detail, err := src.SessionDetail(ctx, "opencode", "ses_shyntr")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Session.Root != gitDir {
		t.Fatalf("dashboard detail directory = %q, want %q", detail.Session.Root, gitDir)
	}
	if _, err := src.SessionTimeline(ctx, "opencode", "ses_shyntr", dashboard.TimelinePage{}); err != nil {
		t.Fatalf("dashboard timeline: %v", err)
	}
	if !hasString(u.messages, gitDir) {
		t.Fatalf("dashboard timeline did not read the second project with its directory: %v", u.messages)
	}
}

func TestRootModeDiscoveryRefusesMoreThanSixtyFourProjects(t *testing.T) {
	s, u, root, _, _ := newProjectServer(t)
	u.mu.Lock()
	u.projects = nil
	for i := 0; i < maxProjects+1; i++ {
		u.projects = append(u.projects, opencode.Project{ID: fmt.Sprintf("p%03d", i), Worktree: root})
	}
	u.mu.Unlock()
	list, err := s.discover(context.Background())
	if err == nil || envelope(err).Code != "INVALID_INPUT" || len(list) != 0 {
		t.Fatalf("65 projects must fail explicitly, got %d sessions and %v", len(list), err)
	}
}

func TestRootModeDiscoveryIsPartialWhenOneProjectFails(t *testing.T) {
	s, u, _, _, _ := newProjectServer(t)
	u.setFailProject("git")
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	list, err := s.discover(context.Background())
	if err != nil {
		t.Fatalf("one failing project must not fail the list: %v", err)
	}
	var ids []string
	for _, v := range list {
		ids = append(ids, v.NativeID)
	}
	if got := strings.Join(ids, ","); got != "ses_hello" {
		t.Fatalf("partial discovery = %s, want the healthy project's session", got)
	}
	if !strings.Contains(buf.String(), "project git skipped") {
		t.Fatalf("the skipped project's reason is not logged: %q", buf.String())
	}
}

// newProjectServerFrom builds a fake with the supplied projects/sessions and roots (R4-DISC review fixes).
func newProjectServerFrom(t *testing.T, projects []opencode.Project, sessions map[string]opencode.Session, roots []string) (*Server, *projectUpstream) {
	t.Helper()
	u := &projectUpstream{projects: projects, sessions: sessions}
	ts := httptest.NewServer(u)
	t.Cleanup(ts.Close)
	c, err := opencode.New(ts.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := security.NewRootAdmitting(roots)
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Client: c, Policy: p, ReadOnly: true}, u
}

// R4-DISC review #866 P1-1/#867 P1-1: the real upstream global project has worktree "/"; a session in a non-git
// directory under a root must still be discovered. The fixture in newProjectServer now carries the real shape.
func TestRootModeDiscoveryListsTheGlobalProjectAtSlash(t *testing.T) {
	s, u, root, _, _ := newProjectServer(t)
	if len(u.projects) == 0 || u.projects[0].ID != "global" || u.projects[0].Worktree != "/" {
		t.Fatalf("the fixture must model the upstream global worktree: %+v", u.projects)
	}
	list, err := s.discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, v := range list {
		ids = append(ids, v.NativeID)
	}
	if !hasString(ids, "ses_hello") {
		t.Fatalf("the global project's session is missing: %v", ids)
	}
	if !hasString(u.lists, root+"|project|1001") {
		t.Fatalf("no per-root scoped query for %q: %v", root, u.lists)
	}
}

// R4-DISC review #866 P2-2/#867 P2-1: a root below the git toplevel must list the sessions whose own directory is
// under the root, even though the project worktree is above it.
func TestRootModeDiscoveryListsARootBelowTheRepositoryToplevel(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	projects := []opencode.Project{{ID: "global", Worktree: "/"}, {ID: "git", Worktree: repo}}
	sessions := map[string]opencode.Session{
		"ses_sub":        {ID: "ses_sub", Directory: sub, ProjectID: "git"},
		"ses_repo_other": {ID: "ses_repo_other", Directory: repo, ProjectID: "git"},
	}
	s, u := newProjectServerFrom(t, projects, sessions, []string{sub})
	list, err := s.discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, v := range list {
		ids = append(ids, v.NativeID)
	}
	if !hasString(ids, "ses_sub") {
		t.Fatalf("the session under the subdirectory root is missing: %v", ids)
	}
	if hasString(ids, "ses_repo_other") {
		t.Fatalf("a session outside the subdirectory root was listed: %v", ids)
	}
	if !hasString(u.lists, sub+"|project|1001") {
		t.Fatalf("no per-root query for %q: %v", sub, u.lists)
	}
}

// R4-DISC review #866 P2-1/#867 P2-2: unrelated projects must not trip the 64-project cap; the in-scope set is capped.
func TestRootModeDiscoveryIgnoresUnrelatedProjectsBeforeTheCap(t *testing.T) {
	s, u, _, gitDir, _ := newProjectServer(t)
	outside := t.TempDir()
	u.mu.Lock()
	u.projects = nil
	for i := 0; i < 100; i++ {
		u.projects = append(u.projects, opencode.Project{ID: fmt.Sprintf("x%03d", i), Worktree: outside})
	}
	u.projects = append(u.projects, opencode.Project{ID: "git", Worktree: gitDir}, opencode.Project{ID: "global", Worktree: "/"})
	u.mu.Unlock()
	list, err := s.discover(context.Background())
	if err != nil {
		t.Fatalf("100 unrelated projects plus one in scope must succeed: %v", err)
	}
	var ids []string
	for _, v := range list {
		ids = append(ids, v.NativeID)
	}
	if !hasString(ids, "ses_shyntr") || !hasString(ids, "ses_hello") {
		t.Fatalf("in-scope sessions missing: %v", ids)
	}
}

// R4-DISC review #867 P3-4: a lexical prefix lookalike (/w2 next to root /w) and an unclean worktree are refused.
func TestRootModeDiscoveryRefusesPrefixLookalikes(t *testing.T) {
	root := t.TempDir()
	lookalike := root + "2"
	if err := os.MkdirAll(lookalike, 0o755); err != nil {
		t.Fatal(err)
	}
	projects := []opencode.Project{
		{ID: "global", Worktree: "/"},
		{ID: "lookalike", Worktree: lookalike},
		{ID: "unclean", Worktree: root + "/../x"},
	}
	sessions := map[string]opencode.Session{
		"ses_root":      {ID: "ses_root", Directory: root, ProjectID: "global"},
		"ses_lookalike": {ID: "ses_lookalike", Directory: root, ProjectID: "lookalike"},
		"ses_unclean":   {ID: "ses_unclean", Directory: root, ProjectID: "unclean"},
	}
	s, u := newProjectServerFrom(t, projects, sessions, []string{root})
	list, err := s.discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, v := range list {
		ids = append(ids, v.NativeID)
	}
	if !hasString(ids, "ses_root") || hasString(ids, "ses_lookalike") || hasString(ids, "ses_unclean") {
		t.Fatalf("prefix lookalike handling: %v", ids)
	}
	for _, l := range u.lists {
		if strings.HasPrefix(l, lookalike+"|") || strings.HasPrefix(l, root+"/../x|") {
			t.Fatalf("a lookalike worktree was queried: %v", u.lists)
		}
	}
}

// R4-DISC review #866 P3-1: the 404 fallback asks for maxDiscovered+1 and logs the old-server notice once.
func TestRootModeDiscoveryFallsBackOnceToTheCurrentProject(t *testing.T) {
	s, u, _, _, _ := newProjectServer(t)
	u.mu.Lock()
	u.noProjects = true
	u.mu.Unlock()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	for i := 0; i < 2; i++ {
		list, err := s.discover(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, v := range list {
			ids = append(ids, v.NativeID)
		}
		if !hasString(ids, "ses_hello") {
			t.Fatalf("fallback run %d lost the current project: %v", i, ids)
		}
	}
	if n := strings.Count(buf.String(), "no /project endpoint"); n != 1 {
		t.Fatalf("the 404 notice was logged %d times, want once: %q", n, buf.String())
	}
	if !hasString(u.lists, "||1001") {
		t.Fatalf("the fallback did not send limit 1001: %v", u.lists)
	}
}
