package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Task #1842, item 3: the rehearsal. Each of the live blockers of container sessions passed its own tests, because every slice tested its own half against a kind fake: the runner's
// check was tested without the MCP server, the MCP server without the runner's workspace translation. This test puts the halves together, over the MCP client: create_session on a
// templated root, list_sessions, get_session, send_prompt and its result, a second prompt that sees the first turn, a restart of the Bridge, a third prompt, an interrupt.
//
// What is real here: the MCP server and its tools, the Claude harness in the single-user mode with its workspace discovery and root admission, the Policy, the lifecycle configuration,
// the runtime (ensurer, Docker provider, wrapper in the fake's exec) assembled by the same functions main calls. What is not (and where it is covered): the daemon is dockerfake, the
// container's `claude` is this test binary (rehearsalClaude, which writes its transcript and its stream the way the real one does), and the real binaries cirak-ws-run and cirak-ws-agent, a
// container's own main process is the provider's `cirak-ws-run idle` (#1840: the rig's fake daemon ends a container whose body names no command, so nothing here keeps it up but that body), the bubblewrap probe (#1841) and the mapped uid of new files are the live check's (docs/runbooks/ADR-038-W7-live-check.md); the `serve` function
// itself is main(), which a test cannot call.

// rehearsalClaude is the container's claude of the rehearsal. -p --session-id U (the bootstrap of create) or -p --resume <container transcript> (a prompt), the prompt on stdin. It
// appends a user record and an assistant record to the transcript under CLAUDE_CONFIG_DIR, in the cwd the container sees, and answers the stream the Bridge decodes. A prompt
// "hang" waits to be interrupted. The answer names how many earlier user turns the transcript held, which is how the test sees that a second prompt continues the first.
func rehearsalClaude() int {
	in, _ := io.ReadAll(os.Stdin)
	prompt := strings.TrimSpace(string(in))
	cfg := os.Getenv("CLAUDE_CONFIG_DIR")
	cwd, _ := os.Getwd()
	work := filepath.Join(filepath.Dir(cfg), "work")
	ccwd := "/work" + strings.TrimPrefix(cwd, work)
	uuid, host := "", ""
	mode, tools := "dontAsk", []string{} // what the run's argv asks for is what the init event reports, as the real CLI does
	for i, a := range os.Args {
		switch {
		case a == "--permission-mode" && i+1 < len(os.Args):
			mode = os.Args[i+1]
		case a == "--tools" && i+1 < len(os.Args) && os.Args[i+1] != "":
			tools = strings.Split(os.Args[i+1], ",")
		}
	}
	for i, a := range os.Args {
		switch {
		case a == "--session-id" && i+1 < len(os.Args):
			uuid = os.Args[i+1]
			host = filepath.Join(cfg, "projects", e2eEncode(ccwd), uuid+".jsonl")
		case a == "--resume" && i+1 < len(os.Args) && strings.HasPrefix(os.Args[i+1], claudecode.ContainerClaude+"/projects/"):
			host = cfg + strings.TrimPrefix(os.Args[i+1], claudecode.ContainerClaude)
			uuid = strings.TrimSuffix(filepath.Base(host), ".jsonl")
		}
	}
	if host == "" || uuid == "" || cfg == "" {
		_, _ = os.Stdout.WriteString(`{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":0}` + "\n")
		return 3
	}
	if err := os.MkdirAll(filepath.Dir(host), 0o700); err != nil {
		return 2
	}
	earlier := 0
	if b, err := os.ReadFile(host); err == nil {
		earlier = strings.Count(string(b), `"type":"user"`)
	}
	out := func(v map[string]any) {
		b, _ := json.Marshal(v)
		_, _ = os.Stdout.Write(append(b, '\n'))
	}
	out(map[string]any{"type": "system", "subtype": "init", "session_id": uuid, "cwd": ccwd, "permissionMode": mode, "apiKeySource": "none",
		"claude_code_version": "2.1.325", "tools": tools, "mcp_servers": []string{}, "plugins": []string{}})
	if prompt == "hang" { // a run that does not end by itself: on the interrupt it acknowledges as the real CLI does (an aborted result), then ends
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		_ = os.WriteFile(filepath.Join(filepath.Dir(cfg), "hang-ready"), nil, 0o600) // the handler is installed: the test may interrupt now (a signal before this kills the process unacknowledged)
		select {
		case <-sig:
			out(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "terminal_reason": "aborted_tools", "num_turns": earlier + 1, "session_id": uuid})
			return 0
		case <-time.After(40 * time.Second):
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	f, err := os.OpenFile(host, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return 2
	}
	rec := func(role, text string) {
		b, _ := json.Marshal(map[string]any{"type": role, "sessionId": uuid, "cwd": ccwd, "timestamp": now, "message": map[string]any{"role": role, "content": text}})
		_, _ = f.Write(append(b, '\n'))
	}
	reply := fmt.Sprintf("seen %d earlier turn(s) in %s", earlier, ccwd)
	wrote, ran := false, false
	if prompt == "download a module and start a server" && mode == "bypassPermissions" && slicesHas(tools, "Bash") { // D122 with HOME-CACHE: one run writes its cache AND leaves a dev server behind
		f := filepath.Join(os.Getenv("GOMODCACHE"), "example.com", "m@v1.0.0", "go.mod")
		ok := os.MkdirAll(filepath.Dir(f), 0o770) == nil && os.WriteFile(f, []byte("module example.com/m\n"), 0o660) == nil
		srv := exec.Command(os.Args[0])
		srv.Dir, srv.Env = cwd, append(os.Environ(), "DOCKER_HELPER=rehearsal-server")
		started := srv.Start() == nil
		for i := 0; started && i < 200; i++ {
			if _, err := os.Stat(filepath.Join(cwd, "server.port")); err == nil {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		reply = fmt.Sprintf("%s; downloaded=%v server started=%v", reply, ok, started)
	} else if prompt == "use the module and reach the server" { // the next prompt finds both: the module in the cache and the server the earlier run left
		f := filepath.Join(os.Getenv("GOMODCACHE"), "example.com", "m@v1.0.0", "go.mod")
		if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), "example.com/m") && os.Getenv("GOMODCACHE") != "" {
			reply += "; found=true"
		} else {
			reply += "; found=false"
		}
		reply += "; no server"
		if b, err := os.ReadFile(filepath.Join(cwd, "server.port")); err == nil {
			if c, err := net.DialTimeout("tcp", "127.0.0.1:"+strings.TrimSpace(string(b)), time.Second); err == nil {
				_ = c.SetDeadline(time.Now().Add(time.Second))
				buf := make([]byte, 16)
				n, _ := c.Read(buf)
				_ = c.Close()
				reply = fmt.Sprintf("%s; server says %s", strings.TrimSuffix(reply, "; no server"), strings.TrimSpace(string(buf[:n])))
			}
		}
	} else if prompt == "write a file and run a command" && mode == "bypassPermissions" && slicesHas(tools, "Bash") && slicesHas(tools, "Write") { // a work run (WS-WRITE): the work tool set under dontAsk, as the init event reports it
		wrote = os.WriteFile(filepath.Join(cwd, "made.txt"), []byte("written by the run\n"), 0o644) == nil
		ran = exec.Command("/bin/sh", "-c", "echo ran > ran.txt").Run() == nil
		reply = fmt.Sprintf("%s; wrote=%v ran=%v", reply, wrote, ran)
	} else if prompt == "download a module" || prompt == "use the module" { // HOME-CACHE (D124): a tool writes (or reads) where the container's environment sends it, never a path of its own
		f := filepath.Join(os.Getenv("GOMODCACHE"), "example.com", "m@v1.0.0", "go.mod")
		if prompt == "download a module" && mode == "bypassPermissions" && slicesHas(tools, "Bash") {
			ok := os.MkdirAll(filepath.Dir(f), 0o770) == nil && os.WriteFile(f, []byte("module example.com/m\n"), 0o660) == nil
			reply = fmt.Sprintf("%s; downloaded=%v", reply, ok)
		} else if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), "example.com/m") && os.Getenv("GOMODCACHE") != "" {
			reply += "; found=true"
		} else {
			reply += "; found=false"
		}
	} else if prompt == "commit a change" && mode == "bypassPermissions" && slicesHas(tools, "Bash") && slicesHas(tools, "Write") { // a work run in a project's workspace: change a file of the repository and commit it
		f, err := os.OpenFile(filepath.Join(cwd, "README.md"), os.O_APPEND|os.O_WRONLY, 0)
		if err == nil {
			_, err = f.WriteString("changed by the run\n")
			_ = f.Close()
		}
		sh := exec.Command("/bin/sh", "-c", "git -c user.name=run -c user.email=run@example.invalid commit -q -am 'a change by the run'")
		sh.Dir = cwd
		sh.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		reply = fmt.Sprintf("%s; changed=%v committed=%v", reply, err == nil, sh.Run() == nil)
	} else if prompt == "last commit" {
		sh := exec.Command("/bin/sh", "-c", "git log -1 --format=%s")
		sh.Dir = cwd
		sh.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, _ := sh.Output()
		reply += "; last commit: " + strings.TrimSpace(string(out))
	} else if prompt == "start a server" && mode == "bypassPermissions" && slicesHas(tools, "Bash") { // D122: a work run leaves a dev server behind: a child of the run's own group that outlives it
		srv := exec.Command(os.Args[0])
		srv.Dir, srv.Env = cwd, append(os.Environ(), "DOCKER_HELPER=rehearsal-server")
		ok := srv.Start() == nil
		for i := 0; ok && i < 200; i++ { // the server says where it listens by writing its port file
			if _, err := os.Stat(filepath.Join(cwd, "server.port")); err == nil {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		reply = fmt.Sprintf("%s; server started=%v", reply, ok)
	} else if prompt == "reach the server" { // the next prompt: a client of the server the earlier run started
		reply += "; no server"
		if b, err := os.ReadFile(filepath.Join(cwd, "server.port")); err == nil {
			if c, err := net.DialTimeout("tcp", "127.0.0.1:"+strings.TrimSpace(string(b)), time.Second); err == nil {
				_ = c.SetDeadline(time.Now().Add(time.Second))
				buf := make([]byte, 16)
				n, _ := c.Read(buf)
				_ = c.Close()
				reply = fmt.Sprintf("%s; server says %s", strings.TrimSuffix(reply, "; no server"), strings.TrimSpace(string(buf[:n])))
			}
		}
	} else if prompt == "what files are here" {
		names := ""
		if es, err := os.ReadDir(cwd); err == nil {
			for _, e := range es {
				names += e.Name() + " "
			}
		}
		reply += "; files: " + names
	} else if file, ok := strings.CutPrefix(prompt, "read "); ok { // a prompt that reads a file of the repository, as the container's Read tool would (the cwd is the work directory on the host here)
		b, err := os.ReadFile(filepath.Join(cwd, filepath.Clean("/"+file)))
		if err != nil {
			reply += "; no such file"
		} else {
			reply += "; file says: " + strings.TrimSpace(string(b))
		}
	}
	rec("user", prompt)
	rec("assistant", reply)
	_ = f.Close()
	out(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []map[string]any{{"type": "text", "text": reply}}}})
	out(map[string]any{"type": "result", "subtype": "success", "is_error": false, "num_turns": earlier + 1, "result": reply, "session_id": uuid,
		"terminal_reason": "completed", "total_cost_usd": 0.001, "permission_denials": []string{}})
	return 0
}

// rehearsalBridge assembles the Bridge's Claude side over the rig as main does (the same functions, in main's order): the single-user harness with the container router as its
// spawner, the runtime's registry view installed into it, the root admission, the lifecycle configuration with the rig's root as a templated root, the MCP server. It returns a client.
func rehearsalBridge(t *testing.T, r *e2eRig) *sdk.ClientSession {
	t.Helper()
	return rehearsalBridgeWith(t, r, nil)
}

// rehearsalBridgeWith is rehearsalBridge with a step of wiring after the lifecycle is set up (the join of the workspaces of cloned projects, JOIN-SEED).
func rehearsalBridgeWith(t *testing.T, r *e2eRig, extra func(lc *lifecycleWiring, rt *workspaceRuntime, harness *claudewire.Harness, policy *security.Policy)) *sdk.ClientSession {
	t.Helper()
	return rehearsalBridgeServing(t, r, extra, nil)
}

// rehearsalBridgeServing is rehearsalBridgeWith that also gives the MCP server to a hook after the lifecycle has been applied and before it serves (WALK-25: wirePublish installs publish_branch there,
// as main does).
func rehearsalBridgeServing(t *testing.T, r *e2eRig, extra func(lc *lifecycleWiring, rt *workspaceRuntime, harness *claudewire.Harness, policy *security.Policy), onServer func(srv *mcp.Server)) *sdk.ClientSession {
	t.Helper()
	c := newCSCheck(t)
	c.roots = []string{r.root}
	if r.readRoot != "" {
		c.roots = append(c.roots, r.readRoot)
	}
	locks := filepath.Join(realDir(t), "locks")
	if err := os.Mkdir(locks, 0o700); err != nil {
		t.Fatal(err)
	}
	c.env["CIRAK_WRITER_LOCK_DIR"] = locks
	old := claudeSpawnerOverride
	claudeSpawnerOverride = r.spawner()
	t.Cleanup(func() { claudeSpawnerOverride = old })
	oldUID, oldHome := claudeCallerUID, claudeCallerHome
	claudeCallerUID = func() int { return fakeUID }
	claudeCallerHome = func() (string, error) { return c.f.home, nil }
	t.Cleanup(func() { claudeCallerUID, claudeCallerHome = oldUID, oldHome })
	c.env["CIRAK_CLAUDE_HOME"] = c.f.home
	envf := func(k string) string { return c.env[k] }
	harness, err := openClaudeAtFS(envf, claudeGetenv, c.roots, nil, false, c.cfg, csTrustingFS{cmd: c.env["CIRAK_CLAUDE_COMMAND"], uid: fakeUID})
	if err != nil || harness == nil {
		t.Fatalf("the single-user harness: %v", err)
	}
	t.Cleanup(func() { harness.Close() })
	rt := &workspaceRuntime{provider: r.p, registry: workspace.NewRegistry(r.store), state: r.state, configured: r.state + "/.", ensurer: r.ens}
	rt.installInto(harness)
	policy, err := newPolicy(func(k string) string {
		if k == "CIRAK_ALLOWED_ROOTS" {
			return strings.Join(c.roots, string(os.PathListSeparator))
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	wireClaudeRootAdmission(harness, policy)

	cfgPath := filepath.Join(realDir(t), "lifecycle.json")
	if err := os.WriteFile(cfgPath, []byte(`{"roots":[`+lifecycleRoots(r)+`]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	overlayDir := ""
	if r.archive {
		overlayDir = filepath.Join(realDir(t), "overlay")
		if err := os.Mkdir(overlayDir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	lc, err := openLifecycle(func(k string) string {
		switch k {
		case "CIRAK_LIFECYCLE_CONFIG":
			return cfgPath
		case "CIRAK_OVERLAY_DIR":
			return overlayDir
		}
		return ""
	}, os.Geteuid(), false)
	if err != nil {
		t.Fatalf("the lifecycle configuration: %v", err)
	}
	t.Cleanup(lc.Close)
	lc.setWorkspaces(rt)
	if extra != nil {
		extra(lc, rt, harness, policy)
	}

	oc, err := opencode.New("http://127.0.0.1:1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	runs := execution.NewWithTiming(&relayRunner{directory: r.root}, 30*time.Second, 50*time.Millisecond)
	t.Cleanup(runs.Close)
	srv := newMCPServer(oc, runs, strings.Repeat("t", 32), policy, nil, false, harness)
	lc.apply(srv, runs)
	if onServer != nil {
		onServer(srv)
	}
	front := httptest.NewServer(srv)
	t.Cleanup(front.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cs, err := mcpclient.Connect(ctx, front.URL, srv.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func rcall(t *testing.T, cs *sdk.ClientSession, tool string, args map[string]any) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	if res.IsError {
		var txt []string
		for _, c := range res.Content {
			if tc, ok := c.(*sdk.TextContent); ok {
				txt = append(txt, tc.Text)
			}
		}
		t.Fatalf("%s: %s", tool, strings.Join(txt, " "))
	}
	b, _ := json.Marshal(res.StructuredContent)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func rawait(t *testing.T, cs *sdk.ClientSession, execID string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		m := rcall(t, cs, "get_execution_status", map[string]any{"execution_id": execID})
		switch m["state"] {
		case "submitting", "running", "queued", "accepted", "starting", "waiting_for_permission":
			time.Sleep(100 * time.Millisecond)
		default:
			return m
		}
	}
	t.Fatalf("execution %s did not finish", execID)
	return nil
}

func TestRehearsalAWorkspaceSessionFromCreateToInterruptOverMCP(t *testing.T) {
	r := newE2ERig(t, func(r *e2eRig) { r.d.ClaudeMode = "rehearsal" })
	cs := rehearsalBridge(t, r)
	stateDir := r.state
	told := func(what string, v any) { // nothing a client is told may carry the Bridge's state directory
		if b, _ := json.Marshal(v); strings.Contains(string(b), stateDir) {
			t.Errorf("%s tells the state directory: %s", what, b)
		}
	}

	// 1. create_session on a templated root: the workspace is made, the bootstrap runs in its container, the session is admitted and told under the lifecycle root
	created := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "root": r.root, "subdirectory": "proj", "idempotency_key": "rehearsal-create-0001"})
	sid, _ := created["session_id"].(string)
	if !strings.HasPrefix(sid, "claudecode:") || created["directory"] != r.root+"/proj" {
		t.Fatalf("create_session = %v", created)
	}
	told("create_session", created)
	uuid := strings.TrimPrefix(sid, "claudecode:")
	transcript := filepath.Join(r.state, string(r.id()), "claude", "projects", "-work-proj", uuid+".jsonl")
	turns := func() (users int, last string) {
		b, err := os.ReadFile(transcript)
		if err != nil {
			t.Fatalf("the transcript of the session: %v", err)
		}
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if strings.Contains(l, `"type":"user"`) {
				users++
			}
			if strings.Contains(l, `"type":"assistant"`) {
				last = l
			}
		}
		return users, last
	}

	// 2. list_sessions and get_session: found, admitted by the workspace's own root, shown as <root>/proj
	list := rcall(t, cs, "list_sessions", map[string]any{})
	told("list_sessions", list)
	var listed bool
	for _, e := range list["sessions"].([]any) {
		if m := e.(map[string]any); m["session_id"] == sid && m["directory"] == r.root+"/proj" {
			listed = true
		}
	}
	if !listed {
		t.Fatalf("the created session is not listed under its root: %v", list)
	}
	got := rcall(t, cs, "get_session", map[string]any{"session_id": sid})
	told("get_session", got)
	if got["directory"] != r.root+"/proj" || got["state"] != "idle" {
		t.Fatalf("get_session = %v", got)
	}

	// 3. send_prompt and its result, then a second prompt that sees the first turn
	prompt := func(cs *sdk.ClientSession, key, text string) map[string]any {
		t.Helper()
		sent := rcall(t, cs, "send_prompt", map[string]any{"session_id": sid, "prompt": text, "idempotency_key": key})
		told("send_prompt", sent)
		done := rawait(t, cs, sent["execution_id"].(string))
		told("execution", done)
		if done["state"] != "completed" {
			t.Fatalf("the execution of %q ended %v", text, done)
		}
		return done
	}
	prompt(cs, "rehearsal-send-0001", "first prompt")
	if n, last := turns(); n != 2 || !strings.Contains(last, "seen 1 earlier turn(s) in /work/proj") {
		t.Fatalf("after the first prompt: %d user turns, last reply %s", n, last)
	}
	prompt(cs, "rehearsal-send-0002", "second prompt")
	if n, last := turns(); n != 3 || !strings.Contains(last, "seen 2 earlier turn(s) in /work/proj") {
		t.Fatalf("the second prompt did not see the first turn: %d user turns, last reply %s", n, last)
	}
	if r.creates() != 1 {
		t.Errorf("%d container creates, want 1", r.creates())
	}

	// 4. the Bridge restarts: the same workspace, the same session, found again from disk, and the third prompt continues it
	r.boot(t)
	cs2 := rehearsalBridge(t, r)
	got = rcall(t, cs2, "get_session", map[string]any{"session_id": sid})
	told("get_session after a restart", got)
	if got["directory"] != r.root+"/proj" {
		t.Fatalf("after a restart: get_session = %v", got)
	}
	prompt(cs2, "rehearsal-send-0003", "third prompt")
	if n, last := turns(); n != 4 || !strings.Contains(last, "seen 3 earlier turn(s) in /work/proj") {
		t.Fatalf("after a restart the third prompt did not continue the session: %d user turns, last reply %s", n, last)
	}
	if r.creates() != 1 {
		t.Errorf("a restart made %d container creates, want 1", r.creates())
	}

	// 5. interrupt: a run that does not end by itself is stopped, and the session is usable afterwards
	hang := rcall(t, cs2, "send_prompt", map[string]any{"session_id": sid, "prompt": "hang", "idempotency_key": "rehearsal-send-0004"})
	hid := hang["execution_id"].(string)
	ready := filepath.Join(r.state, string(r.id()), "hang-ready")
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(ready); err != nil {
		t.Fatalf("the run never reached its interrupt handler: %v", err)
	}
	rcall(t, cs2, "interrupt_execution", map[string]any{"execution_id": hid})
	ended := rawait(t, cs2, hid)
	told("interrupted execution", ended)
	if ended["state"] != "interrupted" {
		t.Fatalf("an interrupted run ended %v", ended)
	}
	// and the session is usable afterwards
	prompt(cs2, "rehearsal-send-0005", "after the interrupt")
}

func slicesHas(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

var _ = runner.ExecSpawner{}

// lifecycleRoots is the roots of the rehearsal's lifecycle configuration: the rig's root (go-worker) and, when it has one, its read root (go-read).
func lifecycleRoots(r *e2eRig) string {
	modes := `"create"`
	if r.archive {
		modes = `"create","archive"`
	}
	s := `{"path":"` + r.root + `","modes":[` + modes + `],"template":"go-worker","max_depth":2}`
	if r.readRoot != "" {
		s += `,{"path":"` + r.readRoot + `","modes":["create"],"template":"go-read","max_depth":2}`
	}
	return s
}
