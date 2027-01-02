package releasecheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TRIAL-FIX-1 (#3042): the desk's first run of the trial stopped inside the script and the stage went on: `bash first-install.sh ... | tee` has the exit code of tee, and the waiting loop printed the
// same compose error sixty times. The stage's own text is run here, with a fake script and fake `docker` and `sleep`, to see what it does.

// stageRun is the shell text of the run block of the stage whose name starts with name, as the runner would run it.
func stageRun(t *testing.T, name string) string {
	t.Helper()
	lines := strings.Split(read(t, trialText), "\n")
	var out []string
	in, body := false, false
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "      - name: "+name):
			in = true
		case in && strings.HasPrefix(l, "      - name: "):
			in = false
		case in && !body && strings.TrimSpace(l) == "run: |":
			body = true
		case in && body:
			out = append(out, strings.TrimPrefix(l, "          "))
		}
		if !in && body {
			break
		}
	}
	if len(out) == 0 {
		t.Fatalf("no stage %q in the trial text", name)
	}
	return strings.Join(out, "\n")
}

type stageEnv struct {
	t     *testing.T
	trial string // $TRIAL
	work  string // the checkout (the stage copies the four files from deploy/cirak-container)
	bin   string
	env   []string
}

func newStage(t *testing.T, scriptBody string) *stageEnv {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	s := &stageEnv{t: t, trial: t.TempDir(), work: t.TempDir(), bin: t.TempDir()}
	dc := filepath.Join(s.work, "deploy", "cirak-container")
	if err := os.MkdirAll(dc, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"compose.filtered.yaml", "compose.workspaces.yaml", ".env.example"} {
		if err := os.WriteFile(filepath.Join(dc, n), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dc, "first-install.sh"), []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}
	fake := func(name, body string) {
		if err := os.WriteFile(filepath.Join(s.bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fake("sleep", "exit 0\n") // the waiting loops do not wait
	s.env = []string{"PATH=" + s.bin + ":/usr/bin:/bin", "HOME=" + t.TempDir(), "TRIAL=" + s.trial, "CIRAK_IMAGE_ONE=x@sha256:" + strings.Repeat("a", 64), "WORKER_IMAGE=w@sha256:" + strings.Repeat("b", 64), "EGRESS_IMAGE=p@sha256:" + strings.Repeat("e", 64),
		"TRIAL_REGISTRY=127.0.0.1:5001", "PARTS_RELEASE=v0.0.1", "PROJECT_REMOTE=org/repo", "LC_ALL=C"}
	// a docker that logs, and whose `compose` refuses with a sentence that a loop could print again and again
	fake("docker", `echo "docker $*" >> "`+filepath.Join(t.TempDir(), "unused")+`"
case "$1" in
compose) echo "docker compose: the stack is not configured" >&2; exit 1;;
inspect) echo starting; exit 0;;
esac
exit 0
`)
	return s
}

func (s *stageEnv) run(script string) (string, time.Duration) {
	s.t.Helper()
	f := filepath.Join(s.t.TempDir(), "stage.sh")
	if err := os.WriteFile(f, []byte(script), 0o644); err != nil {
		s.t.Fatal(err)
	}
	cmd := exec.Command("bash", "-e", f) // the runner's `bash -e {0}`
	cmd.Dir, cmd.Env = s.work, s.env
	start := time.Now()
	out, _ := cmd.CombinedOutput()
	return string(out), time.Since(start)
}

func (s *stageEnv) stages() string {
	b, _ := os.ReadFile(filepath.Join(s.trial, "stages"))
	return string(b)
}

func TestTheTrialStageBlocksAtOnceWithTheScriptsLastLineWhenTheScriptStops(t *testing.T) {
	const last = "first-install: STOPPED at the step: the packages (apt-get) (status 1). Made so far, as written in X/.first-install-made: nothing."
	s := newStage(t, "#!/bin/bash\necho 'the plan'\necho '"+last+"' >&2\nexit 1\n")
	out, took := s.run(stageRun(t, "Stage 3"))
	st := s.stages()
	if !strings.Contains(st, "3 install: BLOCKED: the script stopped: "+last) || strings.Contains(st, "3 install: ok") {
		t.Errorf("the stage did not block with the script's last line:\nstages: %q\nout: %s", st, out)
	}
	if strings.Contains(out, "the stack is not configured") {
		t.Errorf("the stage went on to wait for a stack after the script stopped:\n%s", out)
	}
	if took > 20*time.Second {
		t.Errorf("it took %v", took)
	}
}

func TestTheTrialStageSaysAComposeErrorOnceNotInEveryRoundOfTheWait(t *testing.T) {
	s := newStage(t, "#!/bin/bash\necho 'the plan'\nexit 0\n") // the script is fine; the stack is not there
	out, _ := s.run(stageRun(t, "Stage 3"))
	if n := strings.Count(out, "the stack is not configured"); n > 3 {
		t.Errorf("the compose error was printed %d times:\n%s", n, out)
	}
	st := s.stages()
	if !strings.Contains(st, "3 install: BLOCKED: the Bridge is not healthy after the script (no container)") || !strings.Contains(st, "the stack is not configured") {
		t.Errorf("the blocked line does not say it:\n%s", st)
	}
}

func TestTheTrialUpgradeStageBlocksWithTheScriptsLastLineToo(t *testing.T) {
	s := newStage(t, "#!/bin/bash\necho 'the upgrade plan'\necho 'first-install: STOPPED at the step: the parts of v0.0.2 (status 1).' >&2\nexit 1\n")
	// the stage wants the install done, the way directory, and a compose that answers; give it what it reads before the script
	if err := os.WriteFile(filepath.Join(s.trial, "stages"), []byte("3 install: ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	way := filepath.Join(s.trial, "way")
	if err := os.MkdirAll(way, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(way, "first-install.sh"), []byte("#!/bin/bash\necho 'the upgrade plan'\necho 'first-install: STOPPED at the step: the parts of v0.0.2 (status 1).' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(way, ".env"), []byte("CIRAK_APPS=/x/apps\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// docker: compose ps -q answers an id, `cp` writes a tar of one file, build/tag/push/inspect answer
	if err := os.WriteFile(filepath.Join(s.bin, "docker"), []byte(`#!/bin/sh
case "$1" in
compose) [ "$2" = ps ] && true; case "$*" in *"ps -q"*) echo cid;; esac; exit 0;;
cp) d="$(mktemp -d)"; echo x > "$d/f"; tar -C "$d" -cf - f; exit 0;;
image) echo "ghcr.io/x/cirak@sha256:`+strings.Repeat("c", 64)+`"; exit 0;;
esac
exit 0
`), 0o755); err != nil {
		t.Fatal(err)
	}
	s.env = append(s.env, "RUNTIME_IMAGE=r@sha256:"+strings.Repeat("d", 64))
	out, _ := s.run(stageRun(t, "Stage 8"))
	if st := s.stages(); !strings.Contains(st, "8 upgrade: BLOCKED: the script stopped: first-install: STOPPED at the step: the parts of v0.0.2") || strings.Contains(st, "8 upgrade: ok") {
		t.Errorf("the upgrade stage did not block with the script's last line:\nstages: %q\nout: %s", st, out)
	}
}
