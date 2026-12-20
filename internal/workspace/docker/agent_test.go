package docker

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A1 AG1 (D86 item 2 DQ1): the host's scan cannot see a container's processes, so before every Claude start in a workspace the Bridge asks
// the workspace agent (cirak-ws-agent from the read-only volume, `holders <dir> <nonce>`, over Engine exec) and starts only on a fresh "none".

var reNonce = regexp.MustCompile(`^[0-9a-f]{32}$`)

// holderBodies are the bodies of the holder questions sent, in order.
func (r *rig) holderBodies() []map[string]any {
	r.d.mu.Lock()
	defer r.d.mu.Unlock()
	var out []map[string]any
	for _, rq := range r.d.reqs {
		if strings.HasSuffix(rq.Path, "/exec") {
			var b map[string]any
			_ = json.Unmarshal(rq.Body, &b)
			if c := strs(b["Cmd"]); len(c) >= 2 && c[0] == AgentPath && c[1] == "holders" {
				out = append(out, b)
			}
		}
	}
	return out
}

func (r *execRig) setAgent(mode string, pfs agentProc) {
	r.d.mu.Lock()
	defer r.d.mu.Unlock()
	r.d.agentMode = mode
	if pfs != nil {
		r.d.agentFS = pfs
	}
}

func TestAClaudeStartAsksTheAgentFirstAndStartsOnAFreshNone(t *testing.T) {
	r := newExecRig(t, nil)
	c, err := r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatalf("Start with a quiet workspace: %v", err)
	}
	_ = c.CloseStdin()
	if ex := waitExit(t, c, 20*time.Second); ex.Code != 0 {
		t.Fatalf("exit %+v", ex)
	}
	hb := r.holderBodies()
	if len(hb) != 1 {
		t.Fatalf("holder questions: %d", len(hb))
	}
	cmd := strs(hb[0]["Cmd"])
	if len(cmd) != 4 || cmd[2] != "/work/sub" || !reNonce.MatchString(cmd[3]) {
		t.Fatalf("question %q: want the run's own working directory in the container and a nonce", cmd)
	}
	// The question carries nothing else: no environment, no stdin, no TTY, run from the root.
	if env := strs(hb[0]["Env"]); len(env) != 0 || hb[0]["AttachStdin"] == true || hb[0]["Tty"] == true || hb[0]["WorkingDir"] != "/" {
		t.Fatalf("question body %v", hb[0])
	}
	// The question comes before the run's exec.
	r.d.mu.Lock()
	first := ""
	for _, rq := range r.d.reqs {
		if strings.HasSuffix(rq.Path, "/exec") {
			var b map[string]any
			_ = json.Unmarshal(rq.Body, &b)
			if c := strs(b["Cmd"]); len(c) >= 2 && (c[0] == AgentPath && c[1] == "holders" || c[0] == WrapperPath && c[1] == "run") {
				first = c[1]
				break
			}
		}
	}
	r.d.mu.Unlock()
	if first != "holders" {
		t.Fatalf("first exec: %q", first)
	}
	// A second start asks again with a new nonce: an answer is never reused.
	c, err = r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	_ = c.CloseStdin()
	waitExit(t, c, 20*time.Second)
	hb = r.holderBodies()
	if len(hb) != 2 || strs(hb[0]["Cmd"])[3] == strs(hb[1]["Cmd"])[3] {
		t.Fatalf("second question: %v", hb)
	}
}

func TestAClaudeStartIsRefusedWithoutAFreshNone(t *testing.T) {
	for _, c := range []struct {
		mode   string
		pfs    agentProc
		reason string
	}{
		{"silent", nil, workspace.ReasonAgentAnswer},
		{"exit1", nil, workspace.ReasonAgentAnswer},
		{"malformed", nil, workspace.ReasonAgentAnswer},
		{"stale", nil, workspace.ReasonAgentAnswer},
		{"replay", nil, workspace.ReasonAgentAnswer},
		{"unknown", nil, workspace.ReasonAgentAnswer},
		{"noisy", nil, workspace.ReasonAgentAnswer},                                                          // a stream over its total bound is no answer
		{"", agentProc{77: {AppsMount + "/bin/claude", "/work"}}, workspace.ReasonSessionHeld},               // a human's claude --resume in a code-server terminal
		{"", agentProc{77: {AppsMount + "/bin/claude", "/"}}, workspace.ReasonSessionHeld},                   // at an ancestor
		{"", agentProc{77: {AppsMount + "/bin/claude", "/work/sub/deeper"}}, workspace.ReasonSessionHeld},    // below
		{"", agentProc{77: {AppsMount + "/bin/claude (deleted)", "/work/sub"}}, workspace.ReasonSessionHeld}, // an updated binary
	} {
		t.Run(c.mode+c.reason, func(t *testing.T) {
			r := newExecRig(t, nil)
			r.setAgent(c.mode, c.pfs)
			child, err := r.spawner(t).Start(r.spec())
			var we *workspace.Error
			if err == nil {
				_ = child.CloseStdin()
				waitExit(t, child, 20*time.Second)
				t.Fatal("started")
			}
			if !errors.As(err, &we) || we.Code != workspace.CodeForbidden || we.Reason != c.reason {
				t.Fatalf("error %v, want %s", err, c.reason)
			}
			if strings.Contains(err.Error(), "DAEMONSECRET") {
				t.Fatal("daemon text in the error")
			}
			if n := len(r.execBodies()); n != 0 {
				t.Fatalf("%d run exec(s) created after a refused question", n)
			}
		})
	}
}

// A claude in another directory of the workspace does not hold this session.
func TestAClaudeElsewhereInTheWorkspaceDoesNotRefuse(t *testing.T) {
	r := newExecRig(t, nil)
	r.setAgent("", agentProc{77: {AppsMount + "/bin/claude", "/work/other"}, 78: {"/usr/bin/bash", "/work/sub"}})
	c, err := r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_ = c.CloseStdin()
	waitExit(t, c, 20*time.Second)
}

// The attached-human signal of 6.1 is the same answer (DQ1): a claude anywhere in a Claude workspace is an attached human; an agent that cannot answer
// makes the signal unreliable (the workspace is not stopped as idle).
func TestTheAgentsAnswerIsTheAttachedHumanSignal(t *testing.T) {
	ctx := context.Background()
	r := newExecRig(t, nil)
	if n, ok, err := r.p.Attached(ctx, wsA); n != 0 || !ok || err != nil {
		t.Fatalf("quiet: %d %v %v", n, ok, err)
	}
	hb := r.holderBodies()
	if len(hb) != 1 || strs(hb[0]["Cmd"])[2] != "/" {
		t.Fatalf("attached question: %v", hb)
	}
	r.setAgent("", agentProc{77: {AppsMount + "/bin/claude", "/tmp"}})
	if n, ok, err := r.p.Attached(ctx, wsA); n != 1 || !ok || err != nil {
		t.Fatalf("a human's claude: %d %v %v", n, ok, err)
	}
	for _, mode := range []string{"silent", "malformed", "stale", "unknown"} {
		r.setAgent(mode, nil)
		if _, ok, err := r.p.Attached(ctx, wsA); ok || err != nil {
			t.Errorf("%s agent: reliable %v, %v", mode, ok, err)
		}
	}
	// The question's own exec is the runner's, never an attached human.
	r.setAgent("", agentProc{})
	if n, ok, _ := r.p.Attached(ctx, wsA); n != 0 || !ok {
		t.Fatalf("after questions: %d %v", n, ok)
	}
}

// A workspace without the agent: its attached-human signal stays the exec listing, and nothing is asked.
func TestAWorkspaceWithoutTheAgentIsNotAsked(t *testing.T) {
	r := startedRig(t)
	if n, ok, err := r.p.Attached(context.Background(), wsA); n != 0 || !ok || err != nil {
		t.Fatalf("%d %v %v", n, ok, err)
	}
	if hb := r.holderBodies(); len(hb) != 0 {
		t.Fatalf("asked: %v", hb)
	}
}

// The question's exec is the runner's own while it runs: an Attached that looks during a start's question does not see a human in it.
func TestAQuestionThatIsRunningIsNotAnAttachedHuman(t *testing.T) {
	r := newExecRig(t, nil)
	var n int
	var ok bool
	var err error
	r.d.mu.Lock()
	r.d.agentHook = func() { n, ok, err = r.p.Attached(context.Background(), wsA) }
	r.d.mu.Unlock()
	c, serr := r.spawner(t).Start(r.spec())
	if serr != nil {
		t.Fatal(serr)
	}
	_ = c.CloseStdin()
	waitExit(t, c, 20*time.Second)
	if n != 0 || !ok || err != nil {
		t.Fatalf("Attached during the question: %d %v %v", n, ok, err)
	}
}

// The agent, not the Claude CLI, decides whether the attached-human signal asks: a workspace with the agent only is asked; one with the Claude CLI
// and no agent is not (it cannot run Claude either).
func TestTheAttachedSignalAsksExactlyWhenTheAgentIsEnabled(t *testing.T) {
	for apps, want := range map[string]int{`"agent":true`: 1, `"claude_cli":true`: 0} {
		r := newAppsRig(t, apps, nil)
		ctx := context.Background()
		if _, err := r.p.Create(ctx, claudeSpec); err != nil {
			t.Fatal(err)
		}
		if err := r.p.Start(ctx, wsA); err != nil {
			t.Fatalf("%s: Start: %v", apps, err)
		}
		if n, ok, err := r.p.Attached(ctx, wsA); n != 0 || !ok || err != nil {
			t.Fatalf("%s: %d %v %v", apps, n, ok, err)
		}
		if got := len(r.holderBodies()); got != want {
			t.Errorf("%s: %d question(s), want %d", apps, got, want)
		}
	}
}
