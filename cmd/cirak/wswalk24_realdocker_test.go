//go:build linux

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// WALK-24 (task #2163): the whole way of rc.24 in one real-Docker case, in the manner of WALK-23, on a world as rc.23 made it: a project whose first workspace has the old shape (layout 1,
// one agent, running) and whose second workspace has the new one (layout 2, two agents, stopped). The new Bridge meets them:
//
//  1. a message to the stopped workspace is answered at once and runs;
//  2. another agent asked of the running layout 1 workspace is told in words;
//  3. Stop and Start of the running one through the console's workspaces socket;
//  4. Stop anyway with something left in it (a person's exec) after the plain Stop said busy;
//  5. the memory refusal with its numbers, then Stop makes room;
//  6. the catalog names both workspaces and their agents;
//  7. a work run with the new permission mode;
//  8. the removal, with its export, of the layout 1 workspace that holds an uncommitted change.
//
// Every step reports its own failures (t.Errorf) so that one run names every place where the parts do not fit. It runs only in GitHub Actions (REAL-DOCKER).
func TestRealDockerWalk24TheWholeWayOfRc24(t *testing.T) {
	r := newRealRigApps(t, "apps-rc23")
	ctx := context.Background()
	art := filepath.Join(filepath.Dir(r.state), "artifacts")
	if err := os.Mkdir(art, 0o700); err != nil {
		t.Fatal(err)
	}
	r.artifacts = art
	r.rebuild(r.apps) // the provider with delete on, as the removal cases make it
	cloneRoot := filepath.Join(realDir(t), "clones")
	project := filepath.Join(cloneRoot, "api")
	if err := os.MkdirAll(filepath.Join(project, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	gitHere(t, project, "init", "-q", "-b", "main")
	for p, s := range map[string]string{"README.md": "the api project\n", "src/main.go": "package main\n"} {
		if err := os.WriteFile(filepath.Join(project, p), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitHere(t, project, "add", "-A")
	gitHere(t, project, "commit", "-q", "-m", "init")
	githome := filepath.Join(realDir(t), "githome")
	if err := os.Mkdir(githome, 0o700); err != nil {
		t.Fatal(err)
	}
	pcfg := &projects.Config{RemoteAllow: []string{"acme"}, CloneRoot: cloneRoot, RegistryDir: githome, DefaultHarnesses: []string{projects.HarnessClaude}, MaxProjects: 4, CloneMaxBytes: 1 << 30, OnboardPerHour: 10}
	preg, err := projects.Open(pcfg, map[string]bool{projects.HarnessClaude: true}, true)
	if err != nil {
		t.Fatalf("the project registry: %v", err)
	}
	t.Cleanup(preg.Close)
	if _, err := preg.Add("api", "acme/api", []string{projects.HarnessClaude}, false); err != nil {
		t.Fatal(err)
	}
	if err := preg.SetState("api", projects.StateRegistered, projects.StateCloned); err != nil {
		t.Fatal(err)
	}
	if err := preg.SetLimits("api", projects.Limits{MaxWorkspaces: 2}); err != nil {
		t.Fatalf("the number of workspaces: %v", err)
	}
	pw := &projectsWiring{cfg: pcfg, reg: preg}
	var lister mcp.ProjectOpenLister // the catalog's own source of projects, workspaces and agents (the one list_catalog calls), of the last Bridge made
	wire := func(rc22 bool) func(*lifecycleWiring, *workspaceRuntime, *claudewire.Harness, *security.Policy) {
		return func(lc *lifecycleWiring, rt *workspaceRuntime, harness *claudewire.Harness, policy *security.Policy) {
			rt.defaultTemplate = "go-worker"
			rt.templates = r.templates
			rt.hostMemoryMiB = 8192
			wireProjectBindings(lc, rt, pw, harness, policy)
			lister = lc.catalog.Projects
			if rc22 {
				rt.Ensurer().seeder.layout2 = false // the seeder of a workspace with the old shape: no sharing, /work is the repository
			}
		}
	}
	try := func(c *sdk.ClientSession, tool string, args map[string]any) (map[string]any, string) {
		t.Helper()
		cctx, cancel := context.WithTimeout(ctx, 120*time.Second)
		defer cancel()
		res, err := c.CallTool(cctx, &sdk.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			return nil, err.Error()
		}
		if res.IsError {
			var txt []string
			for _, ct := range res.Content {
				if tc, ok := ct.(*sdk.TextContent); ok {
					txt = append(txt, tc.Text)
				}
			}
			return nil, strings.Join(txt, " ")
		}
		var m map[string]any
		b, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(b, &m)
		return m, ""
	}
	// a message to a session: how long the call took, and the final state of its execution with everything it says
	send := func(c *sdk.ClientSession, sid, key, prompt string) (answered time.Duration, first, final, all string) {
		t.Helper()
		began := time.Now()
		m, said := try(c, "send_prompt", map[string]any{"session_id": sid, "prompt": prompt, "idempotency_key": key})
		answered = time.Since(began)
		if said != "" {
			return answered, "refused", "refused", said
		}
		first, _ = m["state"].(string)
		done := rawait(t, c, m["execution_id"].(string))
		b, _ := json.Marshal(done)
		final, _ = done["state"].(string)
		return answered, first, final, string(b)
	}
	docState := func(id workspace.ID) string {
		return strings.TrimSpace(dockerQuiet("inspect", "-f", "{{.State.Status}}", docker.ContainerName(id)))
	}
	hasWord := func(s string, words ...string) bool {
		for _, w := range words {
			if !strings.Contains(s, w) {
				return false
			}
		}
		return true
	}

	// ---- the world as rc.23 made it
	// the first workspace, with the old shape (layout 1), one session and a change nobody committed
	cs1 := rehearsalBridgeWith(t, r, wire(true))
	idMain := workspaceIDFor(realBridge, project)
	dirMain := filepath.Join(r.state, string(idMain))
	c1 := rcall(t, cs1, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": "walk24-main-create"})
	sidMain, _ := c1["session_id"].(string)
	if !strings.HasPrefix(sidMain, "claudecode:") {
		t.Fatalf("the first workspace: create_session = %v", c1)
	}
	if _, err := os.Stat(filepath.Join(dirMain, "layout")); err == nil {
		t.Fatal("the first workspace has a layout file: it is not layout 1")
	}
	if _, _, fin, said := send(cs1, sidMain, "walk24-main-run1", "read src/main.go"); fin != "completed" {
		t.Fatalf("the first run of the old workspace ended %q: %s", fin, said)
	}
	if err := os.WriteFile(filepath.Join(dirMain, "work", "UNCOMMITTED.txt"), []byte("not committed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// the second workspace, with the new shape: two agents, each with a session
	cs2 := rehearsalBridgeWith(t, r, wire(false))
	idB := namedWorkspaceIDForGen(realBridge, project, "b", 1)
	dirB := filepath.Join(r.state, string(idB))
	var sidB []string
	for i := 0; i < 2; i++ {
		c := rcall(t, cs2, "create_session", map[string]any{"harness": "claudecode", "project": "api", "workspace": "b", "idempotency_key": fmt.Sprintf("walk24-b-create-%d", i)})
		s, _ := c["session_id"].(string)
		if !strings.HasPrefix(s, "claudecode:") {
			t.Fatalf("the second workspace: create_session %d = %v", i, c)
		}
		sidB = append(sidB, s)
		if _, _, fin, said := send(cs2, s, fmt.Sprintf("walk24-b-run-%d", i), "read src/main.go"); fin != "completed" {
			t.Fatalf("the first run of agent %d of workspace b ended %q: %s", i, fin, said)
		}
	}
	if err := r.p.Stop(ctx, idB); err != nil { // the second one is the stopped one; the first (layout 1) keeps running
		t.Fatalf("Stop of workspace b: %v", err)
	}
	t.Logf("WALK-24 world: main %s (layout 1) %s; b %s (layout 2, 2 agents) %s", idMain, docState(idMain), idB, docState(idB))

	// ---- the new Bridge: the spawner as main installs it, with the lifecycle manager
	aud := &lifeAudit{}
	rt := r.withLife(t, aud)
	cs := rehearsalBridgeWith(t, r, wire(false))
	sock := &workspacesService{actor: rt.Actions(), audit: func(workspacesAudit) {}, userGate: func() (string, string) { return "", "" }}
	console := func(id workspace.ID, verb string) (int, string, string) { // the console's POST through the socket's own handler: status, closed reason, body
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/workspaces/"+string(id)+"/"+verb, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Cirak-Operator", "nevzatcirak")
		w := httptest.NewRecorder()
		sock.ServeHTTP(w, req)
		var ans struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &ans)
		return w.Code, ans.Reason, w.Body.String()
	}

	// 1. a message to the stopped workspace is answered at once and runs
	answered, first, final, said := send(cs, sidB[0], "walk24-1", "read src/main.go")
	t.Logf("WALK-24 step 1 (message to the stopped workspace b): answered in %s, first state %q, final %q", answered, first, final)
	if final != "completed" || (first != "submitting" && first != "running") || answered > 20*time.Second {
		t.Errorf("step 1: a message to the stopped workspace: answered in %s with %q, ended %q: %s", answered, first, final, said)
	}
	if docState(idB) != "running" {
		t.Errorf("step 1: workspace b is %q after the message", docState(idB))
	}

	// 2. another agent asked of the running layout 1 workspace is told in words
	_, said2 := try(cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "agent": "second", "idempotency_key": "walk24-2"})
	t.Logf("WALK-24 step 2 (another agent in the layout 1 workspace): %q", said2)
	if !hasWord(said2, "workspace_agent_layout", "made before") {
		t.Errorf("step 2: another agent in the layout 1 workspace: %q, want the plain sentence of workspace_agent_layout", said2)
	}

	// 3. Stop and Start of the running layout 1 workspace through the console's socket
	if code, reason, body := console(idMain, "stop"); code != http.StatusOK {
		t.Errorf("step 3: Stop through the console's socket: %d %s %s", code, reason, body)
	}
	if st := docState(idMain); st != "exited" {
		t.Errorf("step 3: after Stop the container of main is %q", st)
	}
	if code, reason, body := console(idMain, "start"); code != http.StatusOK {
		t.Errorf("step 3: Start through the console's socket: %d %s %s", code, reason, body)
	}
	if st := docState(idMain); st != "running" {
		t.Errorf("step 3: after Start the container of main is %q", st)
	}
	if b, err := os.ReadFile(filepath.Join(dirMain, "work", "UNCOMMITTED.txt")); err != nil || string(b) != "not committed\n" {
		t.Errorf("step 3: the uncommitted change after a stop and a start: %q %v", b, err)
	}

	// 4. a person's exec is in the workspace: Stop says busy in words, Stop anyway stops it
	nameMain := docker.ContainerName(idMain)
	dockerCLI(t, "", "exec", "-d", nameMain, "sh", "-c", "sleep 600")
	code, reason, body := console(idMain, "stop")
	t.Logf("WALK-24 step 4 (Stop with something attached): %d %q", code, reason)
	if code == http.StatusOK || reason != "workspace_busy" {
		t.Errorf("step 4: the plain Stop of a workspace with a left process: %d %q %s, want workspace_busy", code, reason, body)
	}
	if docState(idMain) != "running" {
		t.Errorf("step 4: the refused Stop stopped it anyway: %q", docState(idMain))
	}
	if code, reason, body := console(idMain, "stop-anyway"); code != http.StatusOK {
		t.Errorf("step 4: Stop anyway: %d %q %s", code, reason, body)
	}
	if st := docState(idMain); st != "exited" {
		t.Errorf("step 4: after Stop anyway the container of main is %q", st)
	}

	// 5. the memory refusal with its numbers, then Stop makes room (workspace.host_memory_mib 768: one workspace of 512 MiB runs, two do not)
	r.hostMemoryMiB = 768
	r.rebuild(r.apps)
	aud5 := &lifeAudit{}
	rt5 := r.withLife(t, aud5)
	cs5 := rehearsalBridgeWith(t, r, wire(false))
	sock.actor = rt5.Actions()
	_, _, final5, said5 := send(cs5, sidMain, "walk24-5a", "read src/main.go") // main is stopped, b runs: starting main would make 1024 of 768
	t.Logf("WALK-24 step 5 (memory): %s", said5)
	if final5 == "completed" || !hasWord(said5, "workspace_host_full") {
		t.Errorf("step 5: a start over the host memory bound: ended %q: %s, want workspace_host_full", final5, said5)
	}
	hasNumbers := strings.Contains(said5, "512") && strings.Contains(said5, "768")
	if !hasNumbers {
		t.Errorf("step 5: the refusal does not say its numbers (512 MiB asked, 768 MiB bound): %s", said5)
	}
	if code, reason, body := console(idMain, "start"); code == http.StatusOK || reason != "workspace_host_full" {
		t.Errorf("step 5: Start of main from the console while b runs: %d %q %s, want workspace_host_full", code, reason, body)
	}
	if code, reason, body := console(idB, "stop"); code != http.StatusOK {
		t.Errorf("step 5: Stop of b to make room: %d %q %s", code, reason, body)
	}
	if _, _, fin, s := send(cs5, sidMain, "walk24-5b", "read src/main.go"); fin != "completed" {
		t.Errorf("step 5: after Stop made room the message to main ended %q: %s", fin, s)
	}

	// 6. the catalog names both workspaces and their agents. The tool list_catalog asks the OpenCode upstream first, which this rig does not have (it answers UPSTREAM_FAILURE as a whole): that
	// is logged as a place where the parts do not fit (a Bridge without OpenCode gives Chat no catalog of its Claude projects) and the catalog's own source is read instead.
	if _, saidC := try(cs5, "list_catalog", map[string]any{}); saidC != "" {
		t.Logf("WALK-24 step 6 (GAP, rig): list_catalog with no OpenCode upstream answers %q", saidC)
	}
	var wsNames, agentNames []string
	for _, p := range lister.ChatProjects(ctx) {
		if p.Name != "api" {
			continue
		}
		for _, w := range p.Workspaces {
			wsNames = append(wsNames, w.Name)
			for _, a := range w.Agents {
				agentNames = append(agentNames, w.Name+"/"+a.Name)
			}
		}
	}
	t.Logf("WALK-24 step 6 (catalog source): workspaces %v, agents %v", wsNames, agentNames)
	sort.Strings(wsNames)
	sort.Strings(agentNames)
	if strings.Join(wsNames, ",") != "b,main" || strings.Join(agentNames, ",") != "b/main,b/nightingale,main/main" {
		t.Errorf("step 6: the catalog names workspaces %v and agents %v, want main and b with main/main, b/main and b/nightingale", wsNames, agentNames)
	}

	// 7. a work run with the new mode
	_, _, fin7, s7 := send(cs5, sidMain, "walk24-7a", "which mode")
	if fin7 != "completed" || !strings.Contains(s7, "completed") {
		t.Errorf("step 7: the run asking its mode ended %q: %s", fin7, s7)
	}
	modeLine := ""
	if b, err := os.ReadFile(filepath.Join(dirMain, "claude", "projects", "-work", strings.TrimPrefix(sidMain, "claudecode:")+".jsonl")); err == nil {
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if strings.Contains(l, "mode=") {
				modeLine = l
			}
		}
	}
	if !strings.Contains(modeLine, "mode=bypassPermissions") {
		t.Errorf("step 7: the work run's mode: %q, want mode=bypassPermissions", modeLine)
	}
	if _, _, fin, s := send(cs5, sidMain, "walk24-7b", "write a file and run a command"); fin != "completed" {
		t.Errorf("step 7: the work run that writes and runs ended %q: %s", fin, s)
	} else if b, err := os.ReadFile(filepath.Join(dirMain, "work", "made.txt")); err != nil || string(b) != "written by the run\n" {
		t.Errorf("step 7: made.txt: %q %v", b, err)
	}

	// 8. the removal of the layout 1 workspace with its export; the uncommitted change must be in it
	if err := r.p.Stop(ctx, idMain); err != nil {
		t.Fatalf("step 8: Stop of main: %v", err)
	}
	audR := &lineLog{}
	sess := &sessionsDone{}
	mgr := wslife.New(wslife.Deps{Config: wslife.Config{ArtifactMaxBytes: 1 << 30}, Controls: r.p, Records: workspace.NewRegistry(r.store), Evidence: quietEvidence{}, Humans: r.p,
		Sessions: sess, Source: r.p.ExportSource(1 << 30), Audit: audR, Deleter: r.p, Manual: true, Kind: "docker", ArtifactDir: art, Now: time.Now, Health: func(context.Context, workspace.ID) error { return nil }})
	if err := mgr.Remove(ctx, idMain); err != nil {
		t.Errorf("step 8: Remove: %v (audit %v)", err, audR.lines)
	} else {
		stamps, err := os.ReadDir(filepath.Join(art, string(idMain)))
		if err != nil || len(stamps) != 1 {
			t.Errorf("step 8: the export directory: %v %v", stamps, err)
		} else {
			exp := filepath.Join(art, string(idMain), stamps[0].Name())
			var man struct {
				Files []struct{ Name string } `json:"files"`
			}
			mb, rerr := os.ReadFile(filepath.Join(exp, "manifest.json"))
			if rerr != nil || json.Unmarshal(mb, &man) != nil {
				t.Errorf("step 8: the manifest: %v", rerr)
			}
			var names []string
			for _, f := range man.Files {
				names = append(names, f.Name)
			}
			t.Logf("WALK-24 step 8 (export of a layout 1 workspace): files %v", names)
			untracked := ""
			for _, n := range names {
				if strings.HasSuffix(n, "untracked.tar") {
					untracked = n
				}
			}
			if untracked == "" || !tarEntries(t, filepath.Join(exp, untracked))["UNCOMMITTED.txt"] {
				t.Errorf("step 8: the uncommitted file is not in the export (files %v)", names)
			}
		}
		if _, err := os.Stat(dirMain); err == nil {
			t.Error("step 8: the removed workspace's state directory is still there")
		}
		if names := strings.Fields(dockerQuiet("ps", "-a", "--filter", "name=^"+nameMain, "--format", "{{.Names}}")); len(names) != 0 {
			t.Errorf("step 8: containers of the removed workspace: %v", names)
		}
	}
	// workspace b is untouched by the removal of main
	if _, err := os.Stat(filepath.Join(dirB, "work", "nightingale")); err != nil {
		t.Errorf("step 8: workspace b lost its agent nightingale: %v", err)
	}
}
