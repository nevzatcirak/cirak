package publish

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// PUB-1: the publication end to end with REAL git over local repositories (a bare "GitHub", the Bridge's clone, the agent's repository) and a fake bundler standing for the helper container.

const token = "TOKEN-CANARY-9f3a"

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = []string{"HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "PATH=/usr/bin:/bin", "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@a", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@a"}
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

func commit(t *testing.T, dir, file, body string) {
	t.Helper()
	p := filepath.Join(dir, file)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "work "+file)
}

// seenGit wraps ExecGit: it records every spec (the argv test and the canary read them) and reaches the local "GitHub" by rewriting the built URL.
type seenGit struct {
	mu     sync.Mutex
	specs  []GitSpec
	remote string
	real   *ExecGit
}

func (s *seenGit) Run(ctx context.Context, spec GitSpec) (GitResult, error) {
	s.mu.Lock()
	s.specs = append(s.specs, spec)
	s.mu.Unlock()
	pre := []string{spec.Argv[0], "-c", "url." + s.remote + ".insteadOf=https://github.com/org/repo.git"}
	for _, a := range spec.Argv { // only a git that talks to the remote may use the local path the URL is rewritten to; a bundle is read with the production's own protocol rules (review #2138 P2-3)
		if a == "https://github.com/org/repo.git" {
			pre = append(pre, "-c", "protocol.file.allow=always")
			break
		}
	}
	spec.Argv = append(pre, spec.Argv[1:]...)
	return s.real.Run(ctx, spec)
}

type bundlerFn func(t *testing.T, dir string) (string, docker.BundleOutcome)

type fakeBundler struct {
	t      *testing.T
	fn     bundlerFn
	asks   [][]string
	err    error              // when set, the provider's own refusal (a running workspace, say)
	freeze *docker.FreezeNote // when set, the note the provider writes for a workspace it paused
}

func (f *fakeBundler) Bundle(ctx context.Context, id workspace.ID, agent, base string, max int64, use func(string) error) (docker.BundleOutcome, error) {
	f.asks = append(f.asks, []string{string(id), agent, base})
	if f.freeze != nil { // FREEZE (task #2749): what the provider does for a running workspace
		if n := docker.FreezeNoteOf(ctx); n != nil {
			*n = *f.freeze
		}
	}
	if f.err != nil {
		return 0, f.err
	}
	dir := f.t.TempDir()
	path, out := f.fn(f.t, dir)
	if out != docker.BundleMade {
		return out, nil
	}
	return out, use(path)
}

type rig struct {
	t        *testing.T
	remote   string // the bare "GitHub"
	clone    string // the Bridge's clone
	agent    string // the agent's repository
	reg      string
	cfg      Config
	g        *seenGit
	b        *fakeBundler
	pub      *Publisher
	logs     *bytes.Buffer
	mainHead string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	base := t.TempDir()
	_ = os.Chmod(base, 0o700)
	r := &rig{t: t, remote: filepath.Join(base, "remote.git"), clone: filepath.Join(base, "clones", "proj"), agent: filepath.Join(base, "agent"), reg: filepath.Join(base, "reg")}
	_ = os.MkdirAll(filepath.Join(base, "clones"), 0o700)
	_ = os.MkdirAll(r.reg, 0o700)
	src := filepath.Join(base, "src")
	_ = os.Mkdir(src, 0o755)
	git(t, src, "init", "-q", "-b", "main")
	commit(t, src, "a.txt", "one\n")
	git(t, base, "clone", "-q", "--bare", src, r.remote)
	git(t, base, "clone", "-q", "--template=", r.remote, r.clone) // the Bridge's own clone has an empty template (ADR-033 section 5)
	git(t, base, "clone", "-q", "--no-local", r.clone, r.agent)
	git(t, r.clone, "remote", "set-url", "origin", "https://github.com/org/repo.git") // the Bridge's clone names the URL the Bridge built (verifyClone); the test runner rewrites it to the local remote
	git(t, r.agent, "switch", "-q", "-c", "cirak/a1")
	r.mainHead = git(t, r.remote, "rev-parse", "refs/heads/main")
	cred := filepath.Join(base, "cred")
	helper := filepath.Join(base, "helper.sh")
	_ = os.WriteFile(cred, []byte(token+"\n"), 0o600)
	_ = os.WriteFile(helper, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	r.cfg = Config{Enabled: true, CredentialFile: cred, Helper: helper, MaxBundleBytes: 1 << 20, MaxCommits: 50, MaxPaths: 100, MaxPerHour: 100, MaxObjectBytes: 16 << 20, RegistryDir: r.reg, CloneRoot: filepath.Dir(r.clone)}
	r.g = &seenGit{remote: r.remote, real: &ExecGit{Path: "/usr/bin/git"}}
	r.b = &fakeBundler{t: t, fn: r.bundleSince}
	r.logs = &bytes.Buffer{}
	r.pub = New(func() Config { return r.cfg }, r.b, r.g, slog.New(slog.NewTextHandler(r.logs, nil)))
	return r
}

// bundleSince is the helper's own bundle: the agent's branch since the repository's remote-tracking refs.
func (r *rig) bundleSince(t *testing.T, dir string) (string, docker.BundleOutcome) {
	p := filepath.Join(dir, "branch.bundle")
	git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "--not", "--remotes=origin")
	return p, docker.BundleMade
}

func (r *rig) req() Request {
	return Request{Principal: "chat", Project: "proj", Remote: projects.Remote{Org: "org", Repo: "repo"}, Workspace: "main", WorkspaceID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Agent: "a1"}
}

func (r *rig) remoteRef(ref string) string {
	c := exec.Command("git", "--git-dir="+r.remote, "rev-parse", "-q", "--verify", ref)
	b, _ := c.Output()
	return strings.TrimSpace(string(b))
}

// last is the test's view of the rig's one workspace
func (r record) last(ws, agent string) string {
	c, _, _ := r.lookup("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", ws, agent)
	return c
}

func word(e *Error) string {
	if e == nil {
		return ""
	}
	return e.Word
}

func TestAnAgentsCommitsArePublishedUnderTheBridgesNameAndNothingElseMoves(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	commit(t, r.agent, "f2.txt", "2\n")
	tip := git(t, r.agent, "rev-parse", "HEAD")
	res, err := r.pub.Publish(context.Background(), r.req())
	if err != nil {
		t.Fatal(err)
	}
	if res.Branch != "feat/cirak-main" || res.Tip != tip || res.Commits != 2 || res.Base != r.mainHead || res.Bytes <= 0 {
		t.Errorf("%+v", res)
	}
	if got := r.remoteRef("refs/heads/feat/cirak-main"); got != tip {
		t.Errorf("the remote branch is %q, want %q", got, tip)
	}
	if got := r.remoteRef("refs/heads/main"); got != r.mainHead {
		t.Errorf("main moved to %q", got)
	}
	if got := git(t, r.clone, "rev-parse", "refs/cirak/published/main/a1"); got != tip {
		t.Errorf("published ref %q", got)
	}
	if out := exec.Command("git", "--git-dir="+filepath.Join(r.clone, ".git"), "rev-parse", "-q", "--verify", "refs/cirak/incoming/main/a1"); out.Run() == nil {
		t.Error("the incoming ref was left")
	}
	rec, e := loadRecord(r.reg, "proj")
	if e != nil || rec.last("main", "a1") != tip {
		t.Errorf("record %+v %v", rec, e)
	}
	if fi, _ := os.Stat(filepath.Join(r.reg, "proj", recordFile)); fi == nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("record file %v", fi)
	}
	if !strings.Contains(r.logs.String(), "workspace_publish") || !strings.Contains(r.logs.String(), "outcome=pushed") || !strings.Contains(r.logs.String(), "owner=default") { // owner: ADR-042 M0
		t.Errorf("audit: %s", r.logs.String())
	}
	// the second publication goes from the recorded commit, and the remote branch (the Bridge's own) is moved forward
	commit(t, r.agent, "f3.txt", "3\n")
	tip2 := git(t, r.agent, "rev-parse", "HEAD")
	r.b.fn = func(t *testing.T, dir string) (string, docker.BundleOutcome) {
		p := filepath.Join(dir, "branch.bundle")
		git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "^"+tip)
		return p, docker.BundleMade
	}
	res, err = r.pub.Publish(context.Background(), r.req())
	if err != nil || res.Tip != tip2 || res.Base != tip || res.Commits != 1 {
		t.Fatalf("second: %+v %v", res, err)
	}
	if last := r.b.asks[len(r.b.asks)-1]; last[2] != tip {
		t.Errorf("the second bundle was asked since %q, want the recorded commit", last[2])
	}
	if got := r.remoteRef("refs/heads/feat/cirak-main"); got != tip2 {
		t.Errorf("remote %q", got)
	}
}

func TestNoTokenReachesAnArgumentAnEnvironmentTheLogOrTheAnswer(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	res, err := r.pub.Publish(context.Background(), r.req())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range r.g.specs {
		all := strings.Join(s.Argv, "\x00") + "\x00" + strings.Join(s.Env, "\x00") + s.Dir
		if strings.Contains(all, token) || strings.Contains(all, r.cfg.CredentialFile) {
			t.Errorf("a git was given the token or its file: %v", s.Argv)
		}
	}
	if strings.Contains(r.logs.String(), token) || strings.Contains(r.logs.String(), r.cfg.CredentialFile) || strings.Contains(strings.Join([]string{res.Branch, res.Base, res.Tip}, " "), token) {
		t.Error("the token reached the log or the answer")
	}
	if cfg, _ := os.ReadFile(filepath.Join(r.clone, ".git", "config")); strings.Contains(string(cfg), "helper") || strings.Contains(string(cfg), token) {
		t.Errorf("the clone's configuration names a helper or a token: %s", cfg)
	}
}

// The argv test: whatever the publisher starts, no git carries a force, a delete, a mirror, an "all", a tag, a "+" refspec or a name that is not below cirak/; the push is one and fixed.
func TestNoGitOfAPublicationCanForceDeleteMirrorOrReachMain(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	pushes := 0
	for _, s := range r.g.specs {
		for i, a := range s.Argv {
			switch {
			case a == "--force", a == "-f", a == "--force-with-lease", strings.HasPrefix(a, "--force-with-lease="), a == "--delete", a == "-d" && i > 0 && s.Argv[i-1] == "push",
				a == "--mirror", a == "--all", a == "--tags", a == "--prune", a == "--no-verify" && false:
				t.Errorf("a forbidden word %q in %v", a, s.Argv)
			}
			if strings.HasPrefix(a, "+") && !regexp.MustCompile(`^\+refs/heads/(cirak/|(feat|fix|docs|refactor|test|perf|chore)/cirak-)`).MatchString(a) { // the one forced update is the Bridge's OWN incoming ref in its own clone
				t.Errorf("a forced refspec %q in %v", a, s.Argv)
			}
			if strings.Contains(a, ":refs/heads/") && !strings.HasSuffix(a, ":refs/heads/feat/cirak-main") && strings.Contains(strings.Join(s.Argv, " "), " push ") {
				t.Errorf("a push to %q", a)
			}
		}
		for i, a := range s.Argv {
			if a == "push" && i > 0 {
				pushes++
				want := PushArgs(projects.Remote{Org: "org", Repo: "repo"}, "refs/cirak/incoming/main/a1", "feat/cirak-main")
				got := s.Argv[i:]
				if strings.Join(got, "|") != strings.Join(want, "|") || strings.Contains(strings.Join(got, " "), "main:") {
					t.Errorf("the push is %v, want %v", got, want)
				}
			}
		}
	}
	if pushes != 1 {
		t.Errorf("%d pushes", pushes)
	}
	want := []string{"push", "--atomic", "--no-follow-tags", "--", "https://github.com/org/repo.git", "refs/cirak/incoming/main/a1:refs/heads/feat/cirak-main"}
	if got := PushArgs(projects.Remote{Org: "org", Repo: "repo"}, "refs/cirak/incoming/main/a1", "feat/cirak-main"); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("PushArgs %v", got)
	}
	for _, a := range PushArgs(projects.Remote{Org: "org", Repo: "repo"}, "refs/cirak/incoming/x/y", "cirak/x/y") {
		if strings.HasPrefix(a, "+") {
			t.Errorf("push element %q", a)
		}
	}
}

// The table of hostile bundles: each is refused with its word and nothing reaches the remote.
func TestTheTableOfHostileBundles(t *testing.T) {
	type tc struct {
		name  string
		want  string
		setup func(r *rig)                         // before the bundle is made
		make  func(t *testing.T, r *rig, p string) // the bundle at p
		out   docker.BundleOutcome                 // when not made
		cfg   func(c *Config)
	}
	std := func(t *testing.T, r *rig, p string) {
		git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "--not", "--remotes=origin")
	}
	cases := []tc{
		{name: "a second branch", want: WordBadBundle, setup: func(r *rig) { git(r.t, r.agent, "branch", "other") }, make: func(t *testing.T, r *rig, p string) {
			git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "refs/heads/other", "--not", "--remotes=origin")
		}},
		{name: "main in the bundle", want: WordBadBundle, setup: func(r *rig) {
			git(r.t, r.agent, "switch", "-q", "main")
			commit(r.t, r.agent, "m.txt", "main moved\n")
			git(r.t, r.agent, "switch", "-q", "cirak/a1")
		}, make: func(t *testing.T, r *rig, p string) {
			git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "refs/heads/main", "--not", "--remotes=origin")
		}},
		{name: "a tag", want: WordBadBundle, setup: func(r *rig) { git(r.t, r.agent, "tag", "v1") }, make: func(t *testing.T, r *rig, p string) {
			git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "refs/tags/v1", "--not", "--remotes=origin")
		}},
		{name: "another branch name", want: WordBadBundle, setup: func(r *rig) { git(r.t, r.agent, "branch", "cirak/a2") }, make: func(t *testing.T, r *rig, p string) {
			git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a2", "--not", "--remotes=origin")
		}},
		{name: "no prerequisite: the whole history", want: WordBadBundle, make: func(t *testing.T, r *rig, p string) { git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1") }},
		{name: "a prerequisite the Bridge does not have", want: WordNotDescendant, setup: func(r *rig) {
			git(r.t, r.agent, "checkout", "-q", "--orphan", "alien")
			git(r.t, r.agent, "rm", "-rf", "-q", ".")
			commit(r.t, r.agent, "x.txt", "alien\n")
			commit(r.t, r.agent, "y.txt", "alien\n")
			git(r.t, r.agent, "branch", "-f", "cirak/a1", "alien")
			git(r.t, r.agent, "switch", "-q", "cirak/a1")
		}, make: func(t *testing.T, r *rig, p string) {
			git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "^refs/heads/cirak/a1~1")
		}},
		{name: "a truncated pack", want: WordBadBundle, make: func(t *testing.T, r *rig, p string) {
			std(t, r, p)
			b, _ := os.ReadFile(p)
			_ = os.WriteFile(p, b[:len(b)-40], 0o644)
		}},
		{name: "not a bundle", want: WordBadBundle, make: func(t *testing.T, r *rig, p string) { _ = os.WriteFile(p, []byte("not a bundle at all\n"), 0o644) }},
		{name: "an empty file", want: WordBadBundle, make: func(t *testing.T, r *rig, p string) { _ = os.WriteFile(p, nil, 0o644) }},
		{name: "a link", want: WordBadBundle, make: func(t *testing.T, r *rig, p string) {
			std(t, r, p+".real")
			_ = os.Symlink(p+".real", p)
		}},
		{name: "over its byte bound", want: WordBadBundle, cfg: func(c *Config) { c.MaxBundleBytes = 50 }, make: std},
		{name: "a prerequisite the clone has but its default branch does not", want: WordNotDescendant, setup: func(r *rig) {
			git(r.t, r.clone, "switch", "-q", "-c", "side")
			commit(r.t, r.clone, "side.txt", "side\n")
			side := git(r.t, r.clone, "rev-parse", "HEAD")
			git(r.t, r.clone, "switch", "-q", "main")
			git(r.t, r.agent, "fetch", "-q", r.clone, "side")
			git(r.t, r.agent, "checkout", "-q", "-B", "cirak/a1", side)
			commit(r.t, r.agent, "g.txt", "x\n")
		}, make: func(t *testing.T, r *rig, p string) {
			git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "^refs/heads/cirak/a1~1")
		}},
		{name: "a workflow change", want: WordWorkflowChange, setup: func(r *rig) { commit(r.t, r.agent, ".github/workflows/ci.yml", "on: push\n") }, make: std},
		{name: "a dependabot change", want: WordWorkflowChange, setup: func(r *rig) { commit(r.t, r.agent, ".github/dependabot.yml", "version: 2\n") }, make: std},
		{name: "a workflow change under a deep path later in the history", want: WordWorkflowChange, setup: func(r *rig) {
			commit(r.t, r.agent, ".github/workflows/sub/x.yml", "x\n")
			commit(r.t, r.agent, "later.txt", "x\n")
		}, make: std},
		{name: "more commits than allowed", want: WordTooBig, setup: func(r *rig) {
			for i := 0; i < 4; i++ {
				commit(r.t, r.agent, "c"+string(rune('a'+i)), "x\n")
			}
		}, cfg: func(c *Config) { c.MaxCommits = 3 }, make: std},
		{name: "more changed paths than allowed", want: WordTooBig, setup: func(r *rig) {
			for i := 0; i < 6; i++ {
				_ = os.WriteFile(filepath.Join(r.agent, "p"+string(rune('a'+i))), []byte("x"), 0o644)
			}
			git(r.t, r.agent, "add", "-A")
			git(r.t, r.agent, "commit", "-q", "-m", "many")
		}, cfg: func(c *Config) { c.MaxPaths = 5 }, make: std},
		{name: "a name the Bridge did not make", want: WordNameTaken, setup: func(r *rig) {
			git(r.t, r.remote, "branch", "feat/cirak-main", r.mainHead)
		}, make: std},
		{name: "nothing new (the helper says so)", want: WordNoCommits, out: docker.BundleNothingNew},
		{name: "no branch (the helper says so)", want: WordNotFound, out: docker.BundleNoBranch},
		{name: "no repository for the agent (the helper says so)", want: WordNotFound, out: docker.BundleNoRepo},
		{name: "the helper's bound", want: WordTooBig, out: docker.BundleTooBig},
		{name: "off", want: WordOff, cfg: func(c *Config) { c.Enabled = false }, make: std},
		{name: "no credential file", want: WordNoCredential, cfg: func(c *Config) { c.CredentialFile = "" }, make: std},
		{name: "a credential file others can read", want: WordNoCredential, cfg: func(c *Config) { _ = os.Chmod(c.CredentialFile, 0o644) }, make: std},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			commit(t, r.agent, "f1.txt", "1\n")
			if c.setup != nil {
				c.setup(r)
			}
			if c.cfg != nil {
				c.cfg(&r.cfg)
			}
			r.b.fn = func(t *testing.T, dir string) (string, docker.BundleOutcome) {
				if c.make == nil {
					return "", c.out
				}
				p := filepath.Join(dir, "branch.bundle")
				c.make(t, r, p)
				return p, docker.BundleMade
			}
			before := r.remoteRef("refs/heads/feat/cirak-main")
			_, err := r.pub.Publish(context.Background(), r.req())
			if word(err) != c.want {
				t.Fatalf("refused with %q, want %q", word(err), c.want)
			}
			if after := r.remoteRef("refs/heads/feat/cirak-main"); after != before {
				t.Errorf("the remote branch moved from %q to %q", before, after)
			}
			if got := r.remoteRef("refs/heads/main"); got != r.mainHead {
				t.Errorf("main moved")
			}
			if rec, _ := loadRecord(r.reg, "proj"); rec.last("main", "a1") != "" {
				t.Error("a refusal was recorded as a publication")
			}
			if !strings.Contains(r.logs.String(), "outcome=refused:"+c.want) {
				t.Errorf("audit: %s", r.logs.String())
			}
			for _, s := range r.g.specs {
				for _, a := range s.Argv {
					if a == "push" && c.want != WordNameTaken {
						t.Errorf("a push was started for a refused bundle")
					}
				}
			}
		})
	}
}

func TestABranchThatDoesNotDescendFromTheLastPublicationIsRefused(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	published := r.remoteRef("refs/heads/feat/cirak-main")
	// the agent rewrote history: its branch no longer holds the published commit, and the bundle (since the original base) does not list it as a prerequisite
	git(t, r.agent, "reset", "-q", "--hard", "HEAD~1")
	commit(t, r.agent, "g1.txt", "rewritten\n")
	_, err := r.pub.Publish(context.Background(), r.req())
	if word(err) != WordNotDescendant {
		t.Fatalf("%q", word(err))
	}
	if got := r.remoteRef("refs/heads/feat/cirak-main"); got != published {
		t.Errorf("the remote branch was rewritten: %q", got)
	}
}

func TestAnOwnedNameThatMovedOnTheRemoteIsNotTouched(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	// someone pushed to the Bridge's branch meanwhile
	other := filepath.Join(t.TempDir(), "other")
	git(t, filepath.Dir(other), "clone", "-q", r.remote, other)
	git(t, other, "switch", "-q", "feat/cirak-main")
	commit(t, other, "theirs.txt", "x\n")
	git(t, other, "push", "-q", "origin", "HEAD")
	theirs := r.remoteRef("refs/heads/feat/cirak-main")
	tip := git(t, r.agent, "rev-parse", "HEAD")
	commit(t, r.agent, "f2.txt", "2\n")
	r.b.fn = func(t *testing.T, dir string) (string, docker.BundleOutcome) {
		p := filepath.Join(dir, "branch.bundle")
		git(t, r.agent, "bundle", "create", p, "refs/heads/cirak/a1", "^"+tip)
		return p, docker.BundleMade
	}
	_, err := r.pub.Publish(context.Background(), r.req())
	if word(err) != WordNameTaken {
		t.Fatalf("%q", word(err))
	}
	if got := r.remoteRef("refs/heads/feat/cirak-main"); got != theirs {
		t.Error("the remote branch was touched")
	}
}

func TestTheNamesAreBuiltHereAndTheLimitsHold(t *testing.T) {
	for _, c := range []struct{ ws, agent, want string }{
		{"main", "a1", "cirak/main/a1"}, {"Main", "a1", ""}, {"main", "A1", ""}, {"main", "a/../b", ""}, {"main", "", ""}, {"", "a1", ""}, {"ma in", "a1", ""}, {"main", "a1.lock", ""},
		{strings.Repeat("a", 33), "a1", ""}, {"main", strings.Repeat("a", 17), ""}, {"-x", "a1", ""}, {"main", "-x", ""}, {"main", "a1@{", ""}, {"main", "main", "cirak/main/main"},
	} {
		if got := BranchName(c.ws, c.agent); got != c.want {
			t.Errorf("BranchName(%q,%q) = %q, want %q", c.ws, c.agent, got, c.want)
		}
	}
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	r.cfg.MaxPerHour = 1
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordLimit {
		t.Errorf("second in the hour: %q", word(err))
	}
	r.pub.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) == WordLimit {
		t.Error("the limit did not lapse")
	}
	bad := r.req()
	bad.Agent = "A/../x"
	if _, err := r.pub.Publish(context.Background(), bad); word(err) != WordBadBundle {
		t.Errorf("a bad name: %q", word(err))
	}
	bad = r.req()
	bad.Project = "../x"
	if _, err := r.pub.Publish(context.Background(), bad); word(err) != WordBadBundle {
		t.Errorf("a bad project: %q", word(err))
	}
}

func TestASecondPublicationOfTheSameProjectAtTheSameTimeIsBusy(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	in, release := make(chan struct{}), make(chan struct{})
	r.b.fn = func(t *testing.T, dir string) (string, docker.BundleOutcome) {
		close(in)
		<-release
		return "", docker.BundleNothingNew
	}
	done := make(chan *Error)
	go func() { _, e := r.pub.Publish(context.Background(), r.req()); done <- e }()
	<-in
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordBusy {
		t.Errorf("%q", word(err))
	}
	close(release)
	if e := <-done; word(e) != WordNoCommits {
		t.Errorf("%q", word(e))
	}
}

func TestTheRecordRefusesWhatTheBridgeNeverWrote(t *testing.T) {
	dir := t.TempDir()
	_ = os.Mkdir(filepath.Join(dir, "p"), 0o700)
	for name, body := range map[string]string{
		"unknown field": `{"v":2,"entries":{},"x":1}`, "bad commit": `{"v":2,"entries":{"ws_a/a1":{"name":"main","commit":"zz","at":"x"}}}`, "bad pending": `{"v":2,"entries":{"ws_a/a1":{"name":"main","pending":"zz","at":"x"}}}`,
		"no commit and no pending": `{"v":2,"entries":{"ws_a/a1":{"name":"main","at":"x"}}}`, "bad name": `{"v":2,"entries":{"ws_a/a1":{"name":"Main X","commit":"` + strings.Repeat("a", 40) + `","at":"x"}}}`,
		"version 1": `{"v":1,"entries":{}}`, "version": `{"v":3,"entries":{}}`, "trailing": `{"v":2,"entries":{}} {}`,
	} {
		_ = os.WriteFile(filepath.Join(dir, "p", recordFile), []byte(body), 0o600)
		if _, err := loadRecord(dir, "p"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	_ = os.Remove(filepath.Join(dir, "p", recordFile))
	_ = os.Symlink("/etc/passwd", filepath.Join(dir, "p", recordFile))
	if _, err := loadRecord(dir, "p"); err == nil {
		t.Error("a link accepted")
	}
}

// The base the Bridge asked for must be among the prerequisites: a helper that ignores it (a bundle of everything since the clone's refs) is refused, though its tip does descend from the last publication.
func TestABundleThatIgnoresTheBaseTheBridgeAskedForIsRefused(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	if _, err := r.pub.Publish(context.Background(), r.req()); err != nil {
		t.Fatal(err)
	}
	commit(t, r.agent, "f2.txt", "2\n") // r.b.fn is still the "since the remote-tracking refs" bundle: it does not list the last publication as a prerequisite
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordNotDescendant {
		t.Fatalf("%q", word(err))
	}
}

// FREEZE (task #2749, D219 (1)): a workspace the provider paused for the bundle is told in the answer, in whole milliseconds, at least 1; a stopped one is told as 0.
func TestThePublicationSaysHowLongTheWorkspaceWasPaused(t *testing.T) {
	for name, c := range map[string]struct {
		note *docker.FreezeNote
		want int64
	}{
		"a stopped workspace":      {nil, 0},
		"a note that says no":      {&docker.FreezeNote{Paused: false, Millis: 900}, 0},
		"paused 3 seconds":         {&docker.FreezeNote{Paused: true, Millis: 3000}, 3000},
		"paused less than a milli": {&docker.FreezeNote{Paused: true, Millis: 0}, 1},
	} {
		r := newRig(t)
		r.b.freeze = c.note
		commit(t, r.agent, "f1.txt", "1\n")
		res, err := r.pub.Publish(context.Background(), r.req())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.WorkspacePausedMS != c.want {
			t.Errorf("%s: %d ms, want %d", name, res.WorkspacePausedMS, c.want)
		}
	}
}
