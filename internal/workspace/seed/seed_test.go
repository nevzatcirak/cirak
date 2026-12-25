//go:build linux

package seed

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

var testRemote = projects.Remote{Org: "acme", Repo: "widgets"}

const cuid = 437680

// rig is a clone root with the Bridge's clone in it, a workspace directory with an empty work/, and a Seeder.
type rig struct {
	t         *testing.T
	root      string // a real temporary directory
	cloneRoot string
	source    string
	ws        string // the workspace's host directory
	work      string
	s         *Seeder
}

func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

// aclOK skips a test that needs the real grant when this file system cannot hold the lists.
func aclOK(t *testing.T) {
	t.Helper()
	d := realTemp(t)
	if err := os.WriteFile(filepath.Join(d, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := docker.GrantTree(d, uint32(os.Geteuid()), cuid, 0); err != nil {
		t.Skipf("this file system cannot hold the lists the grant needs: %v", err)
	}
}

func newRig(t *testing.T, g Git) *rig {
	t.Helper()
	r := &rig{t: t, root: realTemp(t)}
	r.cloneRoot = filepath.Join(r.root, "clones")
	r.source = filepath.Join(r.cloneRoot, "widgets")
	r.ws = filepath.Join(r.root, "state", "ws_abcdefghijklmnopqrstuvwxyz")
	r.work = filepath.Join(r.ws, "work")
	for _, d := range []string{r.cloneRoot, r.source, r.work, filepath.Join(r.root, "homes")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r.s = &Seeder{Git: g, HomeDir: filepath.Join(r.root, "homes"), MaxBytes: 64 << 20, BridgeUID: uint32(os.Geteuid()), Poll: 5 * time.Millisecond}
	return r
}

func (r *rig) req() Request {
	return Request{Dir: r.ws, Source: r.source, Remote: testRemote, ContainerUID: cuid, NeverStarted: true, Recheck: func(context.Context) (bool, error) { return true, nil }}
}

func (r *rig) marker() string {
	b, err := os.ReadFile(filepath.Join(r.ws, "seed"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func reason(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	if err == nil {
		return ""
	}
	return "NOT-A-SEED-ERROR: " + err.Error()
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// ---- real git -------------------------------------------------------------------------------------------------------------------------------------------

func realGit(t *testing.T) *ExecGit {
	t.Helper()
	p, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on this machine")
	}
	return &ExecGit{projects.ExecRunner{Path: p}}
}

// gitIn runs real git in dir with an isolated environment (no global or system configuration).
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	home := t.TempDir()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + home, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "PATH=/usr/bin:/bin", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid", "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// fillSource makes the Bridge's clone a real repository with the hostile and awkward things a project can hold.
func (r *rig) fillSource(sentinel string) {
	t := r.t
	gitIn(t, r.source, "init", "-q", "-b", "main")
	write := func(rel, body string, mode os.FileMode) {
		p := filepath.Join(r.source, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	write("README.md", "hello\n", 0o644)
	write("src/main.go", "package main\n", 0o444)
	write("run.sh", "#!/bin/sh\n", 0o755)
	write(".gitattributes", "*.bin filter=evil\n*.dat diff=evil\n*.lfs filter=lfs diff=lfs merge=lfs -text\n", 0o644)
	write("a.bin", "x\n", 0o644)
	write("a.dat", "x\n", 0o644)
	write("big.lfs", "version https://git-lfs.github.com/spec/v1\noid sha256:"+strings.Repeat("a", 64)+"\nsize 12345\n", 0o644)
	write(".gitmodules", "[submodule \"sub\"]\n\tpath = sub\n\turl = https://example.invalid/sub.git\n", 0o644)
	if err := os.Symlink("/etc/passwd", filepath.Join(r.source, "outside-link")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.source, "add", "-A")
	gitIn(t, r.source, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",sub")
	gitIn(t, r.source, "commit", "-q", "-m", "init")
	// the source's own configuration and hooks: a clone copies neither
	hook := "#!/bin/sh\ntouch " + sentinel + "\n"
	for _, h := range []string{"post-checkout", "post-merge", "pre-commit", "fsmonitor-watchman"} {
		p := filepath.Join(r.source, ".git", "hooks", h)
		if err := os.WriteFile(p, []byte(hook), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := "[core]\n\tfsmonitor = " + filepath.Join(r.source, ".git", "hooks", "fsmonitor-watchman") + "\n\thooksPath = " + filepath.Join(r.source, ".git", "hooks") + "\n" +
		"[filter \"evil\"]\n\tsmudge = touch " + sentinel + "\n\tclean = touch " + sentinel + "\n[diff \"evil\"]\n\ttextconv = touch " + sentinel + "\n" +
		"[uploadpack]\n\tpackObjectsHook = " + filepath.Join(r.source, ".git", "hooks", "post-merge") + "\n[core]\n\talternateRefsCommand = " + filepath.Join(r.source, ".git", "hooks", "post-merge") +
		"\n\tgitProxy = " + filepath.Join(r.source, ".git", "hooks", "post-merge") + "\n\tsshCommand = " + filepath.Join(r.source, ".git", "hooks", "post-merge") + "\n[transfer]\n\thideRefs = refs/none\n"
	f, err := os.OpenFile(filepath.Join(r.source, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(cfg)
	f.Close()
}

func lenient(*Seeder) {}

func (r *rig) real() {
	r.s.Git = realGit(r.t)
	r.s.Floor = func(int, int, int) bool { return true } // the machine's own git may be older than the floor: the floor has its own tests
}

// A project's repository arrives in work/, with origin the registry's address, nothing of the source's hooks or configuration, and every file the container user's to write.
func TestSeedCopiesTheRepositoryWithItsOriginAndNothingHostile(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	sentinel := filepath.Join(r.root, "SENTINEL")
	r.fillSource(sentinel)
	if err := r.s.Seed(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	if r.marker() != "done" {
		t.Fatalf("marker %q", r.marker())
	}
	if ok, err := Seeded(r.ws); err != nil || !ok {
		t.Fatalf("Seeded: %v %v", ok, err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("something of the repository ran (a hook, fsmonitor, a filter or a textconv)")
	}
	for rel, want := range map[string]string{"README.md": "hello\n", "src/main.go": "package main\n"} {
		if b, err := os.ReadFile(filepath.Join(r.work, rel)); err != nil || string(b) != want {
			t.Errorf("%s: %q %v", rel, b, err)
		}
	}
	// the registry's address, and nothing else, is origin
	if got := gitIn(t, r.work, "config", "--local", "--get-all", "remote.origin.url"); got != testRemote.URL() {
		t.Errorf("origin %q", got)
	}
	// what git wrote into the new .git is all there is: no source configuration, no hook, no filter, no fsmonitor
	cfg, _ := os.ReadFile(filepath.Join(r.work, ".git", "config"))
	for _, bad := range []string{"fsmonitor", "hooksPath", "filter", "textconv", "include", "alternates", "insteadOf", r.source} {
		if strings.Contains(string(cfg), bad) {
			t.Errorf(".git/config holds %q:\n%s", bad, cfg)
		}
	}
	// FIX-1821 (R1821-A P3-1, R1821-C P3-1): no file of the copy's .git (outside the object store, which holds git's own compressed objects) names the Bridge's clone, and there is no reflog
	// (it would hold `clone: from <path>` and the Bridge host's user and host name)
	if _, err := os.Lstat(filepath.Join(r.work, ".git", "logs")); err == nil {
		t.Error(".git/logs exists: a reflog carries the source path and the host identity")
	}
	host, _ := os.Hostname()
	filepath.WalkDir(filepath.Join(r.work, ".git"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || strings.Contains(p, "/.git/objects/") {
			return nil
		}
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), r.source) || strings.Contains(string(b), "clone: from") || (host != "" && len(host) > 3 && strings.Contains(string(b), "@"+host)) {
			t.Errorf("%s names the source or the host: %.200q", p, b)
		}
		return nil
	})
	hooks, _ := os.ReadDir(filepath.Join(r.work, ".git", "hooks"))
	for _, h := range hooks {
		i, _ := h.Info()
		if i.Mode().Perm()&0o111 != 0 {
			t.Errorf("an executable hook was copied: %s", h.Name())
		}
	}
	// a link out of the tree stays a link and is never given a list; a submodule is not populated; an LFS pointer is a file of text
	if i, err := os.Lstat(filepath.Join(r.work, "outside-link")); err != nil || i.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("the link: %v %v", i, err)
	}
	if es, err := os.ReadDir(filepath.Join(r.work, "sub")); err == nil && len(es) != 0 {
		t.Errorf("a submodule was populated: %v", es)
	}
	if b, _ := os.ReadFile(filepath.Join(r.work, "big.lfs")); !strings.HasPrefix(string(b), "version https://git-lfs.github.com/spec/v1") {
		t.Errorf("an LFS pointer was changed: %q", b)
	}
	// no file of work/ is another name of a file of the source (the Bridge's own clone is never reachable through the grant)
	src := map[[2]uint64]string{}
	filepath.WalkDir(r.source, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			i, _ := d.Info()
			st := i.Sys().(*syscall.Stat_t)
			src[[2]uint64{uint64(st.Dev), st.Ino}] = p
		}
		return nil
	})
	n := 0
	filepath.WalkDir(r.work, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			n++
			i, _ := d.Info()
			st := i.Sys().(*syscall.Stat_t)
			if other, ok := src[[2]uint64{uint64(st.Dev), st.Ino}]; ok {
				t.Errorf("%s shares an inode with the source's %s", p, other)
			}
			if st.Nlink != 1 {
				t.Errorf("%s has %d links", p, st.Nlink)
			}
		}
		return nil
	})
	if n < 8 {
		t.Fatalf("only %d files were copied", n)
	}
	// the grant: the container user can write what git made 0444 and 0644, the Bridge keeps its entry
	for _, rel := range []string{"README.md", "src/main.go", "run.sh", ".git/config", ".git/HEAD"} {
		i, err := docker.OSFS().Lstat(filepath.Join(r.work, rel))
		if err != nil {
			t.Fatal(err)
		}
		var cw, bw bool
		for _, e := range i.Access {
			if e.Tag == docker.ACLUser && e.ID == cuid && e.Perm&docker.PermW != 0 {
				cw = true
			}
			if e.Tag == docker.ACLUser && e.ID == uint32(os.Geteuid()) && e.Perm&docker.PermW != 0 {
				bw = true
			}
		}
		if !cw || !bw {
			t.Errorf("%s: container write %v bridge write %v: %+v", rel, cw, bw, i.Access)
		}
	}
	// the link was not changed
	if i, err := docker.OSFS().Lstat("/etc/passwd"); err == nil {
		for _, e := range i.Access {
			if e.ID == cuid {
				t.Error("a link out of the tree was followed by the grant")
			}
		}
	}
}

// Seeding twice does nothing the second time, and a seed of a repository over 0444 objects works (git makes its objects read-only).
func TestSeedIsIdempotentAndHandlesReadOnlyObjects(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.fillSource(filepath.Join(r.root, "S"))
	if err := r.s.Seed(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	before := names(t, r.work)
	rq := r.req()
	rq.NeverStarted = false // after the first start nothing may be written; a seed that is done answers nil and does nothing
	if err := r.s.Seed(context.Background(), rq); err != nil {
		t.Fatalf("a second seed: %v", err)
	}
	if got := names(t, r.work); strings.Join(got, ",") != strings.Join(before, ",") {
		t.Fatalf("%v then %v", before, got)
	}
}

// ---- a fake git: it records every call and runs a script in place of git ---------------------------------------------------------------------------------

type call struct {
	spec    projects.RunSpec
	version bool
}

type fakeGit struct {
	mu      sync.Mutex
	calls   []call
	version string
	vErr    error
	// run is the script of a Run: n counts Run calls from 1.
	run func(ctx context.Context, n int, spec projects.RunSpec) (projects.RunResult, error)
	n   int
}

func (f *fakeGit) Version(_ context.Context, env []string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, call{spec: projects.RunSpec{Env: env}, version: true})
	f.mu.Unlock()
	if f.vErr != nil {
		return "", f.vErr
	}
	if f.version == "" {
		return "git version 2.45.1", nil
	}
	return f.version, nil
}

func (f *fakeGit) Run(ctx context.Context, spec projects.RunSpec) (projects.RunResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, call{spec: spec})
	f.n++
	n := f.n
	f.mu.Unlock()
	if f.run == nil {
		return projects.RunResult{}, nil
	}
	return f.run(ctx, n, spec)
}

func (f *fakeGit) runs() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n
}

// plainSource makes a source clone that passes the preflight (a `.git` directory with the files of a repository).
func (r *rig) plainSource() {
	t := r.t
	for _, d := range []string{".git/objects/info", ".git/objects/pack", ".git/refs/heads", ".git/hooks"} {
		if err := os.MkdirAll(filepath.Join(r.source, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for rel, body := range map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/config": "[core]\n", "README.md": "x\n"} {
		if err := os.WriteFile(filepath.Join(r.source, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// goodRun is a git that does what the seed asks of it: the clone writes a small repository into the destination, set-url writes the origin.
func goodRun(t *testing.T) func(context.Context, int, projects.RunSpec) (projects.RunResult, error) {
	return func(_ context.Context, _ int, spec projects.RunSpec) (projects.RunResult, error) {
		a := spec.Argv
		for i, x := range a {
			if x == "clone" {
				dest := a[len(a)-1]
				_ = i
				must := func(err error) {
					if err != nil {
						t.Error(err)
					}
				}
				must(os.MkdirAll(filepath.Join(dest, ".git", "hooks"), 0o755))
				must(os.WriteFile(filepath.Join(dest, ".git", "config"), []byte("[remote \"origin\"]\n\turl = "+a[len(a)-2]+"\n"), 0o644))
				must(os.WriteFile(filepath.Join(dest, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644))
				must(os.WriteFile(filepath.Join(dest, "README.md"), []byte("x\n"), 0o444))
				return projects.RunResult{}, nil
			}
			if x == "set-url" {
				gd := ""
				for _, y := range a {
					if strings.HasPrefix(y, "--git-dir=") {
						gd = strings.TrimPrefix(y, "--git-dir=")
					}
				}
				if err := os.WriteFile(filepath.Join(gd, "config"), []byte("[remote \"origin\"]\n\turl = "+a[len(a)-1]+"\n"), 0o644); err != nil {
					t.Error(err)
				}
				return projects.RunResult{}, nil
			}
		}
		t.Errorf("an unexpected git call: %v", a)
		return projects.RunResult{ExitCode: 1}, nil
	}
}

// The environment and the arguments of the seed's git are exactly the closed ones, git runs three times (version, clone, set-url) and never in work/.
func TestTheSeedsGitIsHardenedAndRunsOnceInTheNewTree(t *testing.T) {
	aclOK(t)
	g := &fakeGit{}
	r := newRig(t, g)
	g.run = goodRun(t)
	r.plainSource()
	if err := r.s.Seed(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	if len(g.calls) != 3 || !g.calls[0].version || g.calls[1].version || g.calls[2].version {
		t.Fatalf("calls: %+v", g.calls)
	}
	wantClone := []string{"git", "-c", "protocol.allow=never", "-c", "protocol.file.allow=always", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "credential.helper=",
		"-c", "core.logAllRefUpdates=false", "clone", "--no-local", "--no-hardlinks", "--template=", "--no-tags", "--single-branch", "--", r.source, r.work}
	if got := g.calls[1].spec.Argv; strings.Join(got, "\x00") != strings.Join(wantClone, "\x00") {
		t.Errorf("clone argv:\n%q\nwant\n%q", got, wantClone)
	}
	wantSet := []string{"git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "--git-dir=" + filepath.Join(r.work, ".git"), "remote", "set-url", "origin", testRemote.URL()}
	if got := g.calls[2].spec.Argv; strings.Join(got, "\x00") != strings.Join(wantSet, "\x00") {
		t.Errorf("set-url argv:\n%q\nwant\n%q", got, wantSet)
	}
	for i, c := range g.calls {
		env := c.spec.Env
		if len(env) != 7 {
			t.Errorf("call %d: %d variables: %q", i, len(env), env)
		}
		for _, kv := range env {
			k, _, _ := strings.Cut(kv, "=")
			switch k {
			case "HOME", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM", "GIT_TERMINAL_PROMPT", "GIT_LFS_SKIP_SMUDGE", "PATH", "LC_ALL":
			default:
				t.Errorf("call %d: an unexpected variable %q", i, kv)
			}
		}
		if i > 0 && (c.spec.Dir == r.work || strings.HasPrefix(c.spec.Dir, r.work+"/")) {
			t.Errorf("call %d runs in work/: %s", i, c.spec.Dir)
		}
	}
	if _, err := os.Stat(strings.TrimPrefix(strings.Split(g.calls[0].spec.Env[0], "=")[1], "")); err == nil {
		t.Error("the private git home was not removed")
	}
}

// Every source the seed will not copy is refused with a closed word, and nothing is written (no marker, work/ empty, git never run).
func TestASourceThatIsNotAPlainCloneIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	cases := map[string]func(r *rig){
		"alternates": func(r *rig) {
			os.WriteFile(filepath.Join(r.source, ".git/objects/info/alternates"), []byte("/elsewhere\n"), 0o644)
		},
		"http alternates": func(r *rig) {
			os.WriteFile(filepath.Join(r.source, ".git/objects/info/http-alternates"), []byte("x\n"), 0o644)
		},
		"shallow": func(r *rig) {
			os.WriteFile(filepath.Join(r.source, ".git/shallow"), []byte(strings.Repeat("a", 40)+"\n"), 0o644)
		},
		"grafts": func(r *rig) {
			os.WriteFile(filepath.Join(r.source, ".git/info-grafts"), nil, 0o644)
			os.MkdirAll(filepath.Join(r.source, ".git/info"), 0o755)
			os.WriteFile(filepath.Join(r.source, ".git/info/grafts"), nil, 0o644)
		},
		"commondir": func(r *rig) { os.WriteFile(filepath.Join(r.source, ".git/commondir"), []byte("../x\n"), 0o644) },
		".git is a file": func(r *rig) {
			os.RemoveAll(filepath.Join(r.source, ".git"))
			os.WriteFile(filepath.Join(r.source, ".git"), []byte("gitdir: /elsewhere\n"), 0o644)
		},
		".git is a link": func(r *rig) {
			os.RemoveAll(filepath.Join(r.source, ".git"))
			os.Symlink("/tmp", filepath.Join(r.source, ".git"))
		},
		"a link inside .git": func(r *rig) { os.Symlink("/etc", filepath.Join(r.source, ".git/objects/pack/link")) },
		"a FIFO inside .git": func(r *rig) { syscall.Mkfifo(filepath.Join(r.source, ".git/objects/pack/fifo"), 0o600) },
		"no .git at all":     func(r *rig) { os.RemoveAll(filepath.Join(r.source, ".git")) },
		"the source is a link": func(r *rig) {
			os.RemoveAll(r.source)
			os.MkdirAll(filepath.Join(r.root, "real"), 0o700)
			os.Symlink(filepath.Join(r.root, "real"), r.source)
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			g := &fakeGit{}
			r := newRig(t, g)
			r.plainSource()
			mutate(r)
			err := r.s.Seed(context.Background(), r.req())
			if reason(err) != ReasonSource {
				t.Fatalf("%s: %v", name, err)
			}
			if r.marker() != "" || len(names(t, r.work)) != 0 || g.runs() != 0 {
				t.Fatalf("something was written or run: marker %q work %v runs %d", r.marker(), names(t, r.work), g.runs())
			}
			if len(names(t, filepath.Join(r.root, "homes"))) != 0 {
				t.Errorf("a private home was left: %v", names(t, filepath.Join(r.root, "homes")))
			}
		})
	}
}

// A repository over the bound is refused seed_too_large with nothing written; one exactly at the bound passes the preflight.
func TestASourceOverTheBoundIsRefusedWithNothingWritten(t *testing.T) {
	g := &fakeGit{}
	r := newRig(t, g)
	r.plainSource()
	if err := os.WriteFile(filepath.Join(r.source, "big"), make([]byte, 3<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	r.s.MaxBytes = 2 << 20
	err := r.s.Seed(context.Background(), r.req())
	if reason(err) != ReasonTooLarge {
		t.Fatalf("%v", err)
	}
	if r.marker() != "" || len(names(t, r.work)) != 0 || g.runs() != 0 {
		t.Fatalf("something was written: %q %v %d", r.marker(), names(t, r.work), g.runs())
	}
}

// The floor of git, and every other way the version can be wrong, refuse before anything is written.
func TestTheGitFloor(t *testing.T) {
	// ADR-022 A1 as amended by #1797 (b23ea8a, FIX-1797-2): git_too_old means only "git cannot run the seed's argv": a version that does not parse, or below the feature floor 2.30. It
	// is not a security floor (a distribution backports the 2024 fixes and keeps the number: Ubuntu 24.04 prints 2.43.0), so 2.43.0 and 2.45.1 are accepted.
	for v, want := range map[string]bool{
		"git version 2.43.0": true, "git version 2.45.1": true, "git version 2.45.0": true, "git version 2.44.0": true, "git version 2.39.3": true, "git version 2.50.1": true, "git version 3.0.0": true,
		"git version 2.30.0": true, "git version 2.30.9": true, "git version 2.31.0": true, "git version 2.45.1.windows.1": true,
		"git version 2.29.9": false, "git version 2.29.0": false, "git version 2.0.0": false, "git version 1.9.9": false, "git version 0.9.9": false,
		"git version 2.39.5 (Apple Git-154)": false, " ": false, "not git": false, "git version 2.x.1": false, "": false,
	} {
		g := &fakeGit{version: v}
		r := newRig(t, g)
		r.plainSource()
		g.run = goodRun(t)
		aclOK(t)
		if v == "" {
			g.version = " " // an empty version defaults to a good one in the fake
		}
		err := r.s.Seed(context.Background(), r.req())
		got := err == nil
		if got != want {
			t.Errorf("%q: seeded %v (%v), want %v", v, got, err, want)
		}
		if !want && (reason(err) != ReasonGitOld || r.marker() != "" || g.runs() != 0) {
			t.Errorf("%q: %v marker %q runs %d", v, err, r.marker(), g.runs())
		}
	}
	// the floor of production is the feature floor and nothing else
	if !FloorOK(2, 30, 0) || FloorOK(2, 29, 99) || !FloorOK(2, 43, 0) || !FloorOK(3, 0, 0) || FloorOK(1, 99, 99) {
		t.Error("FloorOK is not the feature floor 2.30")
	}
	g := &fakeGit{vErr: projects.ErrNotStarted}
	r := newRig(t, g)
	r.plainSource()
	if err := r.s.Seed(context.Background(), r.req()); reason(err) != ReasonGitUnavail || r.marker() != "" {
		t.Errorf("no git: %v", err)
	}
}

// A request that is not clean is refused whole.
func TestARequestThatIsNotCleanIsRefused(t *testing.T) {
	r := newRig(t, &fakeGit{})
	r.plainSource()
	for name, mut := range map[string]func(*Request){
		"relative dir":          func(q *Request) { q.Dir = "state/ws" },
		"unclean source":        func(q *Request) { q.Source = r.source + "/../widgets" },
		"relative source":       func(q *Request) { q.Source = "clones/widgets" },
		"source name not valid": func(q *Request) { q.Source = filepath.Join(r.cloneRoot, "Bad Name") },
		"remote org":            func(q *Request) { q.Remote = projects.Remote{Org: "Acme", Repo: "w"} },
		"remote repo":           func(q *Request) { q.Remote = projects.Remote{Org: "acme", Repo: "a/b"} },
		"remote empty":          func(q *Request) { q.Remote = projects.Remote{} },
		"container is bridge":   func(q *Request) { q.ContainerUID = uint32(os.Geteuid()) },
		"container is root":     func(q *Request) { q.ContainerUID = 0 },
	} {
		q := r.req()
		mut(&q)
		if err := r.s.Seed(context.Background(), q); reason(err) != ReasonInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, bad := range map[string]*Seeder{
		"no bound":      {Git: r.s.Git, HomeDir: r.s.HomeDir, BridgeUID: r.s.BridgeUID},
		"relative home": {Git: r.s.Git, HomeDir: "homes", MaxBytes: 1 << 20, BridgeUID: r.s.BridgeUID},
		"no git":        {HomeDir: r.s.HomeDir, MaxBytes: 1 << 20, BridgeUID: r.s.BridgeUID},
	} {
		if err := bad.Seed(context.Background(), r.req()); reason(err) != ReasonInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	if r.marker() != "" || len(names(t, r.work)) != 0 {
		t.Error("something was written")
	}
}

// A crash at every step: the next call, with the container still never started, seeds again and the copy is complete and only the new one.
func TestACrashAtEveryStepIsSeededAgainAndOnlyTheNewCopyIsLeft(t *testing.T) {
	aclOK(t)
	type step struct {
		name   string
		break_ func(t *testing.T, r *rig, g *fakeGit)
	}
	steps := []step{
		{"git fails after a partial clone", func(t *testing.T, r *rig, g *fakeGit) {
			g.run = func(_ context.Context, n int, spec projects.RunSpec) (projects.RunResult, error) {
				if n == 1 {
					os.WriteFile(filepath.Join(r.work, "PARTIAL"), []byte("x"), 0o644)
					return projects.RunResult{ExitCode: 128}, nil
				}
				return goodRun(t)(nil, n, spec)
			}
		}},
		{"git is lost after a partial clone", func(t *testing.T, r *rig, g *fakeGit) {
			g.run = func(_ context.Context, n int, spec projects.RunSpec) (projects.RunResult, error) {
				if n == 1 {
					os.WriteFile(filepath.Join(r.work, "PARTIAL"), []byte("x"), 0o644)
					return projects.RunResult{}, errors.New("lost")
				}
				return goodRun(t)(nil, n, spec)
			}
		}},
		{"set-url fails", func(t *testing.T, r *rig, g *fakeGit) {
			g.run = func(_ context.Context, n int, spec projects.RunSpec) (projects.RunResult, error) {
				res, err := goodRun(t)(nil, n, spec)
				if n == 2 {
					return projects.RunResult{ExitCode: 1}, nil
				}
				return res, err
			}
		}},
		{"the clone's origin is wrong", func(t *testing.T, r *rig, g *fakeGit) {
			g.run = func(_ context.Context, n int, spec projects.RunSpec) (projects.RunResult, error) {
				res, err := goodRun(t)(nil, n, spec)
				if n == 2 {
					os.WriteFile(filepath.Join(r.work, ".git", "config"), []byte("[remote \"origin\"]\n\turl = /a/host/path\n"), 0o644)
				}
				return res, err
			}
		}},
		{"the grant meets a second link", func(t *testing.T, r *rig, g *fakeGit) {
			g.run = func(_ context.Context, n int, spec projects.RunSpec) (projects.RunResult, error) {
				res, err := goodRun(t)(nil, n, spec)
				if n == 1 {
					outside := filepath.Join(r.root, "other-name")
					os.WriteFile(outside, []byte("o"), 0o644)
					os.Link(outside, filepath.Join(r.work, "README.md.link"))
				}
				return res, err
			}
		}},
	}
	for _, st := range steps {
		t.Run(st.name, func(t *testing.T) {
			g := &fakeGit{}
			r := newRig(t, g)
			r.plainSource()
			st.break_(t, r, g)
			err := r.s.Seed(context.Background(), r.req())
			if err == nil || r.marker() != "copying" {
				t.Fatalf("the broken step was not refused or the marker is %q: %v", r.marker(), err)
			}
			if ok, _ := Seeded(r.ws); ok {
				t.Fatal("a failed seed counts as seeded")
			}
			g.run = goodRun(t)
			if err := r.s.Seed(context.Background(), r.req()); err != nil {
				t.Fatalf("the second call: %v", err)
			}
			if r.marker() != "done" {
				t.Fatalf("marker %q", r.marker())
			}
			got := names(t, r.work)
			if strings.Join(got, ",") != ".git,README.md" {
				t.Fatalf("what the first call left was not removed: %v", got)
			}
		})
	}
}

// After the first start nothing is written and nothing is removed: a half-made copy is the container's now.
func TestAfterTheFirstStartNothingIsWrittenOrRemoved(t *testing.T) {
	g := &fakeGit{run: nil}
	r := newRig(t, g)
	r.plainSource()
	q := r.req()
	q.NeverStarted = false
	// no marker, empty work: nothing is written
	if err := r.s.Seed(context.Background(), q); reason(err) != ReasonStarted || r.marker() != "" || g.runs() != 0 {
		t.Fatalf("%v marker %q", err, r.marker())
	}
	// a marker copying and a partial tree: nothing is removed
	os.WriteFile(filepath.Join(r.ws, "seed"), []byte("copying\n"), 0o600)
	os.WriteFile(filepath.Join(r.work, "theirs"), []byte("x"), 0o644)
	if err := r.s.Seed(context.Background(), q); reason(err) != ReasonStarted {
		t.Fatalf("%v", err)
	}
	if got := names(t, r.work); len(got) != 1 || got[0] != "theirs" || r.marker() != "copying" {
		t.Fatalf("something was removed or changed: %v %q", got, r.marker())
	}
}

// work/ that holds something and has no marker is not the seed's to touch; a marker that is not one of the two words, or is not a plain file, is refused.
func TestAWorkDirectoryThatIsNotTheSeedsAndABadMarkerAreRefused(t *testing.T) {
	g := &fakeGit{}
	r := newRig(t, g)
	r.plainSource()
	os.WriteFile(filepath.Join(r.work, "theirs"), []byte("x"), 0o644)
	if err := r.s.Seed(context.Background(), r.req()); reason(err) != ReasonNotEmpty || r.marker() != "" || g.runs() != 0 {
		t.Fatalf("%v", err)
	}
	if got := names(t, r.work); len(got) != 1 {
		t.Fatalf("removed: %v", got)
	}
	for name, mk := range map[string]func(){
		"garbage":  func() { os.WriteFile(filepath.Join(r.ws, "seed"), []byte("finished\n"), 0o600) },
		"too long": func() { os.WriteFile(filepath.Join(r.ws, "seed"), []byte(strings.Repeat("done", 100)), 0o600) },
		"a link": func() {
			os.Remove(filepath.Join(r.ws, "seed"))
			os.WriteFile(filepath.Join(r.root, "elsewhere"), []byte("done\n"), 0o600)
			os.Symlink(filepath.Join(r.root, "elsewhere"), filepath.Join(r.ws, "seed"))
		},
		"a directory": func() { os.Remove(filepath.Join(r.ws, "seed")); os.Mkdir(filepath.Join(r.ws, "seed"), 0o700) },
	} {
		os.RemoveAll(filepath.Join(r.ws, "seed"))
		mk()
		if err := r.s.Seed(context.Background(), r.req()); reason(err) != ReasonMarker {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := Seeded(r.ws); reason(err) != ReasonMarker {
			t.Errorf("%s: Seeded: %v", name, err)
		}
	}
}

// A seed that does not finish in time is stopped; its half-made copy is removed by the next call.
func TestASeedThatTimesOutIsStoppedAndSeededAgain(t *testing.T) {
	aclOK(t)
	g := &fakeGit{}
	r := newRig(t, g)
	r.plainSource()
	r.s.Timeout = 50 * time.Millisecond
	g.run = func(ctx context.Context, n int, spec projects.RunSpec) (projects.RunResult, error) {
		if n == 1 {
			os.WriteFile(filepath.Join(r.work, "PARTIAL"), []byte("x"), 0o644)
			<-ctx.Done()
			return projects.RunResult{}, ctx.Err()
		}
		return goodRun(t)(ctx, n, spec)
	}
	if err := r.s.Seed(context.Background(), r.req()); reason(err) != ReasonTimeout || r.marker() != "copying" {
		t.Fatalf("%v %q", err, r.marker())
	}
	r.s.Timeout = time.Minute
	if err := r.s.Seed(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	if got := names(t, r.work); strings.Join(got, ",") != ".git,README.md" {
		t.Fatalf("%v", got)
	}
}

// A copy that grows past the bound while it is made is stopped: seed_too_large, and the half-made copy is removed at the next call.
func TestACopyThatGrowsPastTheBoundIsStopped(t *testing.T) {
	g := &fakeGit{}
	r := newRig(t, g)
	r.plainSource()
	r.s.MaxBytes = 1 << 20
	r.s.Timeout = 20 * time.Second // a monitor that does not fire ends the test by the timeout, not by the clock of the whole package
	g.run = func(ctx context.Context, n int, spec projects.RunSpec) (projects.RunResult, error) {
		os.WriteFile(filepath.Join(r.work, "BIG"), make([]byte, 2<<20), 0o644)
		<-ctx.Done()
		return projects.RunResult{}, ctx.Err()
	}
	if err := r.s.Seed(context.Background(), r.req()); reason(err) != ReasonTooLarge {
		t.Fatalf("%v", err)
	}
	if ok, _ := Seeded(r.ws); ok {
		t.Fatal("seeded")
	}
}

// A caller's cancelled context stops the seed and leaves the marker for the next call.
func TestACancelledContextStopsTheSeed(t *testing.T) {
	g := &fakeGit{}
	r := newRig(t, g)
	r.plainSource()
	ctx, cancel := context.WithCancel(context.Background())
	g.run = func(c context.Context, n int, spec projects.RunSpec) (projects.RunResult, error) {
		cancel()
		<-c.Done()
		return projects.RunResult{}, c.Err()
	}
	if err := r.s.Seed(ctx, r.req()); err == nil || r.marker() != "copying" {
		t.Fatalf("%v %q", err, r.marker())
	}
}

// Two seeds of one workspace at once run git once (the second waits and finds `done`).
func TestTwoSeedsOfOneWorkspaceRunGitOnce(t *testing.T) {
	aclOK(t)
	g := &fakeGit{}
	r := newRig(t, g)
	r.plainSource()
	good := goodRun(t)
	g.run = func(ctx context.Context, n int, spec projects.RunSpec) (projects.RunResult, error) {
		time.Sleep(30 * time.Millisecond)
		return good(ctx, n, spec)
	}
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = r.s.Seed(context.Background(), r.req()) }()
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			t.Errorf("%v", e)
		}
	}
	if g.runs() != 2 { // one clone and one set-url
		t.Fatalf("git ran %d times", g.runs())
	}
}

// A refusal carries a closed word and nothing else: no path, no text of git or of the repository.
func TestARefusalNeverCarriesAPathOrGitsText(t *testing.T) {
	g := &fakeGit{}
	r := newRig(t, g)
	r.plainSource()
	g.run = func(context.Context, int, projects.RunSpec) (projects.RunResult, error) {
		return projects.RunResult{ExitCode: 128}, nil
	}
	err := r.s.Seed(context.Background(), r.req())
	if err == nil {
		t.Fatal("no error")
	}
	for _, leak := range []string{r.root, r.source, "widgets", "acme"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("the refusal %q holds %q", err.Error(), leak)
		}
	}
	known := map[string]bool{ReasonInvalid: true, ReasonSource: true, ReasonTooLarge: true, ReasonGitOld: true, ReasonGitUnavail: true, ReasonFailed: true, ReasonTimeout: true, ReasonStarted: true, ReasonNotEmpty: true, ReasonMarker: true}
	if !known[reason(err)] {
		t.Errorf("an unknown word: %v", err)
	}
}

// A source that is not the Bridge's own is refused (a second user is not available to a test, so the owner of an entry is a seam).
func TestASourceOfAnotherUserIsRefused(t *testing.T) {
	g := &fakeGit{}
	r := newRig(t, g)
	r.plainSource()
	old := ownerOf
	ownerOf = func(fs.FileInfo) uint32 { return uint32(os.Geteuid()) + 1 }
	defer func() { ownerOf = old }()
	if err := r.s.Seed(context.Background(), r.req()); reason(err) != ReasonSource || g.runs() != 0 || r.marker() != "" {
		t.Fatalf("%v", err)
	}
}

// FIX-1821 (R1821-C P2-1, R1820-E P2-1): the proof that the container never ran is asked again after the copy and before the grant, and again before the marker `done`. A start in
// between (the console's Start with TF1c, any other starter) leaves the marker `copying`, writes no grant and no `done`.
func TestAStartDuringTheSeedIsSeenBeforeTheGrantAndBeforeDone(t *testing.T) {
	aclOK(t)
	for name, startedAt := range map[string]int{"after the copy, before the grant": 1, "after the grant, before done": 2} {
		for _, errMode := range []bool{false, true} {
			g := &fakeGit{}
			r := newRig(t, g)
			g.run = goodRun(t)
			r.plainSource()
			asks := 0
			req := r.req()
			req.Recheck = func(context.Context) (bool, error) {
				asks++
				if asks == startedAt {
					if errMode {
						return true, errors.New("the daemon cannot say") // an answer with an error is not a proof, whatever the bool says
					}
					return false, nil
				}
				return true, nil
			}
			err := r.s.Seed(context.Background(), req)
			if reason(err) != ReasonStarted || r.marker() != markerCopying || asks != startedAt {
				t.Fatalf("%s (error %v): %v, marker %q, asked %d", name, errMode, err, r.marker(), asks)
			}
			if i, lerr := docker.OSFS().Lstat(r.work); startedAt == 1 && lerr == nil {
				for _, e := range i.Access {
					if e.Tag == docker.ACLUser && e.ID == cuid {
						t.Errorf("%s: the grant was written before the check", name)
					}
				}
			}
			if ok, _ := Seeded(r.ws); ok {
				t.Errorf("%s: the workspace says it is seeded", name)
			}
			// the half-made copy is left as it is: the container may have written into it
			if _, serr := os.Stat(filepath.Join(r.work, ".git")); serr != nil {
				t.Errorf("%s: the copy was removed after a start: %v", name, serr)
			}
		}
	}
	// a healthy seed asks twice
	g := &fakeGit{}
	r := newRig(t, g)
	g.run = goodRun(t)
	r.plainSource()
	asks := 0
	req := r.req()
	req.Recheck = func(context.Context) (bool, error) { asks++; return true, nil }
	if err := r.s.Seed(context.Background(), req); err != nil || asks != 2 {
		t.Fatalf("%v, asked %d", err, asks)
	}
}

// A request without the re-check is not clean: the snapshot alone is not the proof.
func TestARequestWithoutTheRecheckIsRefused(t *testing.T) {
	g := &fakeGit{}
	r := newRig(t, g)
	r.plainSource()
	req := r.req()
	req.Recheck = nil
	if err := r.s.Seed(context.Background(), req); reason(err) != ReasonInvalid || g.runs() != 0 || r.marker() != "" {
		t.Fatalf("%v", err)
	}
}

// FIX-1821 (R1821-A P3-4, R1821-C P3-2): the copy is measured once more after git ends, so a copy that passed the bound between two polls is still refused.
func TestACopyThatPassedTheBoundBetweenTwoPollsIsRefused(t *testing.T) {
	aclOK(t)
	g := &fakeGit{}
	r := newRig(t, g)
	r.plainSource()
	r.s.MaxBytes = 1 << 20
	r.s.Poll = time.Hour // the monitor never looks
	good := goodRun(t)
	g.run = func(ctx context.Context, n int, spec projects.RunSpec) (projects.RunResult, error) {
		res, err := good(ctx, n, spec)
		if n == 1 {
			os.WriteFile(filepath.Join(r.work, "BIG"), make([]byte, 2<<20), 0o644)
		}
		return res, err
	}
	if err := r.s.Seed(context.Background(), r.req()); reason(err) != ReasonTooLarge || r.marker() != markerCopying {
		t.Fatalf("%v marker %q", err, r.marker())
	}
}

// State is the marker's word for the start guard: "" (none), "copying" or "done"; an unreadable marker is an error, never "none".
func TestTheSeedStateIsTheMarkersWordAndAnUnreadableMarkerIsAnError(t *testing.T) {
	r := newRig(t, &fakeGit{})
	if st, err := State(r.ws); err != nil || st != "" {
		t.Fatalf("no marker: %q %v", st, err)
	}
	for _, w := range []string{"copying", "done"} {
		os.WriteFile(filepath.Join(r.ws, "seed"), []byte(w+"\n"), 0o600)
		if st, err := State(r.ws); err != nil || st != w {
			t.Fatalf("%s: %q %v", w, st, err)
		}
	}
	os.WriteFile(filepath.Join(r.ws, "seed"), []byte("garbage\n"), 0o600)
	if _, err := State(r.ws); reason(err) != ReasonMarker {
		t.Fatalf("garbage: %v", err)
	}
	if _, err := State("relative"); reason(err) != ReasonInvalid {
		t.Fatalf("relative: %v", err)
	}
}

// reflogGit is the real git that, after its clone, leaves a reflog in the new .git as a git that ignored core.logAllRefUpdates=false would (review #1847 P3-W2-1).
type reflogGit struct{ *ExecGit }

func (g reflogGit) Run(ctx context.Context, spec projects.RunSpec) (projects.RunResult, error) {
	res, err := g.ExecGit.Run(ctx, spec)
	for _, a := range spec.Argv {
		if a == "clone" && err == nil && res.ExitCode == 0 {
			work := spec.Argv[len(spec.Argv)-1]
			_ = os.MkdirAll(filepath.Join(work, ".git", "logs", "refs", "heads"), 0o755)
			_ = os.WriteFile(filepath.Join(work, ".git", "logs", "HEAD"), []byte("0 0 root <root@host> 0 +0000\tclone: from "+work+"\n"), 0o644)
		}
	}
	return res, err
}

// The removal of .git/logs is pinned on its own: the config switch is one defence, this is the other, and a git that wrote a reflog anyway must not leave it in the workspace.
func TestAReflogThatGitWroteAnywayIsRemovedFromTheCopy(t *testing.T) {
	aclOK(t)
	r := newRig(t, nil)
	r.real()
	r.s.Git = reflogGit{realGit(t)}
	r.fillSource(filepath.Join(r.root, "SENTINEL"))
	if err := r.s.Seed(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(r.work, ".git", "logs")); err == nil {
		t.Error(".git/logs survived the seed")
	}
	if r.marker() != "done" {
		t.Errorf("marker %q", r.marker())
	}
}
