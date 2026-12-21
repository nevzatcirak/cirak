package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// D85 item 2: `cirak worker add|remove` on a fake host: real files in a temporary tree, fake git, fake status commands, a fake config
// check, doctor and service manager. Nothing here runs git, gh, claude or systemd.

type wkHost struct {
	t                                 *testing.T
	base, home, lifecycle, lcFile, cf string
	state                             string
	out, errOut                       bytes.Buffer
	stdin                             io.Reader
	// fake git
	gitCalls   []string
	cloneFails int
	origins    map[string]string
	// fake identities
	globalName, globalEmail string
	// fake logins: loggedIn flips when the operator presses Enter (loginOnEnter)
	loggedIn, loginOnEnter bool
	// claudeLoggedIn: only the Claude login passes before Enter
	claudeLoggedIn bool
	// fake check, doctor, restart
	checkRefuses  bool
	checks        int
	doctorRefuses int
	doctors       int
	restarts      int
	restartErr    error // the fake restart fails with it (P3 roll-up #1393)
	elsewhere     []string
	// WORKER-ADD-LINKS (#1448): the fake poll sleep and the fake gh api check
	sleeps      []time.Duration
	cancelAfter int  // the sleep reports an interrupt after this many calls (0: never)
	apiOK       bool // `gh api repos/<r>` under the source worker's GH_CONFIG_DIR exits 0
	apiEnvs     []string
	// F1449-FIX-D (#1464): a clock the fake sleep advances, the cost of one status check, per-command status counts, an api check that fails under one directory,
	// and what the fake restart prints
	elapsed       time.Duration
	checkCost     time.Duration
	statusCalls   map[string]int
	apiFailDir    string
	restartWrites string
}

func newWKHost(t *testing.T) *wkHost {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &wkHost{t: t, base: base, home: filepath.Join(base, "home"), lifecycle: filepath.Join(base, "srv", "workers"),
		lcFile: filepath.Join(base, "etc", "lifecycle.json"), state: filepath.Join(base, "state"), origins: map[string]string{},
		globalName: "Maintainer", globalEmail: "maintainer@example.com"}
	for _, d := range []string{h.home, h.lifecycle, filepath.Join(base, "etc"), filepath.Join(h.home, ".config", "cirak"), h.state} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h.writeFile(h.lcFile, fmt.Sprintf(`{"roots":[{"path":%q,"modes":["create"],"max_depth":1}]}`, h.lifecycle))
	h.cf = filepath.Join(h.home, ".config", "cirak", "config.json")
	h.writeFile(h.cf, `{"harness":{"claude":{"mode":"single_user"}}}`+"\n")
	return h
}

func (h *wkHost) writeFile(path, body string) {
	h.t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

// fileRoots reads harness.claude.worker_roots of the config file: the fake effective value follows the file, as a real load does.
func (h *wkHost) fileRoots() []string {
	data, err := os.ReadFile(h.cf)
	if err != nil {
		h.t.Fatal(err)
	}
	var m struct {
		Harness struct {
			Claude struct {
				WorkerRoots  []string `json:"worker_roots"`
				WorkerEgress []string `json:"worker_egress"`
			} `json:"claude"`
		} `json:"harness"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		h.t.Fatal(err)
	}
	return m.Harness.Claude.WorkerRoots
}

type enterReader struct {
	h    *wkHost
	text string
	done bool
}

func (r *enterReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	if r.h.loginOnEnter {
		r.h.loggedIn = true
	}
	return copy(p, r.text), nil
}

func (h *wkHost) deps() workerDeps {
	sys := map[string]string{"XDG_STATE_HOME": h.state, "PATH": "/usr/bin:/bin"}
	stdin := h.stdin
	if stdin == nil {
		stdin = &enterReader{h: h, text: "\n"}
	}
	return workerDeps{
		sys:    func(k string) string { return sys[k] },
		home:   func() (string, error) { return h.home, nil },
		uid:    os.Getuid(),
		stdin:  stdin,
		stdout: &h.out, stderr: &h.errOut,
		now:    func() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC).Add(h.elapsed) },
		random: bytes.NewReader(bytes.Repeat([]byte{7}, 4096)),
		load: func(string) (workerConfigView, error) {
			roots := strings.Join(h.fileRoots(), ":")
			env := map[string]string{"CIRAK_CLAUDE_MODE": "single_user", "CIRAK_LIFECYCLE_CONFIG": h.lcFile, "CIRAK_CLAUDE_WORKER_ROOTS": roots}
			return workerConfigView{path: h.cf, get: func(k string) string { return env[k] }, elsewhere: h.elsewhere}, nil
		},
		git: func(_ context.Context, dir string, env []string, args ...string) (string, error) {
			h.gitCalls = append(h.gitCalls, strings.Join(args, " "))
			switch {
			case args[0] == "clone":
				if h.cloneFails > 0 {
					h.cloneFails--
					return "", errors.New("git clone: could not read Username")
				}
				root := args[len(args)-1]
				if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
					return "", err
				}
				h.origins[root] = args[len(args)-2]
				return "", nil
			case args[0] == "config" && args[1] == "--local":
				if o, ok := h.origins[dir]; ok {
					return o + "\n", nil
				}
				return "", errors.New("exit status 1")
			case args[0] == "config" && args[1] == "--file":
				f, err := os.OpenFile(args[2], os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					return "", err
				}
				defer f.Close()
				_, err = fmt.Fprintf(f, "# %s = %s\n", args[3], args[4])
				return "", err
			}
			return "", fmt.Errorf("unexpected git %v", args)
		},
		gitGet: func(file, key string) string {
			if file == "" {
				return map[string]string{"user.name": h.globalName, "user.email": h.globalEmail}[key]
			}
			data, err := os.ReadFile(file)
			if err != nil {
				return ""
			}
			short := strings.TrimPrefix(key, "user.")
			for _, l := range strings.Split(string(data), "\n") {
				l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "# user."))
				if v, ok := strings.CutPrefix(l, short+" = "); ok {
					return v
				}
			}
			return ""
		},
		sleep: func(_ context.Context, dt time.Duration) bool {
			h.sleeps = append(h.sleeps, dt)
			h.elapsed += dt
			if h.cancelAfter > 0 && len(h.sleeps) >= h.cancelAfter {
				return false
			}
			if h.loginOnEnter {
				h.loggedIn = true // the login appears while the poll waits
			}
			return true
		},
		status: func(_ context.Context, env []string, argv ...string) int {
			if h.statusCalls == nil {
				h.statusCalls = map[string]int{}
			}
			h.statusCalls[argv[0]]++
			h.elapsed += h.checkCost
			ghDir := ""
			for _, e := range env {
				if v, ok := strings.CutPrefix(e, "GH_CONFIG_DIR="); ok {
					ghDir = v
				}
			}
			if argv[0] == "gh" && len(argv) > 1 && argv[1] == "api" {
				h.apiEnvs = append(h.apiEnvs, ghDir+"|"+strings.Join(argv[1:], " "))
				if h.apiFailDir != "" && strings.Contains(ghDir, h.apiFailDir) {
					return 1
				}
				if h.apiOK {
					return 0
				}
				return 1
			}
			if argv[0] == "gh" && ghDir != "" {
				if b, err := os.ReadFile(filepath.Join(ghDir, "hosts.yml")); err == nil && !strings.Contains(string(b), "STALE") {
					return 0 // a hosts.yml is the fake's proof of a login (a STALE one is a login that no longer works)
				}
			}
			if h.loggedIn || (h.claudeLoggedIn && argv[0] == "claude") {
				return 0
			}
			return 1
		},
		check: func(rep *report, _ string) {
			h.checks++
			if h.checkRefuses {
				rep.refuse("fake check refusal")
			}
		},
		doctor: func(string, io.Writer) int { h.doctors++; return h.doctorRefuses },
		restart: func(_ string, stdout, _ io.Writer) error {
			h.restarts++
			if h.restartWrites != "" {
				fmt.Fprint(stdout, h.restartWrites)
			}
			return h.restartErr
		},
	}
}

func (h *wkHost) run(args ...string) int {
	h.out.Reset()
	h.errOut.Reset()
	return runWorker(args, h.deps())
}

func (h *wkHost) backups() []string {
	m, _ := filepath.Glob(h.cf + ".bak-*")
	return m
}

func wkMode(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestWorkerAddHappyPath(t *testing.T) {
	h := newWKHost(t)
	h.loginOnEnter = true
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, h.out.String(), h.errOut.String())
	}
	out := h.out.String()
	root := filepath.Join(h.lifecycle, "b")
	gh := filepath.Join(h.lifecycle, ".gh", "b")
	cfg := filepath.Join(h.state, "cirak", "claude-worker", "b")
	for _, d := range []string{filepath.Join(h.state, "cirak", "claude-worker"), cfg, filepath.Join(h.lifecycle, ".gh"), gh} {
		if m := wkMode(t, d); m != 0o700 {
			t.Errorf("%s mode %04o, want 0700", d, m)
		}
	}
	gc := filepath.Join(gh, "gitconfig")
	if m := wkMode(t, gc); m != 0o600 {
		t.Errorf("gitconfig mode %04o", m)
	}
	data, _ := os.ReadFile(gc)
	for _, want := range []string{"name = Cirak Worker", "email = nevzatcirak@users.noreply.github.com", "helper = !gh auth git-credential"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("gitconfig lacks %q:\n%s", want, data)
		}
	}
	if got := h.fileRoots(); len(got) != 1 || got[0] != root {
		t.Errorf("worker_roots %v", got)
	}
	cfgData, _ := os.ReadFile(h.cf)
	if !strings.Contains(string(cfgData), `"proxy.golang.org"`) || !strings.Contains(string(cfgData), `"mode": "single_user"`) {
		t.Errorf("config lost a key or lacks the default egress:\n%s", cfgData)
	}
	if m := wkMode(t, h.cf); m != 0o600 {
		t.Errorf("config mode %04o", m)
	}
	if len(h.backups()) != 1 || h.checks != 1 || h.doctors != 1 || h.restarts != 1 {
		t.Errorf("backups %v checks %d doctors %d restarts %d", h.backups(), h.checks, h.doctors, h.restarts)
	}
	for _, want := range []string{
		"cloned https://github.com/nevzatcirak/cirak.git into " + root,
		"CLAUDE_CONFIG_DIR=" + shq(cfg) + " 'claude' auth login",
		"GH_CONFIG_DIR=" + shq(gh) + " gh auth login --hostname github.com --git-protocol https --insecure-storage --with-token < TOKEN_FILE",
		"waiting for the logins",
		"restarted the Bridge",
		"cirak claude extensions approve b",
		"set harness.claude.worker_egress to the recommended",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "FAILED") {
		t.Errorf("a step failed:\n%s", out)
	}
}

func TestWorkerAddRerunIsANoOp(t *testing.T) {
	h := newWKHost(t)
	h.loggedIn = true
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 0 {
		t.Fatalf("first run %d\n%s", code, h.out.String())
	}
	before, _ := os.ReadFile(h.cf)
	gc := filepath.Join(h.lifecycle, ".gh", "b", "gitconfig")
	gcBefore, _ := os.ReadFile(gc)
	h.gitCalls = nil
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 0 {
		t.Fatalf("rerun %d\n%s", code, h.out.String())
	}
	after, _ := os.ReadFile(h.cf)
	gcAfter, _ := os.ReadFile(gc)
	if !bytes.Equal(before, after) || !bytes.Equal(gcBefore, gcAfter) || len(h.backups()) != 1 || h.restarts != 1 || h.checks != 1 {
		t.Errorf("the rerun changed something: backups %v restarts %d checks %d", h.backups(), h.restarts, h.checks)
	}
	for _, c := range h.gitCalls {
		if strings.HasPrefix(c, "clone") || strings.HasPrefix(c, "config --file") {
			t.Errorf("the rerun ran git %s", c)
		}
	}
	out := h.out.String()
	for _, want := range []string{"is already a clone of", "already holds the change; not written", "restart: the config did not change", "(kept as it is)"} {
		if !strings.Contains(out, want) {
			t.Errorf("rerun output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "done ") || strings.Contains(out, "Press Enter") {
		t.Errorf("the rerun did or asked something:\n%s", out)
	}
}

func TestWorkerAddRefusesABadNameOrRepository(t *testing.T) {
	for _, args := range [][]string{
		{"add", "B", "--repo", "o/r"}, {"add", "toolong12", "--repo", "o/r"}, {"add", "a-b", "--repo", "o/r"}, {"add", "", "--repo", "o/r"},
		{"add", "b", "--repo", "o"}, {"add", "b", "--repo", "o/r/x"}, {"add", "b", "--repo", "-o/r"}, {"add", "b", "--repo", "o/.."},
		{"add", "b"}, {"add", "b", "--repo", "o/r", "extra"}, {"rename", "b"}, {"add", "b", "--repo", "o/r", "--git-email", "nope"},
	} {
		h := newWKHost(t)
		if code := h.run(args...); code != 2 {
			t.Errorf("%v: code %d, want 2\n%s", args, code, h.out.String())
		}
		if entries, _ := os.ReadDir(h.lifecycle); len(entries) != 0 {
			t.Errorf("%v created %v", args, entries)
		}
		if _, err := os.Stat(filepath.Join(h.state, "cirak")); err == nil {
			t.Errorf("%v created the state directory", args)
		}
	}
}

func TestWorkerAddRefusesAnExistingRootWithOtherContent(t *testing.T) {
	for name, setup := range map[string]func(h *wkHost, root string){
		"a file in it":       func(h *wkHost, root string) { h.writeFile(filepath.Join(root, "notes"), "x") },
		"another clone":      func(h *wkHost, root string) { h.origins[root] = "https://github.com/other/repo.git" },
		"a file at the root": nil,
	} {
		h := newWKHost(t)
		root := filepath.Join(h.lifecycle, "b")
		if setup == nil {
			h.writeFile(root, "x")
		} else {
			if err := os.Mkdir(root, 0o755); err != nil {
				t.Fatal(err)
			}
			h.writeFile(filepath.Join(root, "README"), "x")
			setup(h, root)
		}
		if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 {
			t.Errorf("%s: code %d\n%s", name, code, h.out.String())
		}
		if !strings.Contains(h.out.String(), "refusing") {
			t.Errorf("%s: no refusal:\n%s", name, h.out.String())
		}
		if _, err := os.Stat(filepath.Join(h.lifecycle, ".gh")); err == nil {
			t.Errorf("%s: directories were created after the refusal", name)
		}
		if len(h.fileRoots()) != 0 || h.restarts != 0 {
			t.Errorf("%s: the config changed or the Bridge restarted", name)
		}
	}
}

func TestWorkerAddAcceptsAnExistingCloneOfTheSameRepository(t *testing.T) {
	h := newWKHost(t)
	h.loggedIn = true
	root := filepath.Join(h.lifecycle, "b")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.origins[root] = "git@github.com:NevzatCirak/cirak"
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak.git"); code != 0 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	for _, c := range h.gitCalls {
		if strings.HasPrefix(c, "clone") {
			t.Errorf("cloned again: %s", c)
		}
	}
}

func TestWorkerAddARefusedDoctorDoesNotRestart(t *testing.T) {
	h := newWKHost(t)
	h.loggedIn = true
	h.doctorRefuses = 2
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	if h.restarts != 0 || h.doctors != 1 {
		t.Errorf("restarts %d doctors %d", h.restarts, h.doctors)
	}
	if !strings.Contains(h.out.String(), "the doctor refused 2 worker check(s): the Bridge was not restarted") {
		t.Errorf("output:\n%s", h.out.String())
	}
	if !strings.Contains(h.out.String(), "the config is already written: after the fix run cirak restart") {
		t.Errorf("the refusal does not say the config is written:\n%s", h.out.String())
	}
	// the rerun after the fix stays a no-op for the config and names the restart a stopped run still owes
	h.doctorRefuses = 0
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 0 || h.restarts != 0 || !strings.Contains(h.out.String(), "if an earlier run stopped before its restart, run cirak restart") {
		t.Errorf("rerun after the fix: code %d restarts %d\n%s", code, h.restarts, h.out.String())
	}
}

func TestWorkerAddNoRestart(t *testing.T) {
	h := newWKHost(t)
	h.loggedIn = true
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak", "--no-restart"); code != 0 || h.restarts != 0 {
		t.Fatalf("code %d restarts %d", code, h.restarts)
	}
	if !strings.Contains(h.out.String(), "restart (--no-restart)") {
		t.Errorf("output:\n%s", h.out.String())
	}
}

func TestWorkerAddKeepsABackupAndRestoresARefusedConfig(t *testing.T) {
	h := newWKHost(t)
	h.loggedIn = true
	h.writeFile(h.cf, `{"harness":{"claude":{"mode":"single_user","worker_egress":["github.com"]}},"server":{"listen":"127.0.0.1:9000"}}`+"\n")
	old, _ := os.ReadFile(h.cf)
	h.checkRefuses = true
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	now, _ := os.ReadFile(h.cf)
	if !bytes.Equal(old, now) {
		t.Errorf("a refused config was not restored:\n%s", now)
	}
	b := h.backups()
	if len(b) != 1 {
		t.Fatalf("backups %v", b)
	}
	if bk, _ := os.ReadFile(b[0]); !bytes.Equal(bk, old) || wkMode(t, b[0]) != 0o600 {
		t.Errorf("the backup is not the old file with mode 0600")
	}
	if h.doctors != 0 || h.restarts != 0 {
		t.Errorf("doctor or restart ran after a refused config")
	}
	// a passing check keeps the other keys and the egress already set
	h.checkRefuses = false
	h.now(t, func() {
		if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 0 {
			t.Fatalf("code %d\n%s", code, h.out.String())
		}
	})
	data, _ := os.ReadFile(h.cf)
	if !strings.Contains(string(data), `"listen": "127.0.0.1:9000"`) || strings.Contains(string(data), "proxy.golang.org") || !strings.Contains(h.out.String(), "kept harness.claude.worker_egress") {
		t.Errorf("another key changed:\n%s\n%s", data, h.out.String())
	}
}

// now runs f after moving the backup stamp: two backups in one second would collide.
func (h *wkHost) now(t *testing.T, f func()) {
	t.Helper()
	for _, b := range h.backups() {
		if err := os.Rename(b, b+".old"); err != nil {
			t.Fatal(err)
		}
	}
	f()
}

func TestWorkerAddClonesAPrivateRepositoryAfterTheLogin(t *testing.T) {
	h := newWKHost(t)
	h.loginOnEnter = true
	h.cloneFails = 1
	if code := h.run("add", "b", "--repo", "nevzatcirak/private"); code != 0 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	out := h.out.String()
	pending := strings.Index(out, "retried after the gh login")
	enter := strings.Index(out, "waiting for the logins")
	cloned := strings.Index(out, "cloned https://github.com/nevzatcirak/private.git")
	if pending < 0 || enter < pending || cloned < enter {
		t.Errorf("the clone was not retried after the login:\n%s", out)
	}
}

func TestWorkerAddStopsWhenTheLoginIsNotDone(t *testing.T) {
	h := newWKHost(t)
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	if len(h.fileRoots()) != 0 || h.restarts != 0 || h.doctors != 0 {
		t.Errorf("went on after a missing login")
	}
	if !strings.Contains(h.out.String(), "FAILED   worker b is not logged in to Claude") {
		t.Errorf("output:\n%s", h.out.String())
	}
}

func TestWorkerAddNoWaitGoesOnWithThePendingLogin(t *testing.T) {
	h := newWKHost(t)
	h.stdin = strings.NewReader("") // nothing is read
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak", "--no-wait"); code != 0 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	out := h.out.String()
	if strings.Contains(out, "waiting for the logins") || len(h.sleeps) != 0 || !strings.Contains(out, "pending  worker b is not logged in to GitHub") || h.restarts != 1 {
		t.Errorf("output:\n%s", out)
	}
}

func TestWorkerAddRefusesTheMaintainersIdentity(t *testing.T) {
	h := newWKHost(t)
	h.loggedIn = true
	h.globalEmail = "nevzatcirak@users.noreply.github.com"
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	if !strings.Contains(h.out.String(), "equals the service user's own git identity") {
		t.Errorf("output:\n%s", h.out.String())
	}
	if _, err := os.Stat(filepath.Join(h.lifecycle, ".gh", "b", "gitconfig")); err == nil {
		t.Errorf("the gitconfig was written")
	}
	// an existing gitconfig that names the maintainer is refused too, and a missing key is set
	h.globalEmail = "maintainer@example.com"
	h.writeFile(filepath.Join(h.lifecycle, ".gh", "b", "gitconfig"), "[user]\n\tname = Maintainer\n")
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 || !strings.Contains(h.out.String(), "set user.email of") {
		t.Errorf("code %d\n%s", code, h.out.String())
	}
}

func TestWorkerAddRefusesAWideOrForeignDirectory(t *testing.T) {
	h := newWKHost(t)
	h.loggedIn = true
	gh := filepath.Join(h.lifecycle, ".gh")
	if err := os.Mkdir(gh, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(gh, 0o755); err != nil {
		t.Fatal(err)
	}
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 || !strings.Contains(h.out.String(), "is mode 0755, not 0700") {
		t.Errorf("code %d\n%s", code, h.out.String())
	}
	if m := wkMode(t, gh); m != 0o755 {
		t.Errorf("a directory it did not make was changed to %04o", m)
	}
	if err := os.Remove(gh); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(h.home, gh); err != nil {
		t.Fatal(err)
	}
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 || !strings.Contains(h.out.String(), "is not a real directory") {
		t.Errorf("symlink: code %d\n%s", code, h.out.String())
	}
}

func TestWorkerAddRefusesAKeySetElsewhereOrAWrongMode(t *testing.T) {
	h := newWKHost(t)
	h.elsewhere = []string{"harness.claude.worker_roots"}
	if code := h.run("add", "b", "--repo", "o/r"); code != 1 || !strings.Contains(h.out.String(), "comes from a flag or the environment") {
		t.Errorf("code %d\n%s", code, h.out.String())
	}
	h = newWKHost(t)
	h.writeFile(h.cf, `{"harness":{"claude":{"mode":"two_user"}}}`)
	d := h.deps()
	d.load = func(string) (workerConfigView, error) {
		return workerConfigView{path: h.cf, get: func(k string) string { return map[string]string{"CIRAK_CLAUDE_MODE": "two_user"}[k] }}, nil
	}
	if code := runWorker([]string{"add", "b", "--repo", "o/r"}, d); code != 1 || !strings.Contains(h.out.String(), "not single_user") {
		t.Errorf("code %d\n%s", code, h.out.String())
	}
}

func TestWorkerLifecycleRoot(t *testing.T) {
	h := newWKHost(t)
	other := filepath.Join(h.base, "srv", "other")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	h.writeFile(h.lcFile, fmt.Sprintf(`{"roots":[{"path":%q,"modes":["create"]},{"path":%q,"modes":["create"]}]}`, h.lifecycle, other))
	get := func(roots string) func(string) string {
		return func(k string) string {
			return map[string]string{"CIRAK_LIFECYCLE_CONFIG": h.lcFile, "CIRAK_CLAUDE_WORKER_ROOTS": roots}[k]
		}
	}
	uid := os.Getuid()
	if _, err := workerLifecycleRoot("", get(""), uid); err == nil || !strings.Contains(err.Error(), "more than one lifecycle root") {
		t.Errorf("two roots, no flag: %v", err)
	}
	if lc, err := workerLifecycleRoot(other, get(""), uid); err != nil || lc != other {
		t.Errorf("flag: %q %v", lc, err)
	}
	if lc, err := workerLifecycleRoot("", get(filepath.Join(h.lifecycle, "a")), uid); err != nil || lc != h.lifecycle {
		t.Errorf("from the worker roots: %q %v", lc, err)
	}
	if _, err := workerLifecycleRoot(other, get(filepath.Join(h.lifecycle, "a")), uid); err == nil || !strings.Contains(err.Error(), "not the parent") {
		t.Errorf("a flag against the worker roots: %v", err)
	}
	if _, err := workerLifecycleRoot(h.home, get(""), uid); err == nil || !strings.Contains(err.Error(), "is not a lifecycle root") {
		t.Errorf("not a lifecycle root: %v", err)
	}
	if _, err := workerLifecycleRoot("rel", get(""), uid); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("relative: %v", err)
	}
	if _, err := workerLifecycleRoot("", func(string) string { return "" }, uid); err == nil || !strings.Contains(err.Error(), "lifecycle.config_file") {
		t.Errorf("no lifecycle: %v", err)
	}
}

func TestSameGitHubRepo(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"https://github.com/o/r.git", "https://github.com/o/r.git", true},
		{"git@github.com:O/R", "https://github.com/o/r.git", true},
		{"ssh://git@github.com/o/r/", "https://github.com/o/r", true},
		{"https://github.com/o/r2.git", "https://github.com/o/r.git", false},
		{"https://gitlab.com/o/r.git", "https://github.com/o/r.git", false},
		{"", "", false},
	} {
		if got := sameGitHubRepo(c.a, c.b); got != c.want {
			t.Errorf("%q vs %q: %v", c.a, c.b, got)
		}
	}
}

func TestWorkerRemoveIsTheConfigInverse(t *testing.T) {
	h := newWKHost(t)
	h.loggedIn = true
	for _, w := range []string{"a", "b"} {
		h.now(t, func() {
			if code := h.run("add", w, "--repo", "nevzatcirak/cirak"); code != 0 {
				t.Fatalf("add %s: %d\n%s", w, code, h.out.String())
			}
		})
	}
	h.restarts = 0
	h.now(t, func() {
		if code := h.run("remove", "a"); code != 0 {
			t.Fatalf("remove a: %d\n%s", code, h.out.String())
		}
	})
	if got := h.fileRoots(); len(got) != 1 || got[0] != filepath.Join(h.lifecycle, "b") || h.restarts != 1 {
		t.Errorf("roots %v restarts %d", got, h.restarts)
	}
	data, _ := os.ReadFile(h.cf)
	if !strings.Contains(string(data), "worker_egress") {
		t.Errorf("egress removed while a worker is left:\n%s", data)
	}
	for _, p := range []string{filepath.Join(h.lifecycle, "a", ".git"), filepath.Join(h.lifecycle, ".gh", "a", "gitconfig"), filepath.Join(h.state, "cirak", "claude-worker", "a")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("remove without --delete-files deleted %s", p)
		}
	}
	// the last worker takes the worker keys with it
	h.writeFile(h.cf, strings.Replace(string(data), `"mode": "single_user"`, `"mode": "single_user", "worker_account_extensions": true`, 1))
	h.now(t, func() {
		if code := h.run("remove", "b", "--no-restart"); code != 0 {
			t.Fatalf("remove b: %d\n%s", code, h.out.String())
		}
	})
	data, _ = os.ReadFile(h.cf)
	if strings.Contains(string(data), "worker_") || !strings.Contains(string(data), `"mode": "single_user"`) {
		t.Errorf("the worker keys stayed or another key went:\n%s", data)
	}
	if h.restarts != 1 || !strings.Contains(h.out.String(), "removed harness.claude.worker_egress") {
		t.Errorf("restarts %d\n%s", h.restarts, h.out.String())
	}
	// a rerun changes nothing
	if code := h.run("remove", "b"); code != 0 || !strings.Contains(h.out.String(), "is not in harness.claude.worker_roots") || h.restarts != 1 {
		t.Errorf("rerun: code %d restarts %d\n%s", code, h.restarts, h.out.String())
	}
}

func TestWorkerRemoveDeleteFilesAsksFirst(t *testing.T) {
	h := newWKHost(t)
	h.loggedIn = true
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 0 {
		t.Fatal(h.out.String())
	}
	root := filepath.Join(h.lifecycle, "b")
	gh := filepath.Join(h.lifecycle, ".gh", "b")
	cfg := filepath.Join(h.state, "cirak", "claude-worker", "b")
	h.stdin = strings.NewReader("yes\n")
	h.now(t, func() {
		if code := h.run("remove", "b", "--delete-files"); code != 1 {
			t.Errorf("unconfirmed: code %d", code)
		}
	})
	for _, p := range []string{root, gh, cfg} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("an unconfirmed --delete-files deleted %s", p)
		}
	}
	// the config entry is gone now; put it back to exercise the confirmed deletion
	h.writeFile(h.cf, fmt.Sprintf(`{"harness":{"claude":{"mode":"single_user","worker_roots":[%q]}}}`, root))
	h.stdin = strings.NewReader("b\n")
	h.now(t, func() {
		if code := h.run("remove", "b", "--delete-files"); code != 0 {
			t.Errorf("confirmed: code %d\n%s", code, h.out.String())
		}
	})
	for _, p := range []string{root, gh, cfg} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("a confirmed --delete-files kept %s", p)
		}
	}
	if _, err := os.Stat(filepath.Join(h.lifecycle, ".gh")); err != nil {
		t.Errorf("the shared credential parent was deleted")
	}
}

func TestWorkerAddAsksOnlyForTheMissingLogin(t *testing.T) {
	h := newWKHost(t)
	h.claudeLoggedIn, h.loginOnEnter = true, true
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 0 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	out := h.out.String()
	if strings.Contains(out, "auth login   (or start") || !strings.Contains(out, "gh auth login --hostname github.com") || !strings.Contains(out, "waiting for the logins") {
		t.Errorf("only the GitHub login should be asked for:\n%s", out)
	}
}

func TestWorkerGitconfigNamesGhByAbsolutePathOnly(t *testing.T) {
	for gh, want := range map[string]string{"/usr/bin/gh": "helper = !/usr/bin/gh auth git-credential", "": "helper = !gh auth git-credential",
		"gh": "helper = !gh auth git-credential", "/opt/my gh/gh": "helper = !gh auth git-credential"} {
		if got := string(workerGitconfig("Cirak Worker", "w@example.com", gh)); !strings.Contains(got, want+"\n") || !strings.Contains(got, "\thelper =\n") {
			t.Errorf("%q:\n%s", gh, got)
		}
	}
}

// ---- P3 roll-up (#1393), review #1327 ----------------------------------------------------------------------------------------------------------------

// P3-1: a repository that is only ".git" is nothing once the suffix is trimmed: refused before any directory is made.
func TestWorkerAddRefusesARepositoryThatIsOnlyDotGit(t *testing.T) {
	for _, repo := range []string{"o/.git", "o/.GIT", "nevzatcirak/.git"} {
		h := newWKHost(t)
		if code := h.run("add", "b", "--repo", repo); code != 2 {
			t.Errorf("%s: code %d, want 2\n%s", repo, code, h.out.String())
		}
		if entries, _ := os.ReadDir(h.lifecycle); len(entries) != 0 {
			t.Errorf("%s created %v", repo, entries)
		}
		if len(h.gitCalls) != 0 {
			t.Errorf("%s ran git: %v", repo, h.gitCalls)
		}
	}
}

// P3-2: git finds a repository UPWARDS, so a non-empty directory inside another clone of the same repository answers with the parent's origin. A worker root counts as an
// existing clone only when it holds its own .git.
func TestWorkerAddRefusesANonEmptyRootThatIsNotItselfAClone(t *testing.T) {
	h := newWKHost(t)
	root := filepath.Join(h.lifecycle, "b")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	h.writeFile(filepath.Join(root, "notes"), "x")
	h.origins[root] = "https://github.com/nevzatcirak/cirak.git" // what git answers by discovering a parent's repository
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 || !strings.Contains(h.out.String(), "refusing") {
		t.Errorf("a plain directory with the parent's origin was accepted: code %d\n%s", code, h.out.String())
	}
	if _, err := os.Stat(filepath.Join(h.lifecycle, ".gh")); err == nil {
		t.Error("directories were created after the refusal")
	}
}

// P3-3: --delete-files goes on to delete the clone only when the Bridge was restarted (or --no-restart was chosen): a failed restart means the Bridge may still run in it.
func TestWorkerRemoveDeleteFilesDeletesNothingWhenTheRestartFailed(t *testing.T) {
	h := newWKHost(t)
	h.loggedIn = true
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 0 {
		t.Fatal(h.out.String())
	}
	root := filepath.Join(h.lifecycle, "b")
	gh := filepath.Join(h.lifecycle, ".gh", "b")
	cfg := filepath.Join(h.state, "cirak", "claude-worker", "b")
	h.writeFile(h.cf, fmt.Sprintf(`{"harness":{"claude":{"mode":"single_user","worker_roots":[%q]}}}`, root))
	h.restartErr = errors.New("systemctl: unit not found")
	h.stdin = strings.NewReader("b\n")
	h.now(t, func() {
		if code := h.run("remove", "b", "--delete-files"); code != 1 {
			t.Errorf("code %d, want 1\n%s", code, h.out.String())
		}
	})
	for _, p := range []string{root, gh, cfg} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("a failed restart still deleted %s", p)
		}
	}
	if !strings.Contains(h.out.String(), "restart") || !strings.Contains(h.out.String(), "not deleted") {
		t.Errorf("no explanation:\n%s", h.out.String())
	}
	// --no-restart is an explicit choice: the deletion goes on
	h.writeFile(h.cf, fmt.Sprintf(`{"harness":{"claude":{"mode":"single_user","worker_roots":[%q]}}}`, root))
	h.stdin = strings.NewReader("b\n")
	h.now(t, func() {
		if code := h.run("remove", "b", "--delete-files", "--no-restart"); code != 0 {
			t.Errorf("--no-restart: code %d\n%s", code, h.out.String())
		}
	})
	if _, err := os.Stat(root); err == nil {
		t.Error("--no-restart did not delete the clone")
	}
}

// P3-2 (continued): a .git that is a link is not the root's own repository; a .git FILE (a linked worktree) is.
func TestWorkerRootStateOnlyTrustsItsOwnDotGit(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(h *wkHost, root string)
		clone bool
	}{
		"a .git link":      {func(h *wkHost, root string) { _ = os.Symlink(h.home, filepath.Join(root, ".git")) }, false},
		"a .git file":      {func(h *wkHost, root string) { h.writeFile(filepath.Join(root, ".git"), "gitdir: /elsewhere\n") }, true},
		"a .git directory": {func(h *wkHost, root string) { _ = os.Mkdir(filepath.Join(root, ".git"), 0o755) }, true},
	} {
		h := newWKHost(t)
		root := filepath.Join(h.lifecycle, "b")
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
		h.writeFile(filepath.Join(root, "README"), "x")
		tc.setup(h, root)
		h.origins[root] = "https://github.com/nevzatcirak/cirak.git"
		got, err := workerRootState(context.Background(), h.deps(), nil, root, "https://github.com/nevzatcirak/cirak.git")
		if got != tc.clone || (err == nil) != tc.clone {
			t.Errorf("%s: clone=%v err=%v, want clone=%v", name, got, err, tc.clone)
		}
	}
}
