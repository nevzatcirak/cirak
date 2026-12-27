//go:build linux

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// START-23 (task #2099): WALK-23 started the re-made workspace with the provider's Start; the maintainer will not. After the upgrade a workspace that rc.22 made is either STOPPED or still
// RUNNING when the new Bridge starts, and the first thing that reaches it is a message to its existing session (send_prompt) or a create_session for its project. Four projects, four ways in:
//
//	A  stopped,  send_prompt to its session   B  running, send_prompt to its session
//	C  stopped,  create_session for the project   D  running, create_session for the project
//
// A stopped one is expected to be started and re-made by the message itself and to go on (the session, the uncommitted change); a running one is not touched, and what the person is told is the
// closed word and its sentence (workspace_work_old, with the way out), never "the wrapper failed validation".
func TestRealDockerAWorkspaceOfAnOlderReleaseMeetsTheNewBridgeStoppedAndRunning(t *testing.T) {
	r := newRealRigApps(t, "apps-rc22")
	oldApps := r.apps
	ctx := context.Background()
	cloneRoot := filepath.Join(realDir(t), "clones")
	githome := filepath.Join(realDir(t), "githome")
	if err := os.Mkdir(githome, 0o700); err != nil {
		t.Fatal(err)
	}
	names := []string{"wa", "wb", "wc", "wd"}
	paths := map[string]string{}
	for _, n := range names {
		p := filepath.Join(cloneRoot, n)
		if err := os.MkdirAll(filepath.Join(p, "src"), 0o700); err != nil {
			t.Fatal(err)
		}
		gitHere(t, p, "init", "-q", "-b", "main")
		if err := os.WriteFile(filepath.Join(p, "README.md"), []byte("the "+n+" project\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "src", "main.go"), []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitHere(t, p, "add", "-A")
		gitHere(t, p, "commit", "-q", "-m", "init")
		paths[n] = p
	}
	pcfg := &projects.Config{RemoteAllow: []string{"acme"}, CloneRoot: cloneRoot, RegistryDir: githome, DefaultHarnesses: []string{projects.HarnessClaude}, MaxProjects: 4, CloneMaxBytes: 1 << 30, OnboardPerHour: 10}
	preg, err := projects.Open(pcfg, map[string]bool{projects.HarnessClaude: true}, true)
	if err != nil {
		t.Fatalf("the project registry: %v", err)
	}
	t.Cleanup(preg.Close)
	for _, n := range names {
		if _, err := preg.Add(n, "acme/"+n, []string{projects.HarnessClaude}, false); err != nil {
			t.Fatalf("Add %s: %v", n, err)
		}
		if err := preg.SetState(n, projects.StateRegistered, projects.StateCloned); err != nil {
			t.Fatalf("SetState %s: %v", n, err)
		}
	}
	pw := &projectsWiring{cfg: pcfg, reg: preg}
	wire := func(rc22 bool) func(*lifecycleWiring, *workspaceRuntime, *claudewire.Harness, *security.Policy) {
		return func(lc *lifecycleWiring, rt *workspaceRuntime, harness *claudewire.Harness, policy *security.Policy) {
			rt.defaultTemplate = "go-worker"
			rt.templates = r.templates
			rt.hostMemoryMiB = 8192
			wireProjectBindings(lc, rt, pw, harness, policy)
			if rc22 {
				rt.Ensurer().seeder.layout2 = false // the seeder of rc.22: no sharing, /work is the repository
			}
		}
	}
	// a call that may be refused: the plain words of the refusal, not a failure of the test
	try := func(c *sdk.ClientSession, tool string, args map[string]any) (map[string]any, string) {
		t.Helper()
		cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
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
	seenRe := regexp.MustCompile(`seen (\d+) earlier turn`)
	lastSeen := func(transcript string) int {
		t.Helper()
		b, err := os.ReadFile(transcript)
		if err != nil {
			t.Errorf("the transcript %s: %v", transcript, err)
			return -1
		}
		ls := strings.Split(strings.TrimSpace(string(b)), "\n")
		m := seenRe.FindStringSubmatch(ls[len(ls)-1])
		if m == nil {
			t.Errorf("the last line of %s says no number of turns: %s", transcript, ls[len(ls)-1])
			return -1
		}
		n, _ := strconv.Atoi(m[1])
		return n
	}
	// a message to a session: the final state of its execution and the whole of what it says
	send := func(c *sdk.ClientSession, sid, key string) (state string, all string) {
		t.Helper()
		m, said := try(c, "send_prompt", map[string]any{"session_id": sid, "prompt": "read src/main.go", "idempotency_key": key})
		if said != "" {
			return "refused", said
		}
		done := rawait(t, c, m["execution_id"].(string))
		b, _ := json.Marshal(done)
		s, _ := done["state"].(string)
		return s, string(b)
	}
	memOf := func(name string) string {
		return strings.TrimSpace(dockerCLI(t, "", "inspect", "-f", "{{.HostConfig.Memory}}", name))
	}

	// ---- the rc.22 workspaces: one per way in, each with a session, a run and an uncommitted change
	cs := rehearsalBridgeWith(t, r, wire(true))
	type ws struct {
		name, key string
		id        workspace.ID
		sid       string
		dir       string
		stopped   bool
	}
	all := map[string]*ws{}
	for i, n := range names {
		w := &ws{name: n, key: fmt.Sprintf("start23-%d", i), id: workspaceIDFor(realBridge, paths[n]), stopped: n == "wa" || n == "wc"}
		w.dir = filepath.Join(r.state, string(w.id))
		c := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "project": n, "idempotency_key": w.key + "-create"})
		w.sid, _ = c["session_id"].(string)
		if !strings.HasPrefix(w.sid, "claudecode:") {
			t.Fatalf("create_session %s = %v", n, c)
		}
		if _, err := os.Stat(filepath.Join(w.dir, "layout")); err == nil {
			t.Fatalf("%s: the rc.22 style workspace has a layout file", n)
		}
		if st, said := send(cs, w.sid, w.key+"-run1"); st != "completed" {
			t.Fatalf("%s: the first run ended %q: %s", n, st, said)
		}
		if err := os.WriteFile(filepath.Join(w.dir, "work", "UNCOMMITTED.txt"), []byte("not committed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		all[n] = w
	}
	for _, n := range names {
		w := all[n]
		if w.stopped {
			if err := r.p.Stop(ctx, w.id); err != nil {
				t.Fatalf("Stop %s: %v", n, err)
			}
		}
		// what rc.22 left: the swap value (2 x memory, as a daemon that accounts swap stores a create without one) and a record with no limits; a running container is updated in place
		cname := docker.ContainerName(w.id)
		if strings.TrimSpace(dockerCLI(t, "", "info", "--format", "{{.SwapLimit}}")) == "true" {
			var memN int64
			if _, err := fmt.Sscan(memOf(cname), &memN); err != nil || memN <= 0 {
				t.Fatalf("the memory of %s: %v", cname, err)
			}
			dockerCLI(t, "", "update", "--memory", fmt.Sprint(memN), "--memory-swap", fmt.Sprint(2*memN), cname)
			t.Logf("%s: the rc.22 swap value was set (%d)", n, 2*memN)
		} else {
			t.Logf("%s: the daemon accounts no swap: no rc.22 swap value to leave", n)
		}
		r.store.mu.Lock()
		rec := r.store.recs[w.id]
		rec.Limits = workspace.Limits{}
		r.store.recs[w.id] = rec
		r.store.mu.Unlock()
		t.Logf("%s: before the new Bridge: %s", n, strings.TrimSpace(dockerQuiet("inspect", "-f", "{{.State.Status}} {{range .Mounts}}{{if eq .Destination \"/opt/cirak\"}}{{.Source}}{{end}}{{end}}", cname)))
	}
	// the new Bridge: a second parts directory, the same tree; the provider and the Bridge made again over it. Nothing is started by hand.
	newApps := filepath.Join(filepath.Dir(oldApps), "apps-rc23")
	copyTree(t, oldApps, newApps)
	r.rebuild(newApps)
	// the Bridge's spawner as main installs it: the router over the provider with the lifecycle manager (a message to a stopped workspace starts it) and its audit
	aud := &lifeAudit{}
	r.withLife(t, aud)
	cs2 := rehearsalBridgeWith(t, r, wire(false))
	mounts := func(w *ws) string {
		return dockerQuiet("inspect", "-f", `{{.State.Status}} {{range .Mounts}}{{if eq .Destination "/opt/cirak"}}{{.Source}}{{end}}{{end}}`, docker.ContainerName(w.id))
	}
	reMade := func(w *ws) bool { return strings.HasSuffix(strings.Fields(mounts(w) + " x")[1], "apps-rc23") }

	// ---- A: stopped, send_prompt to its session
	a := all["wa"]
	// START-23-2: the message to a stopped workspace is answered at once with its execution; the start of the workspace goes on in the background (it is not part of the MCP call)
	began := time.Now()
	am, asaid := try(cs2, "send_prompt", map[string]any{"session_id": a.sid, "prompt": "read src/main.go", "idempotency_key": a.key + "-A"})
	if asaid != "" {
		t.Fatalf("A: send_prompt to the session of a stopped workspace was refused at once: %s", asaid)
	}
	answered := time.Since(began)
	first, _ := am["state"].(string)
	t.Logf("A (stopped, send_prompt): answered in %s with state %q", answered, first)
	if first != "submitting" && first != "running" {
		t.Errorf("A: the answer says state %q, want the execution at once (submitting while the workspace starts)", first)
	}
	if answered > 20*time.Second {
		t.Errorf("A: the message took %s to be answered: the start of the workspace is in the call", answered)
	}
	adone := rawait(t, cs2, am["execution_id"].(string))
	ab, _ := json.Marshal(adone)
	st, _ := adone["state"].(string)
	said := string(ab)
	t.Logf("A (stopped, send_prompt): %s: %s", st, said)
	t.Logf("the manager's audit so far: %v", aud.all())
	if st != "completed" {
		t.Errorf("A: a message to the session of a stopped workspace of rc.22 ended %q: %s (want it started and re-made by the message, and the session to go on)", st, said)
	} else {
		if !reMade(a) {
			t.Errorf("A: the workspace was not re-made over the new parts: %s", mounts(a))
		}
		if n := lastSeen(filepath.Join(a.dir, "claude", "projects", "-work", strings.TrimPrefix(a.sid, "claudecode:")+".jsonl")); n != 2 {
			t.Errorf("A: the run saw %d turns, want 2 (the session goes on)", n)
		}
	}

	// ---- B: running, send_prompt to its session: not touched; the person is told why and how to go on
	b := all["wb"]
	st, said = send(cs2, b.sid, b.key+"-B")
	t.Logf("B (running, send_prompt): %s: %s", st, said)
	if st == "completed" {
		t.Errorf("B: a run started in a container of another release: %s", said)
	}
	if !strings.Contains(said, "workspace_work_old") || !strings.Contains(said, "another release") {
		t.Errorf("B: the refusal is not the closed word with its sentence: %s", said)
	}
	if reMade(b) {
		t.Errorf("B: a running workspace was re-made behind the person's back: %s", mounts(b))
	}
	// the way out the sentence gives: stop it and start it again; then the message goes through
	if err := r.p.Stop(ctx, b.id); err != nil {
		t.Fatalf("B: Stop: %v", err)
	}
	st, said = send(cs2, b.sid, b.key+"-B2")
	t.Logf("B after a stop (send_prompt): %s: %s", st, said)
	t.Logf("the manager's audit so far: %v", aud.all())
	if st != "completed" {
		t.Errorf("B: after the stop the message ended %q: %s", st, said)
	} else if !reMade(b) {
		t.Errorf("B: after the stop the workspace was not re-made: %s", mounts(b))
	}

	// ---- C: stopped, create_session for the project
	c := all["wc"]
	m, said := try(cs2, "create_session", map[string]any{"harness": "claudecode", "project": "wc", "idempotency_key": c.key + "-C"})
	t.Logf("C (stopped, create_session): %v %q", m["workspace"], said)
	if said != "" {
		t.Errorf("C: create_session for the project of a stopped workspace of rc.22 was refused: %s", said)
	} else {
		if !reMade(c) {
			t.Errorf("C: the workspace was not re-made over the new parts: %s", mounts(c))
		}
		nsid, _ := m["session_id"].(string)
		if st, s := send(cs2, nsid, c.key+"-C1"); st != "completed" {
			t.Errorf("C: the new session's first run ended %q: %s", st, s)
		}
		if st, s := send(cs2, c.sid, c.key+"-C2"); st != "completed" {
			t.Errorf("C: the old session's run ended %q: %s", st, s)
		}
	}

	// the starts of A, B (after the stop) and C went through the manager: counted and audited, one attempt line each
	starts := 0
	for _, l := range aud.all() {
		if strings.HasPrefix(l, "attempt:start:autostart") {
			starts++
		}
	}
	if starts != 3 {
		t.Errorf("the manager audited %d autostarts of A, B and C, want 3: %v", starts, aud.all())
	}

	// ---- D: running, create_session for the project: not touched; the closed word and its sentence
	d := all["wd"]
	m, said = try(cs2, "create_session", map[string]any{"harness": "claudecode", "project": "wd", "idempotency_key": d.key + "-D"})
	t.Logf("D (running, create_session): %v %q", m["workspace"], said)
	t.Logf("the manager's audit so far: %v", aud.all())
	if said == "" {
		t.Errorf("D: create_session started a session in a container of another release: %v", m)
	} else if !strings.Contains(said, "workspace_work_old") || !strings.Contains(said, "another release") {
		t.Errorf("D: the refusal is not the closed word with its sentence: %s", said)
	}
	if reMade(d) {
		t.Errorf("D: a running workspace was re-made behind the person's back: %s", mounts(d))
	}

	// the files of every workspace are as the person left them
	for _, n := range names {
		w := all[n]
		if bb, err := os.ReadFile(filepath.Join(w.dir, "work", "UNCOMMITTED.txt")); err != nil || string(bb) != "not committed\n" {
			t.Errorf("%s: the uncommitted change: %q %v", n, bb, err)
		}
	}
}
