package docker

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
)

// SANDBOX-CREATE (task #1841): live, the create bootstrap of a read-only single_user root (dontAsk, --tools "") was taken for the worker profile, the sandbox probe failed in the
// container (no capabilities, the default seccomp) and every create ended UNKNOWN_OUTCOME. A run with no tool that can execute or write is not asked for a tool sandbox; every other run
// still is, and the refusal before any exec is a definite one.

func createArgv(t *testing.T, mod func([]string) []string) []string {
	t.Helper()
	argv, err := claudecode.BuildCreateArgv(claudecode.CreateArgvConfig{UUID: uuidT, Root: "/work/sub", Home: claudecode.ContainerHome})
	if err != nil {
		t.Fatal(err)
	}
	if mod != nil {
		argv = mod(argv)
	}
	return argv
}

func TestTheToollessCreateBootstrapIsNotAskedForABubblewrapSandbox(t *testing.T) {
	r := newExecRig(t, nil)
	r.d.ProbeMode = "false" // as live: bubblewrap cannot make namespaces here
	sp := r.spec()
	sp.Argv = createArgv(t, nil)
	c, err := r.spawner(t).Start(sp)
	if err != nil {
		t.Fatalf("a create with no tool was refused: %v", err)
	}
	_ = c.CloseStdin()
	waitExit(t, c, 20*time.Second)
	for _, b := range r.execBodies() {
		if cmd := strs(b["Cmd"]); len(cmd) > 1 && cmd[1] == "probe-sandbox" {
			t.Fatalf("the sandbox probe ran for a run with no tool: %v", r.execBodies())
		}
	}
	if b := r.execBodies(); len(b) != 1 || strs(b[0]["Cmd"])[1] != "run" {
		t.Fatalf("execs %v", b)
	}
}

// Everything that is not exactly that shape is probed, and a refusal is a definite one with the closed word.
func TestEveryRunThatIsNotTheToollessShapeIsStillProbed(t *testing.T) {
	canon := createArgv(t, nil)
	at := func(w string) int {
		for i, a := range canon {
			if a == w {
				return i
			}
		}
		t.Fatalf("no %q", w)
		return -1
	}
	set := func(i int, v string) func([]string) []string {
		return func(a []string) []string { a[i] = v; return a }
	}
	cases := map[string]func([]string) []string{
		"a tool":                set(at("--tools")+1, "Bash"),
		"the default tools":     set(at("--tools")+1, "default"),
		"acceptEdits":           set(at("--permission-mode")+1, "acceptEdits"),
		"two turns":             set(at("--max-turns")+1, "2"),
		"an extra flag":         func(a []string) []string { return append(a, "--allowedTools", "Bash") },
		"a trailing word":       func(a []string) []string { return append(a, "x") },
		"hooks in the settings": set(at("--settings")+1, `{"hooks":{"PreToolUse":[]},"disableAllHooks":false}`),
		"no argv":               func([]string) []string { return nil },
		"-p only":               func([]string) []string { return []string{"-p"} },
	}
	for name, mod := range cases {
		r := newExecRig(t, nil)
		r.d.ProbeMode = "false"
		sp := r.spec()
		sp.Argv = createArgv(t, mod)
		_, err := r.spawner(t).Start(sp)
		if err == nil {
			t.Errorf("%s: started without an active sandbox", name)
			continue
		}
		var sr runner.StartRefusal
		if !errors.As(err, &sr) || sr.StartRefusedWord() != "workspace_sandbox" {
			t.Errorf("%s: the refusal is not a definite one with its closed word: %v", name, err)
		}
		if b := r.execBodies(); len(b) != 1 || !reflect.DeepEqual(strs(b[0]["Cmd"]), []string{WrapperPath, "probe-sandbox"}) {
			t.Errorf("%s: execs %v", name, b)
		}
	}
}
