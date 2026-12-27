package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// WS-WRITE (task #1858, D119): a run the Spawner sends into a container whose view says Rights "work" is built and checked as the container work shape; the init event must show the
// work tools and permission mode bypassPermissions (D153), and its environment carries the subprocess scrub. A view that says anything else is the read-only run it always was; a view with a word
// the runner does not know is refused before any child starts.

func workInit(uuid, cwd, mode string, tools ...string) string {
	if len(tools) == 0 {
		tools = []string{"Read", "Glob", "Grep", "Edit", "Write", "Bash"}
	}
	return fmt.Sprintf(`{"type":"system","subtype":"init","session_id":%q,"cwd":%q,"claude_code_version":"2.1.322","tools":["%s"],"mcp_servers":[],"plugins":[],"apiKeySource":"none","permissionMode":%q}`,
		uuid, cwd, strings.Join(tools, `","`), mode)
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestAWorkViewRunsTheContainerWorkShape(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	fakeRights(h, "work")
	dir, _ := w.wsSession(t, "sub", rootUUID)
	x, _, err := h.send(rootUUID, "write a file", "key-wswork-000001")
	if err != nil {
		t.Fatalf("a work run was refused: %v", err)
	}
	c := h.sp.child(t, dir)
	c.emit(workInit(rootUUID, "/work/sub", "bypassPermissions"))
	c.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":2,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
	c.finish(Exit{Code: 0})
	if y := h.wait(x.ID); y.State != "completed" {
		t.Fatalf("final view %+v", y)
	}
	h.sp.mu.Lock()
	spec := h.sp.specs[0]
	h.sp.mu.Unlock()
	if err := claudecode.CheckArgvContainerWork(spec.Argv); err != nil {
		t.Fatalf("the argv is not the container work shape: %v", err)
	}
	if claudecode.CheckArgvContainer(spec.Argv) == nil {
		t.Error("the read-only container check accepts the work argv")
	}
	if got := argAfter(spec.Argv, "--allowedTools"); !strings.Contains(got, "Edit(//work/sub/**)") || strings.Contains(got, "Edit(//work/**)") {
		t.Errorf("--allowedTools %q", got)
	}
	for _, kv := range spec.Env { // D123: the variable forces bubblewrap for every Bash command on Linux, which cannot run in the container: a work run must not carry it
		if strings.HasPrefix(kv, "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB") {
			t.Errorf("the work run's environment has %q (D123)", kv)
		}
	}
	if !slicesContains(spec.Env, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1") {
		t.Errorf("the work run's environment %q lacks the single-user variables", spec.Env)
	}
}

func TestAWorkRunWhoseInitShowsAnotherToolSetOrModeEndsUnknownOrFailed(t *testing.T) {
	for name, init := range map[string]func(string) string{
		"the read-only tools": func(u string) string { return workInit(u, "/work/sub", "bypassPermissions", "Read", "Glob", "Grep") },
		"another mode":        func(u string) string { return workInit(u, "/work/sub", "default") },
		"a tool more": func(u string) string {
			return workInit(u, "/work/sub", "bypassPermissions", "Read", "Glob", "Grep", "Edit", "Write", "Bash", "WebFetch")
		},
		"dontAsk (the mode before D153)": func(u string) string { return workInit(u, "/work/sub", "dontAsk") },
	} {
		h, _, w := wsHarness(t, nil)
		fakeRights(h, "work")
		dir, _ := w.wsSession(t, "sub", rootUUID)
		x, _, err := h.send(rootUUID, "go", "key-wswork-000002")
		if err != nil {
			t.Fatal(err)
		}
		c := h.sp.child(t, dir)
		c.emit(init(rootUUID))
		c.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
		c.finish(Exit{Code: 0})
		if y := h.wait(x.ID); y.State == "completed" {
			t.Errorf("%s: the run completed", name)
		}
	}
}

func TestAReadViewAndAnUnknownRightsWord(t *testing.T) {
	for _, rights := range []string{"", "read"} {
		h, _, w := wsHarness(t, nil)
		fakeRights(h, rights)
		dir, _ := w.wsSession(t, "sub", rootUUID)
		x, _, err := h.send(rootUUID, "hello", "key-wswork-000003")
		if err != nil {
			t.Fatalf("%q: %v", rights, err)
		}
		c := h.sp.child(t, dir)
		c.emit(initFor(rootUUID, "/work/sub"))
		c.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
		c.finish(Exit{Code: 0})
		if y := h.wait(x.ID); y.State != "completed" {
			t.Fatalf("%q: %+v", rights, y)
		}
		h.sp.mu.Lock()
		spec := h.sp.specs[0]
		h.sp.mu.Unlock()
		if claudecode.CheckArgvContainer(spec.Argv) != nil || claudecode.IsWorkArgv(spec.Argv) || slicesContains(spec.Env, "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1") {
			t.Errorf("%q: not the read-only run: %q", rights, spec.Argv)
		}
	}
	for _, rights := range []string{"Work", "write", "work ", "rw"} {
		h, _, w := wsHarness(t, nil)
		fakeRights(h, rights)
		w.wsSession(t, "sub", rootUUID)
		if _, _, err := h.send(rootUUID, "hello", "key-wswork-000004"); errCode(err) != "FORBIDDEN" || h.sp.count() != 0 {
			t.Errorf("%q: %v, %d children", rights, err, h.sp.count())
		}
	}
}

// fakeRights makes the harness's spawner (a viewSpawner) answer views with the given rights word.
func fakeRights(h *dynHarness, rights string) { h.ex.cfg.Spawner.(*viewSpawner).rights = rights }

// A create in a workspace keeps the bootstrap toolless whatever the rights are (the create shape is checked first), and says the workspace's rights in its result.
func TestACreateInAWorkWorkspaceIsStillTheToollessBootstrapAndSaysTheRights(t *testing.T) {
	for _, rights := range []string{"work", "read", ""} {
		h := newCreateHarness(t, newUUID1)
		dir := filepath.Join(h.w.root, "w1")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		ws := &wsWorld{rootWorld: h.w, state: filepath.Join(h.w.root, "state"), work: dir, claude: filepath.Join(h.w.root, "claude")}
		vs := &viewSpawner{fakeSpawner: h.sp, w: ws, rights: rights}
		h.ex.cfg.Spawner = vs
		ch := h.start(dir)
		c := h.sp.child(t, dir)
		c.emit(bootstrapInit(newUUID1, "/work"))
		c.emit(bootstrapResult(newUUID1))
		c.finish(Exit{Code: 0})
		o := await(t, ch)
		h.sp.mu.Lock()
		specs := append([]Spec(nil), h.sp.specs...)
		h.sp.mu.Unlock()
		if len(specs) != 1 || claudecode.IsWorkArgv(specs[0].Argv) || claudecode.CheckArgvContainerCreate(specs[0].Argv) != nil || slicesContains(specs[0].Env, "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1") {
			t.Fatalf("%q: the bootstrap is not the toolless container create: %d %q", rights, len(specs), specs)
		}
		want := rights
		if want == "" {
			want = "read"
		}
		if o.res.Rights != want {
			t.Errorf("%q: result rights %q, want %q (err %v)", rights, o.res.Rights, want, o.err)
		}
	}
}

// R1868-C P3-2: the spawner of a workspace refuses the work argv before any exec (`workspace_work_off`, a StartRefusal): the run is a definite failure (no child, no unknown outcome,
// no guard held), the session is free for the next prompt, and the run is not retried as anything else. For a prompt the person reads the generic failure class `spawn_failed`, as for
// every other refusal of Start, and since FIX-1945 (review #1952 P2-1) the failure also names the closed word (and, for workspace_work_body, says what to do: WorkBodySentence).
func TestAWorkRunTheSpawnerRefusesBeforeAnyExecIsADefiniteFailureAndFreesTheSession(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	fakeRights(h, "work")
	dir, _ := w.wsSession(t, "sub", rootUUID)
	h.sp.failure = refusedStart{"workspace_work_off"}
	x, _, err := h.send(rootUUID, "write a file", "key-wswork-000010")
	if err != nil {
		t.Fatalf("the send itself was refused: %v", err)
	}
	y := h.wait(x.ID)
	if y.State != "failed" || y.Unresolved != nil {
		t.Fatalf("the refused work run is %q (unresolved %+v), want a definite failure", y.State, y.Unresolved)
	}
	if h.sp.count() != 1 || !claudecode.IsWorkArgv(h.sp.specs[0].Argv) { // the one attempt was the work argv, and it produced no child
		t.Fatalf("%d spawn attempts", h.sp.count())
	}
	if held, _ := h.ex.SessionGuard("claudecode:" + rootUUID); held {
		t.Fatal("a refused work run holds the guard")
	}
	// the spawner has the rights again: the next prompt runs
	h.sp.mu.Lock()
	h.sp.failure = nil
	h.sp.mu.Unlock()
	x2, _, err := h.send(rootUUID, "write a file again", "key-wswork-000011")
	if err != nil {
		t.Fatalf("the next prompt: %v", err)
	}
	c := h.sp.child(t, dir)
	c.emit(workInit(rootUUID, "/work/sub", "bypassPermissions"))
	c.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
	c.finish(Exit{Code: 0})
	if z := h.wait(x2.ID); z.State != "completed" {
		t.Fatalf("the next prompt ended %q", z.State)
	}
}

// D122: a work run whose child ended as proven with processes left behind is a completed run, its guard is released and the status and the result say how many stayed; a run
// that left nothing, and every run that is not a proven end, say nothing.
func TestAWorkRunThatLeftProcessesBehindCompletesFreesItsSessionAndSaysHowManyStayed(t *testing.T) {
	for _, c := range []struct {
		name string
		exit Exit
		want int
	}{
		{"two stayed", Exit{Code: 0, Left: 2}, 2},
		{"nothing stayed", Exit{Code: 0}, 0},
	} {
		h, _, w := wsHarness(t, nil)
		fakeRights(h, "work")
		dir, _ := w.wsSession(t, "sub", rootUUID)
		x, _, err := h.send(rootUUID, "start a dev server", "key-wswork-000020")
		if err != nil {
			t.Fatal(err)
		}
		ch := h.sp.child(t, dir)
		ch.emit(workInit(rootUUID, "/work/sub", "bypassPermissions"))
		ch.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
		ch.finish(c.exit)
		y := h.wait(x.ID)
		if y.State != "completed" || y.Unresolved != nil || y.LeftProcesses != c.want {
			t.Fatalf("%s: %q unresolved %+v left %d", c.name, y.State, y.Unresolved, y.LeftProcesses)
		}
		if got, err := h.ex.Get(x.ID); err != nil || got.LeftProcesses != c.want {
			t.Fatalf("%s: get_execution_status says %+v %v", c.name, got.LeftProcesses, err)
		}
		if held, _ := h.ex.SessionGuard("claudecode:" + rootUUID); held {
			t.Fatalf("%s: the session's guard is held", c.name)
		}
	}
}

// An exit that is not known carries no count whatever the child said: the run is unknown and holds its guard.
func TestAnUnknownExitOfAWorkRunSaysNothingOfLeftovers(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	fakeRights(h, "work")
	dir, _ := w.wsSession(t, "sub", rootUUID)
	x, _, err := h.send(rootUUID, "start a dev server", "key-wswork-000021")
	if err != nil {
		t.Fatal(err)
	}
	ch := h.sp.child(t, dir)
	ch.emit(workInit(rootUUID, "/work/sub", "bypassPermissions"))
	ch.finish(Exit{Unknown: true, Left: 4})
	y := h.wait(x.ID)
	if y.LeftProcesses != 0 || y.State != "unknown" {
		t.Fatalf("%q left %d", y.State, y.LeftProcesses)
	}
	if held, _ := h.ex.SessionGuard("claudecode:" + rootUUID); !held {
		t.Fatal("an unknown run released its guard")
	}
}

// FIX-1945 (review #1952 P2-1): a work run refused with `workspace_work_body` (a container made before the /tmp fix) is a definite failure whose answer says which refusal it was and what to do;
// another closed word is named; a word that is not a closed shape is not repeated.
func TestARefusedWorkRunNamesTheClosedWordAndSaysWhatToDoForAWorkBody(t *testing.T) {
	for word, want := range map[string]string{
		"workspace_work_body": "workspace_work_body: " + WorkBodySentence,
		"workspace_work_off":  "spawn_failed: workspace_work_off",
		"Not A Word!":         "",
	} {
		h, _, w := wsHarness(t, nil)
		fakeRights(h, "work")
		w.wsSession(t, "sub", rootUUID)
		h.sp.failure = refusedStart{word}
		x, _, err := h.send(rootUUID, "write a file", "key-wsbody-000010")
		if err != nil {
			t.Fatalf("%q: the send itself was refused: %v", word, err)
		}
		y := h.wait(x.ID)
		if y.State != "failed" || !strings.HasPrefix(y.Error, "PRE_SUBMISSION_UNAVAILABLE: spawn_failed") {
			t.Fatalf("%q: state %q error %q", word, y.State, y.Error)
		}
		if want == "" {
			if y.Error != "PRE_SUBMISSION_UNAVAILABLE: spawn_failed" {
				t.Errorf("%q: a word that is not a closed shape was repeated: %q", word, y.Error)
			}
		} else if !strings.Contains(y.Error, want) {
			t.Errorf("%q: the answer %q lacks %q", word, y.Error, want)
		}
	}
	if !strings.Contains(WorkBodySentence, "Delete the workspace and create it again") || !strings.Contains(WorkBodySentence, "/tmp") {
		t.Errorf("the sentence does not say what to do: %q", WorkBodySentence)
	}
}

// WS-UPGRADE slice 1 (ADR-038 A15): a run refused with `workspace_work_old` (a container another release of Cirak made) says so, in the same words in the MCP answer and on the console.
func TestARunRefusedForAContainerOfAnotherReleaseSaysSo(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	fakeRights(h, "work")
	w.wsSession(t, "sub", rootUUID)
	h.sp.failure = refusedStart{"workspace_work_old"}
	x, _, err := h.send(rootUUID, "write a file", "key-wsold-0000010")
	if err != nil {
		t.Fatal(err)
	}
	y := h.wait(x.ID)
	if y.State != "failed" || !strings.Contains(y.Error, "workspace_work_old: "+WorkOldSentence) {
		t.Fatalf("state %q error %q", y.State, y.Error)
	}
	for _, want := range []string{"another release of Cirak", "files", "delete the workspace and create it again", "export", "Stop the workspace and start it again", "are lost"} {
		if !strings.Contains(WorkOldSentence, want) {
			t.Errorf("the sentence lacks %q: %q", want, WorkOldSentence)
		}
	}
	if WorkOldSentence == WorkBodySentence {
		t.Errorf("the sentence is the body sentence")
	}
}
