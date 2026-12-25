package docker

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// ADR-038 A1 CS2: code-server starts on demand, once, and a failed start is a closed reason. The fake daemon's `serve-code` is a function of the test (Daemon.ServeCode); the real
// wrapper's serve-code is tested in wsrun.

func readyAndHold(_ []string, so, _ io.Writer, done <-chan struct{}) int {
	_, _ = io.WriteString(so, wsrun.CodeReady)
	<-done
	return 0
}

func serveCodeBodies(r *upRig) []map[string]any {
	var out []map[string]any
	for _, b := range r.execBodies() {
		if c := strs(b["Cmd"]); len(c) == 3 && c[0] == WrapperPath && c[1] == "serve-code" {
			out = append(out, b)
		}
	}
	return out
}

func TestTheFirstConnectionStartsCodeServerOnceAndLaterOnesWaitForTheSameStart(t *testing.T) {
	r := newUpRig(t, nil)
	var starts atomic.Int32
	gate := make(chan struct{})
	r.d.Mu.Lock()
	r.d.ServeCode = func(args []string, so, se io.Writer, done <-chan struct{}) int {
		starts.Add(1)
		<-gate // the start takes a while: the other connections arrive meanwhile
		return readyAndHold(args, so, se, done)
	}
	r.d.Mu.Unlock()
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := r.p.relayUpstream(CodeServerPort)(context.Background(), wsA)
			if err == nil {
				c.Close()
			}
			errs <- err
		}()
	}
	time.Sleep(200 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a connection: %v", err)
		}
	}
	if starts.Load() != 1 || len(serveCodeBodies(r)) != 1 {
		t.Fatalf("code-server was started %d times (%d execs)", starts.Load(), len(serveCodeBodies(r)))
	}
	b := serveCodeBodies(r)[0]
	cmd := strs(b["Cmd"])
	if cmd[2] != "1800" { // the default of 30 minutes
		t.Errorf("idle seconds %q", cmd[2])
	}
	if b["AttachStdin"] != false || b["Tty"] != false || b["WorkingDir"] != "/work" || len(strs(b["Env"])) != 0 {
		t.Errorf("the start's exec is not the fixed one: %v", b)
	}
	// a later connection finds it running: no second start
	c, err := r.p.relayUpstream(CodeServerPort)(context.Background(), wsA)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if len(serveCodeBodies(r)) != 1 {
		t.Fatalf("a second start for a running code-server: %d", len(serveCodeBodies(r)))
	}
	// OpenCode's port never starts code-server
	if _, err := r.p.relayUpstream(OpenCodePort)(context.Background(), wsA); err == nil {
		t.Log("opencode relay ok")
	}
	if len(serveCodeBodies(r)) != 1 {
		t.Fatal("the OpenCode port started code-server")
	}
}

func TestAStartThatFailsIsAClosedReasonAndTheNextConnectionTriesAgain(t *testing.T) {
	r := newUpRig(t, nil)
	var n atomic.Int32
	r.d.Mu.Lock()
	r.d.ServeCode = func(args []string, so, se io.Writer, done <-chan struct{}) int {
		if n.Add(1) == 1 {
			_, _ = io.WriteString(se, "DAEMONSECRET")
			return 1 // exits before `ready`
		}
		return readyAndHold(args, so, se, done)
	}
	r.d.Mu.Unlock()
	_, err := r.p.relayUpstream(CodeServerPort)(context.Background(), wsA)
	if reasonOf(err) != workspace.ReasonCodeStart || strings.Contains(err.Error(), "DAEMONSECRET") {
		t.Fatalf("the failed start: %v", err)
	}
	c, err := r.p.relayUpstream(CodeServerPort)(context.Background(), wsA)
	if err != nil {
		t.Fatalf("the next connection: %v", err)
	}
	c.Close()
	if n.Load() != 2 {
		t.Fatalf("starts: %d", n.Load())
	}
	// a wrapper that prints something else than `ready` is not the wrapper
	r2 := newUpRig(t, nil)
	r2.d.Mu.Lock()
	r2.d.ServeCode = func(_ []string, so, _ io.Writer, done <-chan struct{}) int {
		_, _ = io.WriteString(so, "ready to go\n")
		<-done
		return 0
	}
	r2.d.Mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := r2.p.relayUpstream(CodeServerPort)(ctx, wsA); err == nil {
		t.Fatal("a line that is not `ready` was taken for it")
	}
}

func TestTheStartIsTheRunnersOwnExecAndNeverAnAttachedHuman(t *testing.T) {
	r := newUpRig(t, nil)
	c, err := r.p.relayUpstream(CodeServerPort)(context.Background(), wsA)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	n, reliable, err := r.p.Attached(context.Background(), wsA)
	if err != nil || !reliable {
		t.Fatalf("Attached: %d %v %v", n, reliable, err)
	}
	if n != 1 { // the open connection is use (one), the serve-code exec is not a human
		t.Fatalf("attached %d: want exactly the one open editor connection", n)
	}
	c.Close()
	waitUntil(t, func() bool { n, _, _ := r.p.Attached(context.Background(), wsA); return n == 0 }, "the count to fall to 0 with the editor closed")
}

func TestAnOpenEditorKeepsTheWorkspaceAndAForgottenCodeServerDoesNot(t *testing.T) {
	r := newUpRig(t, nil)
	c, err := r.p.relayUpstream(CodeServerPort)(context.Background(), wsA)
	if err != nil {
		t.Fatal(err)
	}
	if n, _, _ := r.p.Attached(context.Background(), wsA); n != 1 {
		t.Fatalf("open editor: %d", n)
	}
	c.Close()
	// code-server still runs (its exec is open) with nobody connected: not counted, so the lifecycle's idle stop is not held by it
	waitUntil(t, func() bool { n, _, _ := r.p.Attached(context.Background(), wsA); return n == 0 }, "no connection")
	if len(serveCodeBodies(r)) != 1 {
		t.Fatalf("serve-code execs %d", len(serveCodeBodies(r)))
	}
}

func TestAStoppedWorkspaceStartsCodeServerAfresh(t *testing.T) {
	r := newUpRig(t, nil)
	if c, err := r.p.relayUpstream(CodeServerPort)(context.Background(), wsA); err != nil {
		t.Fatal(err)
	} else {
		c.Close()
	}
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if c, err := r.p.relayUpstream(CodeServerPort)(context.Background(), wsA); err != nil {
		t.Fatal(err)
	} else {
		c.Close()
	}
	if len(serveCodeBodies(r)) != 2 {
		t.Fatalf("serve-code execs after a restart of the container: %d, want 2", len(serveCodeBodies(r)))
	}
}

func TestTheStartRunsInTheProxiedEnvironmentWhenTheWorkspaceHasAProxy(t *testing.T) {
	r := newUpRig(t, func(c *Config) { c.Egress = &EgressConfig{ProxyImage: proxyImage} })
	// the proxy container exists for a workspace made with the proxy: plant it as the provider would label it
	r.d.PlantProxy("cirak-px-"+string(wsA), string(wsA), bridg, "running")
	c, err := r.p.relayUpstream(CodeServerPort)(context.Background(), wsA)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	env := strs(serveCodeBodies(r)[0]["Env"])
	want := ProxyEnv(wsA)
	if strings.Join(env, " ") != strings.Join(want, " ") {
		t.Fatalf("env %v, want %v", env, want)
	}
}

func TestTheTemplatesIdleTimeIsTheWrappersArgument(t *testing.T) {
	r := newUpRig(t, func(c *Config) {
		tree := goodTree()
		c.Templates = appsTemplates(t, digestOf(t, tree), `"claude_cli":true,"agent":true,"code_server":true,"code_server_idle_minutes":12`)
	})
	c, err := r.p.relayUpstream(CodeServerPort)(context.Background(), wsA)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if cmd := strs(serveCodeBodies(r)[0]["Cmd"]); cmd[2] != "720" {
		t.Fatalf("idle seconds %q, want 720", cmd[2])
	}
}

func TestTheCodeServerPathAndPortAreTheWrappersOwn(t *testing.T) {
	if CodeServerPath != wsrun.CodeServerBin || CodeServerPort != wsrun.CodeServerListenPort {
		t.Fatalf("%s %d vs %s %d", CodeServerPath, CodeServerPort, wsrun.CodeServerBin, wsrun.CodeServerListenPort)
	}
	if got := strings.Join(CodeServerCommand(), " "); got != CodeServerPath+" "+strings.Join(wsrun.CodeServerArgs(), " ") {
		t.Fatalf("command %q", got)
	}
}

func waitUntil(t *testing.T, f func() bool, what string) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func bodyMounts(t *testing.T, b ContainerBody) []map[string]any {
	t.Helper()
	raw, _ := json.Marshal(b)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	var out []map[string]any
	for _, x := range m["HostConfig"].(map[string]any)["Mounts"].([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

func TestOnlyACodeServerTemplateGetsTheWritableCodeDirectoryAndNothingElseOfItIsPreinstalled(t *testing.T) {
	with, _ := appsTemplates(t, digestOf(t, goodTree()), allAppsJSON).Lookup("claude-ws")
	without, _ := appsTemplates(t, digestOf(t, goodTree()), `"claude_cli":true,"agent":true`).Lookup("claude-ws")
	for name, c := range map[string]struct {
		tpl  workspace.Template
		want bool
	}{"code_server on": {with, true}, "code_server off": {without, false}} {
		n := 0
		for _, m := range bodyMounts(t, BuildBody(c.tpl, wsA, bridg, state, "10001", "", "")) {
			if m["Target"] == wsrun.CodeDataDir {
				n++
				if m["Type"] != "bind" || m["Source"] != state+"/"+string(wsA)+"/code" || m["ReadOnly"] == true {
					t.Errorf("%s: the code mount is %v, want a writable bind of the workspace's code/", name, m)
				}
			}
			if strings.Contains(m["Source"].(string), "/code") && m["Target"] != wsrun.CodeDataDir {
				t.Errorf("%s: code/ is bound at another place: %v", name, m)
			}
		}
		if (n == 1) != c.want || n > 1 {
			t.Errorf("%s: %d code mounts", name, n)
		}
	}
	if !hasString(workDirs, "code") {
		t.Fatal("PinDirs does not make code/")
	}
	// settings and extensions live in the bind, so they are not in the image or the volume: no extension is named anywhere on the command line
	for _, a := range wsrun.CodeServerArgs() {
		if strings.Contains(a, "install-extension") || strings.Contains(a, "--extensions-dir=") {
			t.Errorf("argument %q", a)
		}
	}
	for _, p := range []string{"--user-data-dir", "--extensions-dir"} {
		i := indexOf(wsrun.CodeServerArgs(), p)
		if i < 0 || !strings.HasPrefix(wsrun.CodeServerArgs()[i+1], wsrun.CodeDataDir+"/") {
			t.Errorf("%s is not under the bind", p)
		}
	}
}

func hasString(s []string, v string) bool { return indexOf(s, v) >= 0 }
func indexOf(s []string, v string) int {
	for i, x := range s {
		if x == v {
			return i
		}
	}
	return -1
}

func TestASecretInsideCodeIsRefusedLikeOneInWork(t *testing.T) {
	dir := state + "/" + string(wsA) + "/"
	for path, ok := range map[string]bool{dir + "code/x": false, dir + "code": false, dir + "code/data/y": false, dir + "codex/x": true, dir + "code.password": true} {
		if SecretInside(state, wsA, path) != ok {
			t.Errorf("%s: want %v", path, ok)
		}
	}
}

func TestOnlyThePortOfCodeServerStartsItAndOnlyForATemplateThatEnablesIt(t *testing.T) {
	r := newUpRig(t, nil)
	c, err := r.p.relayUpstream(OpenCodePort)(context.Background(), wsA)
	if err != nil {
		t.Fatalf("the OpenCode relay: %v", err)
	}
	c.Close()
	if n := len(serveCodeBodies(r)); n != 0 {
		t.Fatalf("the OpenCode port started code-server (%d execs)", n)
	}
	r2 := newUpRig(t, func(c *Config) {
		tree := goodTree()
		c.Templates = appsTemplates(t, digestOf(t, tree), `"claude_cli":true,"agent":true`)
	})
	if _, err := r2.p.relayUpstream(CodeServerPort)(context.Background(), wsA); err == nil {
		t.Fatal("a template without code_server was served")
	}
	if n := len(serveCodeBodies(r2)); n != 0 {
		t.Fatalf("a template without code_server started it (%d execs)", n)
	}
}

// A stop is the end of the container's processes, but the Bridge does not wait for the exec's stream to say so: the next connection after a stop and a start finds no record of the old
// start, even when the old exec's stream never reported its end.
func TestAStopForgetsTheStartEvenWhenTheOldStreamNeverEnds(t *testing.T) {
	r := newUpRig(t, nil)
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	r.d.Mu.Lock()
	r.d.ServeCode = func(_ []string, so, _ io.Writer, _ <-chan struct{}) int {
		_, _ = io.WriteString(so, wsrun.CodeReady)
		<-hold
		return 0
	}
	r.d.Mu.Unlock()
	if c, err := r.p.relayUpstream(CodeServerPort)(context.Background(), wsA); err != nil {
		t.Fatal(err)
	} else {
		c.Close()
	}
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if c, err := r.p.relayUpstream(CodeServerPort)(context.Background(), wsA); err != nil {
		t.Fatal(err)
	} else {
		c.Close()
	}
	if n := len(serveCodeBodies(r)); n != 2 {
		t.Fatalf("serve-code execs %d, want 2", n)
	}
}

// Review #1746 P3-4 (X5): `ready` is the whole line, the bytes `ready\n` exactly: a stdout that goes on after it in the same write is not the wrapper's.
func TestAReadyLineWithSomethingAfterItIsNotReady(t *testing.T) {
	for _, out := range []string{"ready\nx", "ready\n\n", "xready\n", "ready"} {
		r := newUpRig(t, nil)
		r.d.Mu.Lock()
		r.d.ServeCode = func(_ []string, so, _ io.Writer, done <-chan struct{}) int {
			_, _ = io.WriteString(so, out)
			<-done
			return 0
		}
		r.d.Mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		c, err := r.p.relayUpstream(CodeServerPort)(ctx, wsA)
		cancel()
		if err == nil {
			c.Close()
			t.Errorf("%q was taken for ready", out)
		}
	}
}

// Review #1782 P3-B (task #1786): `ready` is read from the wrapper's STDOUT only, and at most 4 KiB are taken before it.
func TestReadyOnTheWrappersStderrIsNeverTakenForReady(t *testing.T) {
	for name, fn := range map[string]func(so, se io.Writer){
		"ready on stderr":                func(_, se io.Writer) { _, _ = io.WriteString(se, "ready\n") },
		"half on stdout, half on stderr": func(so, se io.Writer) { _, _ = io.WriteString(so, "ready"); _, _ = io.WriteString(se, "\n") },
		"stderr first, stdout empty":     func(_, se io.Writer) { _, _ = io.WriteString(se, "cirak-ws-run: serve-code: ready\nready\n") },
	} {
		r := newUpRig(t, nil)
		r.d.Mu.Lock()
		r.d.ServeCode = func(_ []string, so, se io.Writer, done <-chan struct{}) int {
			fn(so, se)
			<-done
			return 0
		}
		r.d.Mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		c, err := r.p.relayUpstream(CodeServerPort)(ctx, wsA)
		cancel()
		if err == nil {
			c.Close()
			t.Errorf("%s: taken for ready", name)
		}
	}
}

func TestMoreThanFourKiBBeforeReadyFailsTheStartAtOnce(t *testing.T) {
	r := newUpRig(t, nil)
	r.d.Mu.Lock()
	r.d.ServeCode = func(_ []string, so, _ io.Writer, done <-chan struct{}) int {
		_, _ = io.WriteString(so, strings.Repeat("x", codeStreamMax+1)) // no newline, no `ready`, and then it holds: only the cap ends the wait
		<-done
		return 0
	}
	r.d.Mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	t0 := time.Now()
	_, err := r.p.relayUpstream(CodeServerPort)(ctx, wsA)
	if reasonOf(err) != workspace.ReasonCodeStart {
		t.Fatalf("the start: %v", err)
	}
	if d := time.Since(t0); d > 5*time.Second {
		t.Errorf("the cap did not end the wait: %v", d)
	}
}
