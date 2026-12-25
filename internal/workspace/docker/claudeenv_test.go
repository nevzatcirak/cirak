package docker

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
)

// D97 item 2 (#1528 DQ-6, task #1585): the environment of a Claude run in a container is a closed allowlist. HOME and CLAUDE_CONFIG_DIR are the container's own, PATH is the
// image's (the host's never reaches the exec), a value that only means something on the host is dropped, a fixed switch keeps only its fixed value, and any name nobody
// classified refuses the run before an exec exists.

// hostSpec is the Spec a single-user host run would carry, as claudecode.ScrubEnv builds it, with the host's own HOME and PATH.
func (r *execRig) hostSpec(t *testing.T, extra ...string) runner.Spec {
	t.Helper()
	env, err := claudecode.ScrubEnv(nil, claudecode.EnvConfig{Home: "/home/hostuser", Lang: "C.UTF-8", SingleUser: true})
	if err != nil {
		t.Fatal(err)
	}
	s := r.spec()
	s.Env = append(env, extra...)
	return s
}

func (r *execRig) runOnce(t *testing.T, s runner.Spec) (map[string]any, error) {
	t.Helper()
	c, err := r.spawner(t).Start(s)
	if err != nil {
		return nil, err
	}
	_ = c.CloseStdin()
	waitExit(t, c, 20*time.Second)
	b := r.execBodies()
	if len(b) != 1 {
		t.Fatalf("exec bodies %d, want 1", len(b))
	}
	return b[0], nil
}

func TestAContainerRunGetsTheContainersOwnHomeAndConfigDirAndNoHostPath(t *testing.T) {
	r := newExecRig(t, nil)
	body, err := r.runOnce(t, r.hostSpec(t))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	want := []string{"HOME=/home/ws", "LANG=C.UTF-8", "TERM=dumb", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1",
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING=1", "CLAUDE_CONFIG_DIR=/home/ws/.claude"}
	if got := strs(body["Env"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("exec Env\n got %q\nwant %q", got, want)
	}
	for _, rq := range r.d.Reqs {
		for _, bad := range []string{"/home/hostuser", claudecode.DefaultChildPath, `"PATH=`} {
			if strings.Contains(string(rq.Body), bad) {
				t.Errorf("%s %s carries %q", rq.Method, rq.Path, bad)
			}
		}
	}
}

func TestAHostCanaryVariableNeverReachesTheExecBody(t *testing.T) {
	r := newExecRig(t, nil)
	sp := r.spawner(t)
	for _, extra := range []string{"CIRAK_HOST_CANARY=w7canary", "SSH_AUTH_SOCK=/run/user/1000/w7canary", "ANTHROPIC_API_KEY=w7canary", "LD_PRELOAD=/tmp/w7canary.so", "HTTPS_PROXY=http://w7canary"} {
		if _, err := sp.Start(r.hostSpec(t, extra)); err == nil {
			t.Errorf("%s: started", extra)
		}
	}
	if n := len(r.execBodies()); n != 0 {
		t.Fatalf("%d execs for refused environments", n)
	}
	for _, rq := range r.d.Reqs {
		if strings.Contains(string(rq.Body), "w7canary") {
			t.Fatalf("the canary reached the daemon: %s %s", rq.Method, rq.Path)
		}
	}
}

// A worker run's Bridge-derived values are host paths: they are dropped, never passed (the container's defaults apply; HP2 binds the git identity).
func TestHostOnlyPathsAreDroppedNotPassed(t *testing.T) {
	r := newExecRig(t, nil)
	s := r.hostSpec(t, "GOCACHE=/srv/w/.cache/go-build", "GOMODCACHE=/srv/w/.cache/go-mod", "TMPDIR=/tmp/cw-w", "GOTMPDIR=/tmp/cw-w", "GH_CONFIG_DIR=/srv/gh/w", "GIT_CONFIG_GLOBAL=/srv/gh/w/gitconfig")
	body, err := r.runOnce(t, s)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	for _, kv := range strs(body["Env"]) {
		for _, k := range []string{"GOCACHE=", "GOMODCACHE=", "TMPDIR=", "GOTMPDIR=", "GH_CONFIG_DIR=", "GIT_CONFIG_GLOBAL="} {
			if strings.HasPrefix(kv, k) {
				t.Errorf("the host value %q reached the exec", kv)
			}
		}
	}
}

func TestAFixedVariableWithAnotherValueIsRefused(t *testing.T) {
	r := newExecRig(t, nil)
	sp := r.spawner(t)
	for name, mod := range map[string]func([]string) []string{
		"DISABLE_UPDATES=0": func(e []string) []string { return replaceEnv(e, "DISABLE_UPDATES=0") },
		"TERM=xterm":        func(e []string) []string { return replaceEnv(e, "TERM=xterm") },
		"LANG with a space": func(e []string) []string { return replaceEnv(e, "LANG=C UTF-8") },
		"an empty LANG":     func(e []string) []string { return replaceEnv(e, "LANG=") },
		"the switch empty":  func(e []string) []string { return replaceEnv(e, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=") },
		"a second HOME":     func(e []string) []string { return append(e, "HOME=/home/ws") },
	} {
		s := r.hostSpec(t)
		s.Env = mod(s.Env)
		if _, err := sp.Start(s); err == nil {
			t.Errorf("%s: started", name)
		}
	}
	if n := len(r.execBodies()); n != 0 {
		t.Fatalf("%d execs for refused environments", n)
	}
}

func replaceEnv(env []string, kv string) []string {
	k, _, _ := strings.Cut(kv, "=")
	out := append([]string(nil), env...)
	for i, e := range out {
		if strings.HasPrefix(e, k+"=") {
			out[i] = kv
		}
	}
	return out
}

// The test fails when the runner gains a variable nobody classified: every "NAME=" literal of the Claude adapter's sources, and every name claudecode.ScrubEnv
// emits for each run kind, has a rule here.
func TestEveryVariableTheRunnerCanSetIsClassified(t *testing.T) {
	names := map[string]bool{}
	lit := regexp.MustCompile(`"([A-Z][A-Z0-9_]{2,})=`)
	for _, dir := range []string{"../../adapters/claudecode", "../../adapters/claudecode/runner", "../../claudewire"} {
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range ents {
			if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range lit.FindAllStringSubmatch(string(b), -1) {
				names[m[1]] = true
			}
		}
	}
	w := &claudecode.WorkerEnv{Dir: "/srv/w", TmpDir: "/tmp/cw-w", GHDir: "/srv/gh/w", ConfigDir: "/srv/cfg/w"}
	wa := *w
	wa.AccountExtensions = true
	for _, c := range []claudecode.EnvConfig{
		{Home: "/home/u", Lang: "C.UTF-8"},
		{Home: "/home/u", Lang: "C.UTF-8", SingleUser: true},
		{Home: "/home/u", Lang: "C.UTF-8", Worker: w},
		{Home: "/home/u", Lang: "C.UTF-8", Worker: &wa},
		{Home: "/home/u", Lang: "C.UTF-8", SingleUser: true, CreateConfigDir: "/srv/cfg/w"},
		{Home: "/home/u", Lang: "C.UTF-8", SingleUser: true, CreateConfigDir: "/srv/cfg/w", CreateAccountExtensions: true},
	} {
		env, err := claudecode.ScrubEnv(nil, c)
		if err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		for _, kv := range env {
			k, _, _ := strings.Cut(kv, "=")
			names[k] = true
		}
	}
	if len(names) < 15 {
		t.Fatalf("only %d names found: the scan is broken", len(names))
	}
	var missing []string
	for n := range names {
		if _, ok := containerEnvRules[n]; !ok {
			missing = append(missing, n)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("variables of the runner with no rule for a container run: %v", missing)
	}
}

// The Bridge-pinned settings.json stays authoritative: a run in the container needs it as pinned on the host (the Bridge's, the workspace group's, 0640, a regular file)
// and mounted read-only at the container's own path, as the daemon reports it.
func TestTheSpawnerNeedsThePinnedSettingsMountedReadOnly(t *testing.T) {
	r := newExecRig(t, nil)
	if _, err := r.p.ClaudeSpawner(wsA); err != nil {
		t.Fatalf("as pinned: %v", err)
	}
	path := filepath.Join(r.dir, string(wsA), "claude", "settings.json")
	orig := r.fs.files[path]
	for name, fi := range map[string]FileInfo{
		"group-writable":                   {Mode: 0o660, UID: orig.UID, GID: orig.GID},
		"another owner":                    {Mode: 0o640, UID: orig.UID + 1, GID: orig.GID},
		"a link":                           {Mode: os.ModeSymlink | 0o777, UID: orig.UID, GID: orig.GID},
		"the primary group":                {Mode: 0o640, UID: orig.UID, GID: orig.GID + 7},
		"a directory":                      {Mode: os.ModeDir | 0o750, UID: orig.UID, GID: orig.GID},
		"a link with the pinned mode":      {Mode: os.ModeSymlink | 0o640, UID: orig.UID, GID: orig.GID},
		"a directory with the pinned mode": {Mode: os.ModeDir | 0o640, UID: orig.UID, GID: orig.GID},
	} {
		r.fs.files[path] = fi
		if _, err := r.p.ClaudeSpawner(wsA); err == nil {
			t.Errorf("settings.json %s: a spawner", name)
		}
	}
	delete(r.fs.files, path)
	if _, err := r.p.ClaudeSpawner(wsA); err == nil {
		t.Error("settings.json gone: a spawner")
	}
	r.fs.files[path] = orig
	// the container: the settings mount writable, or gone, refuses
	setMount := func(f func(m map[string]any) bool) {
		r.d.Mu.Lock()
		defer r.d.Mu.Unlock()
		hc := r.d.Containers[ContainerName(wsA)].Body["HostConfig"].(map[string]any)
		ms := hc["Mounts"].([]any)
		var out []any
		for _, m := range ms {
			if f(m.(map[string]any)) {
				out = append(out, m)
			}
		}
		hc["Mounts"] = out
	}
	setMount(func(m map[string]any) bool {
		if m["Target"] == containerClaude+"/settings.json" {
			m["ReadOnly"] = false
		}
		return true
	})
	if _, err := r.p.ClaudeSpawner(wsA); err == nil {
		t.Error("a writable settings mount: a spawner")
	}
	setMount(func(m map[string]any) bool {
		if m["Target"] == containerClaude+"/settings.json" {
			m["ReadOnly"], m["Source"] = true, filepath.Join(r.dir, "elsewhere.json")
		}
		return true
	})
	if _, err := r.p.ClaudeSpawner(wsA); err == nil {
		t.Error("a settings mount of another file: a spawner")
	}
	setMount(func(m map[string]any) bool { return m["Target"] != containerClaude+"/settings.json" })
	if _, err := r.p.ClaudeSpawner(wsA); err == nil {
		t.Error("no settings mount: a spawner")
	}
}
