// Package publish is PUB-1 of ADR-022 Amendment A3 (task #2137): the Bridge publishes the branch an agent worked on, and only that branch, to the project's own GitHub repository, under a name
// the Bridge builds (cirak/<workspace>/<agent>), never main and never by force. The bundle comes from a helper container (docker.Provider.Bundle); everything after it happens here, on the
// Bridge's side, in the Bridge's own clone, in the same closed git environment as the refresh. The credential is a separate Bridge-held token read only through git's credential-helper
// protocol; it is never in an argument list, an environment, a URL, the clone's configuration, a log or an answer.
package publish

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// The closed words of a refusal (A3 section 7), each with its one fixed sentence.
const (
	WordOff               = "publish_off"
	WordNotGranted        = "publish_not_granted"
	WordNoCredential      = "publish_no_credential"
	WordCredentialRefused = "publish_credential_rejected"
	WordBusy              = "publish_busy"
	WordLimit             = "publish_limit"
	WordNoCommits         = "publish_no_commits"
	WordBadBundle         = "publish_bad_bundle"
	WordNotDescendant     = "publish_not_descendant"
	WordTooBig            = "publish_too_big"
	WordWorkflowChange    = "publish_workflow_change"
	WordNameTaken         = "publish_name_taken"
	WordRemoteChanged     = "publish_remote_changed"
	WordProtected         = "publish_protected"
	WordUnreachable       = "publish_unreachable"
)

var sentences = map[string]string{
	WordOff:               "publishing a branch is not turned on",
	WordNotGranted:        "this principal may not publish a branch",
	WordNoCredential:      "the publish credential is not set up",
	WordCredentialRefused: "GitHub did not accept the publish credential",
	WordBusy:              "this project is being published or removed; try again",
	WordLimit:             "too many publications this hour",
	WordNoCommits:         "nothing new on the agent's branch",
	WordBadBundle:         "the agent's branch could not be accepted as a safe bundle",
	WordNotDescendant:     "the agent's branch does not descend from a commit the Bridge knows",
	WordTooBig:            "the agent's branch is larger than a publication may be",
	WordWorkflowChange:    "this branch changes the repository's CI workflows; the Bridge's token has no right to, and does not publish them: push it by hand",
	WordNameTaken:         "a branch of that name exists that the Bridge did not make",
	WordRemoteChanged:     "the remote branch changed or refused the push; nothing was forced",
	WordProtected:         "the target is protected",
	WordUnreachable:       "GitHub could not be reached",
}

// Error is a refusal or a failure with its closed word.
type Error struct{ Word string }

func (e *Error) Error() string { return e.Word + ": " + sentences[e.Word] }

// Sentence is the fixed sentence of the word.
func (e *Error) Sentence() string { return sentences[e.Word] }

func fail(w string) *Error { return &Error{Word: w} }

// Config is what the publisher reads at every call.
type Config struct {
	Enabled        bool
	CredentialFile string // the Bridge-held write token (0600)
	Helper         string // the credential helper that reads CredentialFile (absolute, operator-installed, checked like projects.credential_helper)
	MaxBundleBytes int64  // publish.max_bundle_bytes, default 64 MiB
	MaxCommits     int    // publish.max_commits, default 200
	MaxPaths       int    // changed paths, 5000
	MaxPerHour     int    // publish.max_per_hour, default 10
	RegistryDir    string // where published.json and the private git homes are
	CloneRoot      string // <clone_root>/<project> is the Bridge's clone
}

// Defaults of the bounds (A3 section 3 and 8).
const (
	DefaultMaxBundleBytes = 64 << 20
	DefaultMaxCommits     = 200
	DefaultMaxPaths       = 5000
	DefaultMaxPerHour     = 10
	MaxPublishTime        = 120 * time.Second
)

// Bundler is the provider's closed call (docker.Provider.Bundle).
type Bundler interface {
	Bundle(ctx context.Context, id workspace.ID, agent, base string, maxBytes int64, use func(path string) error) (docker.BundleOutcome, error)
}

// GitSpec is one git invocation: the COMPLETE environment, nothing inherited.
type GitSpec struct {
	Argv []string // Argv[0] is the literal "git"
	Env  []string
	Dir  string
}

// GitResult is git's exit status and its standard output, cut off at MaxGitOutput; its standard error is discarded.
type GitResult struct {
	ExitCode int
	Stdout   []byte
}

// MaxGitOutput bounds what the Bridge reads of one git's output.
const MaxGitOutput = 1 << 20

// Git starts git. ExecGit is the production one; a test may wrap it (to reach a local remote) but never to see a token.
type Git interface {
	Run(ctx context.Context, spec GitSpec) (GitResult, error)
}

// ExecGit runs the git binary at Path directly (never a shell), with exactly spec.Env, in its own process group.
type ExecGit struct{ Path string }

type capWriter struct {
	b    bytes.Buffer
	over bool
}

func (c *capWriter) Write(p []byte) (int, error) {
	if c.b.Len()+len(p) > MaxGitOutput {
		c.over = true
		return len(p), nil
	}
	return c.b.Write(p)
}

// Run implements Git.
func (g *ExecGit) Run(ctx context.Context, spec GitSpec) (GitResult, error) {
	if g == nil || g.Path == "" || len(spec.Argv) == 0 {
		return GitResult{}, errors.New("git could not be started")
	}
	cmd := exec.Command(g.Path, spec.Argv[1:]...)
	cmd.Args[0] = spec.Argv[0]
	cmd.Env = append(make([]string, 0, len(spec.Env)), spec.Env...)
	cmd.Dir = spec.Dir
	out := &capWriter{}
	cmd.Stdout, cmd.Stderr = out, io.Discard
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return GitResult{}, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var ee *exec.ExitError
		switch {
		case err == nil:
			return GitResult{Stdout: out.b.Bytes()}, nil
		case errors.As(err, &ee):
			return GitResult{ExitCode: ee.ExitCode(), Stdout: out.b.Bytes()}, nil
		}
		return GitResult{}, err
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		return GitResult{}, ctx.Err()
	}
}

// Request is one publication. Workspace is the workspace's name in its project, WorkspaceID its id, Remote the project's own remote from the registry: none of them comes from Chat except which
// project, workspace and agent.
type Request struct {
	Principal   string
	Project     string
	Remote      projects.Remote
	Workspace   string
	WorkspaceID workspace.ID
	Agent       string
}

// Result is a successful publication.
type Result struct {
	Branch  string // cirak/<workspace>/<agent>
	Base    string
	Tip     string
	Commits int
	Bytes   int64
}

var (
	nameShape  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	agentShape = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)
	oidShape   = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Publisher publishes branches. Its zero value is not usable: use New.
type Publisher struct {
	cfg  func() Config
	b    Bundler
	git  Git
	now  func() time.Time
	log  *slog.Logger
	mu   sync.Mutex
	busy map[string]*sync.Mutex
	hist []time.Time
}

// New builds a Publisher. cfg is read at every call.
func New(cfg func() Config, b Bundler, g Git, log *slog.Logger) *Publisher {
	if log == nil {
		log = slog.Default()
	}
	return &Publisher{cfg: cfg, b: b, git: g, now: time.Now, log: log, busy: map[string]*sync.Mutex{}}
}

func (p *Publisher) lockFor(project string) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	m := p.busy[project]
	if m == nil {
		m = &sync.Mutex{}
		p.busy[project] = m
	}
	return m
}

// allow counts one publication in the last hour against the limit.
func (p *Publisher) allow(limit int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	cut := p.now().Add(-time.Hour)
	k := p.hist[:0]
	for _, t := range p.hist {
		if t.After(cut) {
			k = append(k, t)
		}
	}
	p.hist = k
	if len(p.hist) >= limit {
		return false
	}
	p.hist = append(p.hist, p.now())
	return true
}

// BranchName builds the remote branch name from validated parts, or "" when a part is not of its shape.
func BranchName(ws, agent string) string {
	if !nameShape.MatchString(ws) || !agentShape.MatchString(agent) {
		return ""
	}
	return "cirak/" + ws + "/" + agent
}

// Publish publishes the agent's branch. The refusal or failure is a closed word; the audit line is written whatever the outcome.
func (p *Publisher) Publish(ctx context.Context, req Request) (res Result, err *Error) {
	cfg := p.cfg()
	branch := BranchName(req.Workspace, req.Agent)
	defer func() {
		out := "pushed"
		if err != nil {
			out = "refused:" + err.Word
		}
		p.audit(req, branch, res, out)
	}()
	if !cfg.Enabled {
		return res, fail(WordOff)
	}
	if branch == "" || req.Project == "" || ctx.Err() != nil || filepath.Base(req.Project) != req.Project || req.Project == ".." || req.Project == "." {
		return res, fail(WordBadBundle)
	}
	if projects.CheckCredential(&projects.Config{CredentialFile: cfg.CredentialFile, CredentialHelper: cfg.Helper}) != nil || cfg.CredentialFile == "" || cfg.Helper == "" {
		return res, fail(WordNoCredential)
	}
	if cfg.MaxBundleBytes <= 0 || cfg.MaxCommits <= 0 || cfg.MaxPaths <= 0 || cfg.MaxPerHour <= 0 || cfg.RegistryDir == "" || cfg.CloneRoot == "" {
		return res, fail(WordOff)
	}
	lk := p.lockFor(req.Project)
	if !lk.TryLock() {
		return res, fail(WordBusy)
	}
	defer lk.Unlock()
	if !p.allow(cfg.MaxPerHour) {
		return res, fail(WordLimit)
	}
	ctx, cancel := context.WithTimeout(ctx, MaxPublishTime)
	defer cancel()

	rec, rerr := loadRecord(cfg.RegistryDir, req.Project)
	if rerr != nil {
		return res, fail(WordBadBundle)
	}
	last := rec.last(req.Workspace, req.Agent)
	base := "-"
	if last != "" {
		base = last
	}
	var bytesN int64
	var out Result
	var perr *Error
	outcome, berr := p.b.Bundle(ctx, req.WorkspaceID, req.Agent, base, cfg.MaxBundleBytes, func(path string) error {
		out, bytesN, perr = p.accept(ctx, cfg, req, branch, last, path)
		return nil
	})
	switch {
	case berr != nil:
		return res, fail(WordUnreachable) // the provider's own refusal is its own closed answer; the publisher's word is the one fixed here
	case outcome == docker.BundleNothingNew, outcome == docker.BundleNoBranch, outcome == docker.BundleNoRepo:
		return res, fail(WordNoCommits)
	case outcome == docker.BundleTooBig:
		return res, fail(WordTooBig)
	}
	if perr != nil {
		return res, perr
	}
	out.Bytes = bytesN
	return out, nil
}

// copyBundle copies the helper's file into a private directory of the Bridge, through an os.Root, a regular file within the bound.
func copyBundle(src, dstDir string, max int64) (string, int64, error) {
	root, err := os.OpenRoot(filepath.Dir(src))
	if err != nil {
		return "", 0, err
	}
	defer root.Close()
	name := filepath.Base(src)
	li, err := root.Lstat(name)
	if err != nil || !li.Mode().IsRegular() || li.Size() > max {
		return "", 0, errors.New("not a regular file within the bound")
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !os.SameFile(li, fi) || !fi.Mode().IsRegular() || fi.Size() > max {
		return "", 0, errors.New("the file changed")
	}
	dst := filepath.Join(dstDir, "branch.bundle")
	w, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", 0, err
	}
	n, err := io.Copy(w, io.LimitReader(f, max+1))
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err != nil || n > max {
		return "", 0, errors.New("too big")
	}
	return dst, n, nil
}

// header is the bundle's header: the version, the prerequisites and the references.
type header struct {
	prereqs []string
	refs    map[string]string
}

// readHeader parses the text header of a bundle (v2 or v3, SHA-1 only) without git: at most 64 KiB, closed shapes.
func readHeader(path string) (header, bool) {
	f, err := os.Open(path)
	if err != nil {
		return header{}, false
	}
	defer f.Close()
	buf := make([]byte, 64<<10)
	n, _ := io.ReadFull(f, buf)
	lines := strings.Split(string(buf[:n]), "\n")
	if len(lines) < 2 || (lines[0] != "# v2 git bundle" && lines[0] != "# v3 git bundle") {
		return header{}, false
	}
	h := header{refs: map[string]string{}}
	i := 1
	if lines[0] == "# v3 git bundle" {
		for ; i < len(lines) && strings.HasPrefix(lines[i], "@"); i++ {
			if lines[i] != "@object-format=sha1" {
				return header{}, false
			}
		}
	}
	for ; i < len(lines); i++ {
		l := lines[i]
		if l == "" {
			return h, i < len(lines)-1 || n < len(buf) // the blank line ended the header inside what was read
		}
		if strings.HasPrefix(l, "-") {
			f := strings.SplitN(l[1:], " ", 2)
			if !oidShape.MatchString(f[0]) {
				return header{}, false
			}
			h.prereqs = append(h.prereqs, f[0])
			continue
		}
		f := strings.SplitN(l, " ", 2)
		if len(f) != 2 || !oidShape.MatchString(f[0]) {
			return header{}, false
		}
		if _, dup := h.refs[f[1]]; dup {
			return header{}, false
		}
		h.refs[f[1]] = f[0]
	}
	return header{}, false
}

// accept is steps 4 to 6 of A3 section 3: the copy, the checks, the fetch, the remote's answer, the push and the record.
func (p *Publisher) accept(ctx context.Context, cfg Config, req Request, branch, last, src string) (Result, int64, *Error) {
	var res Result
	home, err := os.MkdirTemp(cfg.RegistryDir, "publish-home-")
	if err != nil {
		return res, 0, fail(WordUnreachable)
	}
	defer os.RemoveAll(home)
	bpath, size, err := copyBundle(src, home, cfg.MaxBundleBytes)
	if err != nil {
		return res, 0, fail(WordBadBundle)
	}
	gc := filepath.Join(home, "gitconfig")
	if os.WriteFile(gc, nil, 0o600) != nil {
		return res, size, fail(WordUnreachable)
	}
	env := projects.CloneEnv(home, gc)
	gitDir := filepath.Join(cfg.CloneRoot, req.Project, ".git")
	if li, err := os.Lstat(gitDir); err != nil || !li.IsDir() {
		return res, size, fail(WordBadBundle)
	}
	run := func(c context.Context, creds bool, args ...string) (GitResult, error) {
		return p.git.Run(c, GitSpec{Argv: GitArgv(gitDir, creds, req.Remote, cfg.Helper, args...), Env: env, Dir: home})
	}

	// check 2: one ref, the agent's branch, prerequisites
	h, ok := readHeader(bpath)
	want := "refs/heads/cirak/" + req.Agent
	if !ok || len(h.refs) != 1 || h.refs[want] == "" || len(h.prereqs) == 0 {
		return res, size, fail(WordBadBundle)
	}
	if lh, err := run(ctx, false, "bundle", "list-heads", bpath); err != nil || lh.ExitCode != 0 || strings.TrimSpace(string(lh.Stdout)) != h.refs[want]+" "+want {
		return res, size, fail(WordBadBundle)
	}
	// check 3: the prerequisites are the Bridge's own commits, and the base is among them
	if last != "" && !contains(h.prereqs, last) {
		return res, size, fail(WordNotDescendant)
	}
	if v, err := run(ctx, false, "bundle", "verify", bpath); err != nil || v.ExitCode != 0 {
		return res, size, fail(WordNotDescendant)
	}
	base := h.prereqs[0]
	if last != "" {
		base = last
	}
	for _, pr := range h.prereqs { // each prerequisite is a commit of the Bridge's clone's own history
		if r, err := run(ctx, false, "merge-base", "--is-ancestor", pr, "HEAD"); err != nil || r.ExitCode != 0 {
			if last != "" && pr == last { // the last published commit is a commit of the agent's own history: its ref is the Bridge's
				continue
			}
			return res, size, fail(WordNotDescendant)
		}
	}
	// check 4: the fetch, checked on transfer, and connected
	inc := "refs/cirak/incoming/" + req.Workspace + "/" + req.Agent
	if f, err := run(ctx, false, "-c", "fetch.fsckObjects=true", "fetch", "--no-tags", "--no-recurse-submodules", "--", bpath, "+"+want+":"+inc); err != nil || f.ExitCode != 0 {
		return res, size, fail(WordBadBundle)
	}
	tipR, err := run(ctx, false, "rev-parse", "--verify", "-q", inc+"^{commit}")
	tip := strings.TrimSpace(string(tipR.Stdout))
	if err != nil || tipR.ExitCode != 0 || tip != h.refs[want] || !oidShape.MatchString(tip) {
		return res, size, fail(WordBadBundle)
	}
	connected := append([]string{"rev-list", "--objects", "--quiet", tip, "--not"}, h.prereqs...)
	if r, err := run(ctx, false, connected...); err != nil || r.ExitCode != 0 {
		return res, size, fail(WordBadBundle)
	}
	// check 5: bounds
	cnt := append([]string{"rev-list", "--count", tip, "--not"}, h.prereqs...)
	cr, err := run(ctx, false, cnt...)
	if err != nil || cr.ExitCode != 0 {
		return res, size, fail(WordBadBundle)
	}
	var commits int
	if _, e := fmt.Sscanf(strings.TrimSpace(string(cr.Stdout)), "%d", &commits); e != nil {
		return res, size, fail(WordBadBundle)
	}
	if commits == 0 {
		return res, size, fail(WordNoCommits)
	}
	if commits > cfg.MaxCommits {
		return res, size, fail(WordTooBig)
	}
	if r, err := run(ctx, false, "merge-base", "--is-ancestor", base, tip); err != nil || r.ExitCode != 0 {
		return res, size, fail(WordNotDescendant)
	}
	dt, err := run(ctx, false, "diff-tree", "-r", "--name-only", "--no-renames", "--no-ext-diff", "--no-textconv", "-z", base, tip)
	if err != nil || dt.ExitCode != 0 {
		return res, size, fail(WordBadBundle)
	}
	paths := strings.Split(strings.TrimSuffix(string(dt.Stdout), "\x00"), "\x00")
	if len(dt.Stdout) >= MaxGitOutput || len(paths) > cfg.MaxPaths {
		return res, size, fail(WordTooBig)
	}
	// check 6: the CI workflows
	for _, pth := range paths {
		if strings.HasPrefix(pth, ".github/workflows/") || pth == ".github/dependabot.yml" {
			return res, size, fail(WordWorkflowChange)
		}
	}
	// check 7: the remote's branch is absent, or the one the Bridge made
	ls, err := run(ctx, true, "ls-remote", "--refs", "--", req.Remote.URL(), "refs/heads/"+branch)
	if err != nil || ls.ExitCode != 0 {
		return res, size, fail(WordUnreachable)
	}
	if got := strings.TrimSpace(string(ls.Stdout)); got != "" {
		f := strings.Fields(got)
		if len(f) != 2 || f[1] != "refs/heads/"+branch || last == "" || f[0] != last {
			return res, size, fail(WordNameTaken)
		}
	}
	// the push: one fixed refspec, no force of any kind
	if r, err := run(ctx, true, PushArgs(req.Remote, inc, branch)...); err != nil || r.ExitCode != 0 {
		return res, size, fail(WordRemoteChanged)
	}
	pub := "refs/cirak/published/" + req.Workspace + "/" + req.Agent
	_, _ = run(ctx, false, "update-ref", pub, tip)
	_, _ = run(ctx, false, "update-ref", "-d", inc)
	if err := saveRecord(cfg.RegistryDir, req.Project, req.Workspace, req.Agent, tip, p.now()); err != nil {
		p.log.Warn("workspace_publish_record", "project", req.Project, "outcome", "failed:record")
	}
	return Result{Branch: branch, Base: base, Tip: tip, Commits: commits}, size, nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// GitArgv is every git of the publisher, element by element: only https (the bundle is a file git reads without a protocol), no hook, no fsmonitor, the inherited credential helpers reset and, for a
// call that reaches GitHub, the publish helper scoped to the one repository, objects checked on transfer, redirects off, no submodule, no automatic gc, the git directory named so that git never starts
// in a working tree.
func GitArgv(gitDir string, creds bool, rem projects.Remote, helper string, args ...string) []string {
	argv := []string{"git",
		"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "credential.helper="}
	if creds && helper != "" {
		argv = append(argv, "-c", "credential.https://github.com/"+rem.Org+"/"+rem.Repo+".git.helper="+helper)
	}
	argv = append(argv, "-c", "credential.useHttpPath=true", "-c", "transfer.fsckObjects=true", "-c", "http.followRedirects=false",
		"-c", "fetch.recurseSubmodules=false", "-c", "submodule.recurse=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "core.logAllRefUpdates=false",
		"--git-dir="+gitDir)
	return append(argv, args...)
}

// PushArgs is the push, the one shape: --atomic, no tags followed, the refspec of two validated names with no "+", and the URL built from the registry's remote. Nothing here can force, delete,
// mirror or push everything.
func PushArgs(rem projects.Remote, incoming, branch string) []string {
	return []string{"push", "--atomic", "--no-follow-tags", "--", rem.URL(), incoming + ":refs/heads/" + branch}
}

// audit writes the one line of the publication: closed words, names that passed their shapes, hashes and numbers; never a token, a URL, git's output or a commit message.
func (p *Publisher) audit(req Request, branch string, res Result, outcome string) {
	p.log.Info("workspace_publish", "principal", req.Principal, "project", req.Project, "workspace", string(req.WorkspaceID), "agent", req.Agent, "branch", branch,
		"base", res.Base, "tip", res.Tip, "commits", res.Commits, "bytes", res.Bytes, "outcome", outcome)
}
