//go:build unix

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/claudewire"
)

// ADR035-S4-PREP (#1100): `cirak doctor` checks the host prerequisites of the ADR-035 S4 live check and of the migration (D61):
// the Bash sandbox commands, each worker's CLAUDE_CONFIG_DIR (Q7 a), each worker's GitHub credential directory outside d (Q3)
// and a machine-user git identity that is not the maintainer's (Q6 a). Temp trees and a fake git only; no credential is read.

type prereqFix struct {
	t                    *testing.T
	base, lifecycle, bin string
	wc                   *claudewire.WorkerConfig
	git                  map[string]string // "<file>|<key>" -> value; file "" is the global identity
	gitCalls             []string
	uid                  int
	foreign              string   // a path whose Lstat reports another owner (the file-owner check, without root)
	listed               []string // #1107 F1: every directory the check listed (the recorded-open sentinel)
}

type foreignInfo struct {
	os.FileInfo
	st syscall.Stat_t
}

func (f foreignInfo) Sys() any { return &f.st }

func newPrereqFix(t *testing.T) *prereqFix {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &prereqFix{t: t, base: base, lifecycle: filepath.Join(base, "workers"), bin: filepath.Join(base, "bin"), git: map[string]string{}, uid: os.Geteuid()}
	cfgBase := filepath.Join(base, "state", "cirak", "claude-worker")
	p.wc = &claudewire.WorkerConfig{Roots: []string{filepath.Join(p.lifecycle, "a"), filepath.Join(p.lifecycle, "b")}, Lifecycle: p.lifecycle, ConfigBase: cfgBase}
	for _, d := range []string{p.wc.Roots[0], p.wc.Roots[1]} {
		p.mkdir(d, 0o755)
	}
	p.mkdir(p.bin, 0o755)
	for _, tool := range []string{"bwrap", "socat"} {
		p.file(filepath.Join(p.bin, tool), 0o755)
	}
	p.mkdir(filepath.Join(base, "state", "cirak"), 0o700)
	p.mkdir(cfgBase, 0o700)
	p.mkdir(filepath.Join(p.lifecycle, ".gh"), 0o700)
	p.git["|user.email"] = "maintainer@users.noreply.github.com"
	p.git["|user.name"] = "Maintainer"
	for _, w := range []string{"a", "b"} {
		p.mkdir(filepath.Join(cfgBase, w), 0o700)
		gh := filepath.Join(p.lifecycle, ".gh", w)
		p.mkdir(gh, 0o700)
		p.file(filepath.Join(gh, "hosts.yml"), 0o600)
		gc := filepath.Join(gh, "gitconfig")
		p.file(gc, 0o600)
		p.git[gc+"|user.email"] = "123+cirak-workers@users.noreply.github.com"
		p.git[gc+"|user.name"] = "cirak-worker-" + w
	}
	return p
}

func (p *prereqFix) mkdir(d string, mode os.FileMode) {
	p.t.Helper()
	if err := os.MkdirAll(d, 0o700); err != nil {
		p.t.Fatal(err)
	}
	if err := os.Chmod(d, mode); err != nil {
		p.t.Fatal(err)
	}
}

func (p *prereqFix) file(f string, mode os.FileMode) {
	p.t.Helper()
	if err := os.WriteFile(f, []byte("decoy, never read"), mode); err != nil {
		p.t.Fatal(err)
	}
	if err := os.Chmod(f, mode); err != nil {
		p.t.Fatal(err)
	}
}

func (p *prereqFix) run(compareGlobal bool) (rep *report, out string) {
	var buf bytes.Buffer
	rep = &report{out: &buf}
	lstat := func(path string) (os.FileInfo, error) {
		fi, err := os.Lstat(path)
		if err == nil && path == p.foreign {
			st := *fi.Sys().(*syscall.Stat_t)
			st.Uid++
			return foreignInfo{fi, st}, nil
		}
		return fi, err
	}
	deps := workerPrereq{lstat: lstat, readDir: func(dir string) ([]string, error) {
		p.listed = append(p.listed, dir)
		return prodReadDir(dir)
	}, gitGet: func(file, key string) string {
		p.gitCalls = append(p.gitCalls, file+"|"+key)
		return p.git[file+"|"+key]
	}}
	checkWorkerPrerequisites(rep, p.wc, "/nonexistent:"+p.bin, p.uid, deps, compareGlobal)
	return rep, buf.String()
}

func (p *prereqFix) mustRefuse(want ...string) string {
	p.t.Helper()
	rep, out := p.run(true)
	if rep.refused == 0 {
		p.t.Fatalf("no refusal, want %q:\n%s", want, out)
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			p.t.Fatalf("the output lacks %q:\n%s", w, out)
		}
	}
	return out
}

func TestWorkerPrereqBaselinePassesAndNamesWhatOnlyS4Shows(t *testing.T) {
	p := newPrereqFix(t)
	rep, out := p.run(true)
	if rep.refused != 0 {
		t.Fatalf("baseline refused:\n%s", out)
	}
	for _, want := range []string{"bwrap and socat", "CLAUDE_CONFIG_DIR of worker a", "CLAUDE_CONFIG_DIR of worker b", "credential directory of worker b",
		"identity of worker a", "differs from the service user's own git identity"} {
		if !strings.Contains(out, want) {
			t.Errorf("the baseline lacks %q:\n%s", want, out)
		}
	}
	// whether the sandbox is ACTIVE is only shown by a run: never reported as verified here
	if !strings.Contains(out, "UNVERIFIED") || !strings.Contains(out, "ADR-035-S4-live-check.md") {
		t.Fatalf("the sandbox-active line is missing or not UNVERIFIED:\n%s", out)
	}
	if strings.Contains(out, "decoy") {
		t.Fatal("a file's content reached the output")
	}
}

func TestWorkerPrereqSandboxCommands(t *testing.T) {
	p := newPrereqFix(t)
	if err := os.Remove(filepath.Join(p.bin, "socat")); err != nil {
		t.Fatal(err)
	}
	p.mustRefuse("socat", "apt install bubblewrap socat")
	p2 := newPrereqFix(t)
	if err := os.Chmod(filepath.Join(p2.bin, "bwrap"), 0o775); err != nil {
		t.Fatal(err)
	}
	p2.mustRefuse("bwrap")
}

func TestWorkerPrereqConfigDirs(t *testing.T) {
	cases := map[string]func(p *prereqFix) string{
		"mode 0750": func(p *prereqFix) string {
			d := filepath.Join(p.wc.ConfigBase, "b")
			p.mkdir(d, 0o750)
			return d
		},
		"does not exist": func(p *prereqFix) string {
			d := filepath.Join(p.wc.ConfigBase, "b")
			if err := os.Remove(d); err != nil {
				p.t.Fatal(err)
			}
			return d
		},
		"a symbolic link": func(p *prereqFix) string {
			d := filepath.Join(p.wc.ConfigBase, "b")
			if err := os.Remove(d); err != nil {
				p.t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(p.wc.ConfigBase, "a"), d); err != nil {
				p.t.Fatal(err)
			}
			return d
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			p := newPrereqFix(t)
			d := mk(p)
			out := p.mustRefuse("CLAUDE_CONFIG_DIR of worker b", "install -d -m 0700 "+d, "CLAUDE_CONFIG_DIR="+d+" claude")
			if !strings.Contains(out, name) {
				t.Fatalf("the reason %q is not named:\n%s", name, out)
			}
		})
	}
	// the parent too: another local user must not list the workers' configuration directories
	p := newPrereqFix(t)
	p.mkdir(p.wc.ConfigBase, 0o755)
	p.mustRefuse(p.wc.ConfigBase, "0700")
}

func TestWorkerPrereqCredentialDirectories(t *testing.T) {
	gh := func(p *prereqFix, rel string) string { return filepath.Join(p.lifecycle, ".gh", rel) }
	t.Run("the .gh directory open to others", func(t *testing.T) {
		p := newPrereqFix(t)
		p.mkdir(gh(p, ""), 0o755)
		p.mustRefuse(gh(p, ""), "0700")
	})
	t.Run("a worker's directory missing", func(t *testing.T) {
		p := newPrereqFix(t)
		if err := os.RemoveAll(gh(p, "a")); err != nil {
			t.Fatal(err)
		}
		p.mustRefuse("credential directory of worker a", "install -d -m 0700 "+gh(p, "a"))
	})
	for _, mode := range []os.FileMode{0o644, 0o640, 0o400} {
		t.Run(fmt.Sprintf("a token file of mode %04o", mode), func(t *testing.T) {
			p := newPrereqFix(t)
			p.file(gh(p, "b/token"), mode)
			out := p.mustRefuse(`"token"`, "chmod 0600 "+gh(p, "b/token"))
			if strings.Contains(out, "decoy") {
				t.Fatal("the token file's content reached the output")
			}
		})
	}
	t.Run("a symbolic link in the credential directory", func(t *testing.T) {
		p := newPrereqFix(t)
		if err := os.Symlink("/etc/passwd", gh(p, "b/hosts2.yml")); err != nil {
			t.Fatal(err)
		}
		p.mustRefuse(`"hosts2.yml"`, "symbolic link")
	})
	// Q3: a credential file inside d is readable by built-in Read and committable by `git add -A`
	for _, name := range []string{"hosts.yml", ".git-credentials", ".netrc", ".gh", "token", ".config", ".ssh", ".aws"} {
		t.Run("a credential name inside the worker root: "+name, func(t *testing.T) {
			p := newPrereqFix(t)
			p.file(filepath.Join(p.wc.Roots[1], name), 0o600)
			p.mustRefuse("worker b", QuoteForTest(name), gh(p, "b"))
		})
	}
}

func QuoteForTest(n string) string { return `"` + n + `"` }

func TestWorkerPrereqMachineUserIdentity(t *testing.T) {
	gc := func(p *prereqFix, w string) string { return filepath.Join(p.lifecycle, ".gh", w, "gitconfig") }
	t.Run("no gitconfig", func(t *testing.T) {
		p := newPrereqFix(t)
		if err := os.Remove(gc(p, "a")); err != nil {
			t.Fatal(err)
		}
		p.mustRefuse("identity of worker a", gc(p, "a"), "git config --file "+gc(p, "a")+" user.email")
	})
	t.Run("no user.email", func(t *testing.T) {
		p := newPrereqFix(t)
		delete(p.git, gc(p, "b")+"|user.email")
		p.mustRefuse("identity of worker b", "user.email")
	})
	t.Run("no user.name", func(t *testing.T) {
		p := newPrereqFix(t)
		delete(p.git, gc(p, "a")+"|user.name")
		p.mustRefuse("identity of worker a", "has no user.name")
	})
	t.Run("the maintainer's email", func(t *testing.T) {
		p := newPrereqFix(t)
		p.git[gc(p, "b")+"|user.email"] = "Maintainer@users.noreply.github.com"
		out := p.mustRefuse("identity of worker b", "the service user's own git identity")
		if strings.Contains(out, "maintainer@") || strings.Contains(out, "Maintainer@") {
			t.Fatalf("an email address was printed:\n%s", out)
		}
	})
	t.Run("the maintainer's name in another case", func(t *testing.T) {
		p := newPrereqFix(t)
		p.git[gc(p, "a")+"|user.name"] = "maintainer"
		p.mustRefuse("identity of worker a", "the service user's own git identity")
	})
	t.Run("no global identity to compare with", func(t *testing.T) {
		p := newPrereqFix(t)
		delete(p.git, "|user.email")
		delete(p.git, "|user.name")
		rep, out := p.run(true)
		if rep.refused != 0 || !strings.Contains(out, "UNVERIFIED") || !strings.Contains(out, "gh api user") {
			t.Fatalf("an unknown maintainer identity must be UNVERIFIED with the manual check (%d):\n%s", rep.refused, out)
		}
	})
	t.Run("a --from-unit check does not compare with the caller's identity", func(t *testing.T) {
		p := newPrereqFix(t)
		p.git[gc(p, "b")+"|user.email"] = p.git["|user.email"]
		rep, out := p.run(false)
		if rep.refused != 0 || !strings.Contains(out, "UNVERIFIED") {
			t.Fatalf("(%d):\n%s", rep.refused, out)
		}
		for _, c := range p.gitCalls {
			if strings.HasPrefix(c, "|") {
				t.Fatalf("the global identity was read: %v", p.gitCalls)
			}
		}
	})
	// only the two identity keys are ever asked for: never a credential key or the whole file
	p := newPrereqFix(t)
	p.run(true)
	for _, c := range p.gitCalls {
		if !strings.HasSuffix(c, "|user.email") && !strings.HasSuffix(c, "|user.name") {
			t.Fatalf("git was asked for %q", c)
		}
	}
}

func TestWorkerPrereqOffWithoutWorkerRoots(t *testing.T) {
	var buf bytes.Buffer
	rep := &report{out: &buf}
	for _, wc := range []*claudewire.WorkerConfig{nil, {ConfigBase: "/nonexistent"}} {
		checkWorkerPrerequisites(rep, wc, "/nonexistent", os.Geteuid(), workerPrereq{lstat: os.Lstat, gitGet: func(string, string) string { return "" }}, true)
		if buf.Len() != 0 || rep.refused != 0 {
			t.Fatalf("without worker roots the check printed:\n%s", buf.String())
		}
	}
}

// The production git reader passes only fixed arguments: --no-includes (an include could point at a credential file), the
// file, --get and one of the two identity keys; the global form takes the service user's HOME and no system file.
func TestGitIdentityArgv(t *testing.T) {
	got := gitIdentityArgs("/srv/workers/.gh/b/gitconfig", "user.email")
	want := "config --no-includes --file /srv/workers/.gh/b/gitconfig --get user.email"
	if strings.Join(got, " ") != want {
		t.Fatalf("argv %q, want %q", got, want)
	}
	if g := strings.Join(gitIdentityArgs("", "user.name"), " "); g != "config --no-includes --global --get user.name" {
		t.Fatalf("global argv %q", g)
	}
	if gitIdentityArgs("/x", "credential.helper") != nil {
		t.Fatal("a key other than user.name and user.email was accepted")
	}
}

// The doctor's hook resolves the worker configuration the way the start does and runs the prerequisite checks with the service
// user's uid; without worker_roots it says nothing.
func TestDoctorWorkerPrereqHookResolvesTheWorkerConfig(t *testing.T) {
	c := newWKCheck(t)
	state := filepath.Join(c.f.home, "xdgstate")
	c.sys = func(k string) string {
		if k == "XDG_STATE_HOME" {
			return state
		}
		return ""
	}
	var globalAsked bool
	var unit *unitContext
	run := func() (int, string) {
		var buf bytes.Buffer
		rep := &report{out: &buf}
		d := doctorDeps{uid: c.uid, unit: unit, gitConfigGet: func(file, _ string) string {
			if file == "" {
				globalAsked = true
			}
			return ""
		}}
		checkClaudeWorkerPrereqHost(rep, func(k string) string { return c.env[k] }, c.sys, d, c.roots, func() (string, error) { return c.f.home, nil }, c.cfg)
		return rep.refused, buf.String()
	}
	n, out := run()
	want := filepath.Join(state, "cirak", "claude-worker", "a")
	if n == 0 || !strings.Contains(out, "CLAUDE_CONFIG_DIR of worker a") || !strings.Contains(out, want) {
		t.Fatalf("the hook did not check the resolved configuration directory %s (%d):\n%s", want, n, out)
	}
	// a --from-unit check never compares with the caller's own git identity: the caller is not the service user
	unit = &unitContext{name: "cirak", uid: uint32(c.uid)}
	globalAsked = false
	if _, out := run(); globalAsked || !strings.Contains(out, "CLAUDE_CONFIG_DIR of worker a") {
		t.Fatalf("with a unit the caller's identity was read (%v):\n%s", globalAsked, out)
	}
	unit = nil
	delete(c.env, "CIRAK_CLAUDE_WORKER_ROOTS")
	delete(c.env, "CIRAK_CLAUDE_WORKER_EGRESS")
	if n, out := run(); n != 0 || out != "" {
		t.Fatalf("without worker_roots (%d):\n%s", n, out)
	}
}

// Every private directory and credential file must belong to the service user: a tree of another uid is refused.
func TestWorkerPrereqOwnerIsTheServiceUser(t *testing.T) {
	p := newPrereqFix(t)
	p.uid = os.Geteuid() + 1
	out := p.mustRefuse(fmt.Sprintf("is not owned by the service user (uid %d)", p.uid), "CLAUDE_CONFIG_DIR of worker a", "credential directory of worker b")
	if strings.Contains(out, "worker profile: the CLAUDE_CONFIG_DIR of worker a is a private directory") {
		t.Fatalf("a directory of another uid passed:\n%s", out)
	}
}

func TestWorkerPrereqCredentialFileOfAnotherOwner(t *testing.T) {
	p := newPrereqFix(t)
	p.foreign = filepath.Join(p.lifecycle, ".gh", "b", "hosts.yml")
	p.mustRefuse(`the entry "hosts.yml" is not owned by the service user`)
}

// #1107 F1 (review #1103 finding 1): "no credential is ever opened" is pinned by a recorded-open sentinel. The only directory reads go through the
// readDir seam and name directories only (the two credential directories); every other access is an Lstat. The production readDir opens with
// O_DIRECTORY, so it cannot open a file either.
func TestWorkerPrereqListsOnlyDirectoriesAndOpensNoFile(t *testing.T) {
	p := newPrereqFix(t)
	if rep, out := p.run(true); rep.refused != 0 {
		t.Fatalf("baseline refused:\n%s", out)
	}
	want := []string{filepath.Join(p.lifecycle, ".gh", "a"), filepath.Join(p.lifecycle, ".gh", "b")}
	if strings.Join(p.listed, "\n") != strings.Join(want, "\n") {
		t.Fatalf("listed %v, want exactly %v", p.listed, want)
	}
	if _, err := prodReadDir(filepath.Join(p.lifecycle, ".gh", "a", "hosts.yml")); err == nil {
		t.Fatal("the production readDir opened a regular file")
	}
	link := filepath.Join(p.base, "link-to-gh")
	if err := os.Symlink(filepath.Join(p.lifecycle, ".gh", "a"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := prodReadDir(link); err == nil {
		t.Fatal("the production readDir followed a symbolic link")
	}
}

// The source of the prerequisite check opens nothing itself: no os.Open/OpenFile/ReadFile/ReadDir, no io/ioutil reads; the one open is
// prodReadDir's O_DIRECTORY syscall.Open, and the one process is prodGitConfigGet's git (review #1103 findings 1 and 2).
func TestWorkerPrereqSourceOpensNoFileAndRunsOnlyGit(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "claudeworker_prereq.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	banned := map[string]bool{"os.Open": true, "os.OpenFile": true, "os.ReadFile": true, "os.ReadDir": true, "os.Create": true, "os.WriteFile": true,
		"ioutil.ReadFile": true, "ioutil.ReadDir": true, "os.StartProcess": true, "syscall.Exec": true, "syscall.ForkExec": true}
	var opens, execs []string
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		ast.Inspect(fd, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			name := id.Name + "." + sel.Sel.Name
			switch {
			case banned[name]:
				t.Errorf("claudeworker_prereq.go: %s uses %s", fd.Name.Name, name)
			case name == "syscall.Open":
				opens = append(opens, fd.Name.Name)
			case id.Name == "exec":
				execs = append(execs, fd.Name.Name+":"+sel.Sel.Name)
			}
			return true
		})
	}
	if strings.Join(opens, ",") != "prodReadDir" {
		t.Errorf("syscall.Open in %v; only prodReadDir may open (a directory)", opens)
	}
	if strings.Join(execs, ",") != "prodGitConfigGet:LookPath,prodGitConfigGet:CommandContext" {
		t.Errorf("process calls %v; only prodGitConfigGet may run git", execs)
	}
	if src := readF(t, "claudeworker_prereq.go"); !strings.Contains(src, "syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC") {
		t.Error("prodReadDir does not open with O_DIRECTORY|O_NOFOLLOW")
	}
}

// #1107 F5 (review #1103 finding 5): the production git reader runs a fake git found on PATH with exactly the fixed argv and the closed
// environment (HOME of the service user, GIT_CONFIG_NOSYSTEM=1, the fixed child PATH, LANG=C, nothing inherited), returns the trimmed value only
// on exit 0, drops an answer over 1 KiB and gives up at the deadline.
func TestProdGitConfigGetRunsAFixedGitInAClosedEnvironment(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(t.TempDir(), "rec")
	script := "#!/bin/sh\n" +
		"{ for a in \"$@\"; do printf 'arg=%s\\n' \"$a\"; done; env | sort; } > " + rec + "\n" +
		"for k; do :; done\n" +
		"case \"$k\" in\n" +
		"  user.name) printf '  Worker Name  \\n' ;;\n" +
		"  user.email) head -c 2048 /dev/zero | tr '\\0' x ;;\n" +
		"esac\n" +
		"[ -e " + rec + ".fail ] && exit 1\n" +
		"[ -e " + rec + ".slow ] && sleep 3\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("CIRAK_LEAK_MARKER", "leaked")
	home := filepath.Join(t.TempDir(), "home")
	get := prodGitConfigGet(home)
	if v := get("/srv/w/.gh/a/gitconfig", "user.name"); v != "Worker Name" {
		t.Fatalf("user.name = %q", v)
	}
	b, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{"arg=config\narg=--no-includes\narg=--file\narg=/srv/w/.gh/a/gitconfig\narg=--get\narg=user.name\n",
		"HOME=" + home + "\n", "GIT_CONFIG_NOSYSTEM=1\n", "LANG=C\n", "PATH=/usr/local/bin:/usr/bin:/bin\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("the fake git did not see %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "leaked") {
		t.Errorf("the parent environment reached git:\n%s", got)
	}
	if v := get("/srv/w/.gh/a/gitconfig", "user.email"); v != "" {
		t.Errorf("an answer over 1 KiB was used (%d bytes)", len(v))
	}
	if v := get("/srv/w/.gh/a/gitconfig", "credential.helper"); v != "" {
		t.Errorf("a non-identity key was asked: %q", v)
	}
	if err := os.WriteFile(rec+".fail", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if v := get("/srv/w/.gh/a/gitconfig", "user.name"); v != "" {
		t.Errorf("a failing git still gave %q", v)
	}
	if err := os.Remove(rec + ".fail"); err != nil {
		t.Fatal(err)
	}
	if gitConfigTimeout != 5*time.Second {
		t.Errorf("the git deadline is %v, want 5s", gitConfigTimeout)
	}
	old := gitConfigTimeout
	gitConfigTimeout = 300 * time.Millisecond
	t.Cleanup(func() { gitConfigTimeout = old })
	if err := os.WriteFile(rec+".slow", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	v := get("/srv/w/.gh/a/gitconfig", "user.name")
	if el := time.Since(start); v != "" || el > 2500*time.Millisecond {
		t.Errorf("a slow git gave %q after %v (deadline 300ms)", v, el)
	}
}

// #1107 F2 (review #1103 finding 2): the contract states the doctor's second, fixed command as built.
func TestContractsNamesTheDoctorsGitCommand(t *testing.T) {
	b, err := os.ReadFile("../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"git config --no-includes --file <lifecycle>/.gh/<w>/gitconfig --get user.name|user.email", "GIT_CONFIG_NOSYSTEM=1", "a further fixed command `doctor` runs"} {
		if !strings.Contains(s, want) {
			t.Errorf("CONTRACTS lacks %q", want)
		}
	}
}

// P3 roll-up (#1393), review #1326 P3-2: the data flow of `doctor --fix` for the worker directories, from the prerequisite check's report to the chmod and the clean re-check:
// a directory whose ONLY problem is its mode is listed in the report and is fixed; a missing one is not listed, so it is never touched.
func TestWorkerPrereqModeProblemsReachFixWorkerDirs(t *testing.T) {
	p := newPrereqFix(t)
	open := filepath.Join(p.lifecycle, ".gh", "a")
	missing := filepath.Join(p.lifecycle, ".gh", "b")
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(missing); err != nil {
		t.Fatal(err)
	}
	rep, _ := p.run(false)
	if !slices.Contains(rep.modeDirs, open) || slices.Contains(rep.modeDirs, missing) {
		t.Fatalf("modeDirs %q: want %s listed and %s not", rep.modeDirs, open, missing)
	}
	var out bytes.Buffer
	d := doctorDeps{stdout: &out, uid: os.Geteuid()}
	if n := fixWorkerDirs(rep.modeDirs, doctorOptions{fix: true, yes: true}, d, bufio.NewReader(strings.NewReader(""))); n != 1 {
		t.Fatalf("fixed %d, want 1\n%s", n, out.String())
	}
	if fi, err := os.Lstat(open); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("%s: %v %v", open, fi, err)
	}
	if _, err := os.Lstat(missing); err == nil {
		t.Error("a missing directory was created by the fix")
	}
	rep2, _ := p.run(false)
	if slices.Contains(rep2.modeDirs, open) {
		t.Errorf("the re-check still lists %s", open)
	}
}
