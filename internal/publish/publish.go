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
	"github.com/nevzatcirak/cirak/internal/owner"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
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
	WordNotPublished      = "publish_not_published"     // BRANCH-CATCH-UP: nothing was published for this agent
	WordCatchUpDiverged   = "publish_catch_up_diverged" // the branch on GitHub does not follow the last commit the Bridge published
	WordCatchUpGone       = "publish_catch_up_gone"     // the branch is no longer on GitHub
	WordCatchUpPending    = "publish_catch_up_pending"  // an earlier publication of the branch did not finish
	WordBadBundle         = "publish_bad_bundle"
	WordNotDescendant     = "publish_not_descendant"
	WordTooBig            = "publish_too_big"
	WordWorkflowChange    = "publish_workflow_change"
	WordNameTaken         = "publish_name_taken"
	WordRemoteChanged     = "publish_remote_changed"
	WordProtected         = "publish_protected"
	WordUnreachable       = "publish_unreachable"
	// FIX-2130 / FIX-2143: the words the reviews found missing.
	WordProjectOff        = "publish_project_off" // the per-project switch (PUB-3); declared, not yet produced
	WordCredentialExposed = "publish_credential_exposed"
	WordNotFound          = "publish_not_found"
	WordTimeout           = "publish_timeout"
	WordPRLimit           = "publish_pr_limit" // PUB-2: counted from GitHub's open list and the record (section 5); more than one page fails closed
	WordCloneUnsafe       = "publish_clone_unsafe"
	// FIX-2165 (review #2161): a base the agent no longer has, a clone that is full, a record that cannot be read
	WordBaseLost      = "publish_base_lost"
	WordCloneFull     = "publish_clone_full"
	WordRecordDamaged = "publish_record_damaged"
	// WordPublicRepo (PUB-3): the repository is public, or the Bridge cannot tell, and the project's own switch does not say yes to that (review #2138 P3-3, D152).
	WordPublicRepo = "publish_public_repository"
	// PUB-2 (task #2168): the pull request
	WordPRMention     = "publish_pr_mention"
	WordPRText        = "publish_pr_text"
	WordPRRefused     = "publish_pr_refused"
	WordPRRateLimited = "publish_pr_rate_limited"
	WordPRBadAnswer   = "publish_pr_bad_answer"
	WordKeyConflict   = "publish_key_conflict"

	// FIX-W25 (D158): each of the places where the parts did not fit has its own word, with the sentence that says what is true and what to do next.
	WordWorkspaceRunning = "publish_workspace_running"
	WordLayoutOld        = "publish_layout_old"
	WordWorkspaceGone    = "publish_workspace_gone"
	WordCodeowners       = "publish_codeowners_change"
	WordTokenScope       = "publish_token_scope"
	WordTypeChanged      = "publish_type_changed" // D168: a published branch keeps its type
	WordNameClash        = "publish_name_clash"   // D168: the record gives that branch name to another workspace or agent
)

var sentences = map[string]string{
	WordOff:               "publishing a branch is not turned on",
	WordNotGranted:        "this principal may not publish a branch",
	WordNoCredential:      "publishing is not set up yet: no token is entered (or the token file is not one the Bridge will use); enter it in the console's Publishing card",
	WordCredentialRefused: "GitHub did not accept the publish token (wrong, revoked or expired); enter a new one in the console's Publishing card",
	WordBusy:              "this project is being published or removed; try again",
	WordLimit:             "too many publications this hour",
	WordNoCommits:         "nothing new on the agent's branch",
	WordBadBundle:         "the agent's branch could not be accepted as a safe bundle",
	WordNotDescendant:     "the agent's branch does not descend from a commit the Bridge knows; if the agent rewrote its history, delete the branch the Bridge made for it on GitHub (it is the Bridge's own) and publish again",
	WordTooBig:            "the agent's branch is larger than a publication may be",
	WordWorkflowChange:    "this branch changes the repository's CI workflows; the Bridge's token has no right to, and does not publish them: push it by hand",
	WordNameTaken:         "a branch of that name exists that the Bridge did not make",
	WordTypeChanged:       "this branch is published under another type (feat, fix, ...) and keeps it: leave `type` out, or give the type it has",
	WordNameClash:         "the branch name that follows from this workspace and agent is already another one's (a workspace and agent whose names join into the same words): give the workspace or the agent another name",
	WordRemoteChanged:     "the remote branch changed or refused the push; nothing was forced; if a person committed to the branch at GitHub, catch_up_branch takes those commits in",
	WordProtected:         "the target is protected",
	WordUnreachable:       "GitHub could not be reached",
	WordProjectOff:        "publishing is switched off for this project",
	WordCredentialExposed: "the publishing credential file can be read by a program that runs agents; use another user's file, or the operator records that risk",
	WordNotFound:          "this project, workspace or agent does not exist",
	WordNotPublished:      "the Bridge has published nothing for this agent, so there is nothing on GitHub to take in",
	WordCatchUpDiverged:   "the branch on GitHub does not follow the last commit the Bridge published (it was rewritten); nothing was taken in",
	WordCatchUpGone:       "the branch is no longer on GitHub; nothing was taken in",
	WordCatchUpPending:    "an earlier publication of this branch did not finish: publish again first",
	WordTimeout:           "the publication took longer than the Bridge allows and was stopped",
	WordPRLimit:           "this project has as many open pull requests from Cirak as the Bridge allows (or more open pull requests than one page of GitHub's list, which the Bridge does not count): merge or close some first",
	WordCloneUnsafe:       "the Bridge's clone of the project is not as the Bridge made it",
	WordBaseLost:          "the agent's repository no longer has the commit the Bridge published last (a workspace made again?); delete the branch the Bridge made for it on GitHub (it is the Bridge's own) and publish again",
	WordCloneFull:         "the Bridge's clone of the project holds too much of published branches already; the operator frees it",
	WordRecordDamaged:     "the Bridge's record of this project's publications cannot be read; the operator looks at published.json in the registry directory",
	WordPublicRepo:        "this repository is public, or the Bridge cannot tell whether it is; the project's switch must say yes to publishing there (a branch is read by everyone the moment it is pushed)",
	WordPRMention:         "the text may not mention a person with @ (nor write a character reference such as &#64; or &amp;, which GitHub renders before it looks for one)",
	WordPRText:            "a pull request needs a title of 1 to 200 printable characters on one line, and a body of at most 8 KiB of text",
	WordPRRefused:         "GitHub refused to open the pull request (the publish token may lack the right to pull requests of this repository, or the branch cannot be compared with the default branch)",
	WordPRRateLimited:     "GitHub's rate limit for the publish token is reached; try again later",
	WordPRBadAnswer:       "GitHub's answer was not one the Bridge reads (a redirect, too large, or not the expected shape); nothing of it is passed on",
	WordKeyConflict:       "this idempotency_key was used for a different publication",

	WordWorkspaceRunning: "this workspace is running and could not be paused for the read (the daemon would not pause it, or it is paused already by another publication); stop it (its work is kept), then publish again: the Bridge makes the bundle from a tree that does not change",
	WordLayoutOld:        "this workspace was made before agents could share one (layout 1): its repository is its whole /work, which the Bridge does not publish from; make a new workspace of the project and work there, or push this one's branch by hand",
	WordWorkspaceGone:    "this workspace was removed, so there is nothing of it to publish; a branch it published before stays on GitHub",
	WordCodeowners:       "this branch changes a CODEOWNERS file, which says who must review the repository's code; the Bridge does not publish it: push it by hand",
	WordTokenScope:       "GitHub does not let the publish token see this repository: the token is for another repository, the organisation has not approved it, or it lacks permissions; enter a right one in the console's Publishing card",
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
	// PROJECT-KEY (#2717): Binary is this Bridge's own executable (the helper of a project's own key is `<Binary> project-credential ...`). Own, HelperArgv and the CredentialFile and Helper of a
	// call are set only by ForProject, for a project that chose a key of its own; they are never configuration.
	Binary         string
	Own            bool
	HelperArgv     []string
	MaxBundleBytes int64 // publish.max_bundle_bytes, default 64 MiB
	MaxCommits     int   // publish.max_commits, default 200
	MaxPaths       int   // changed paths, 5000
	MaxPerHour     int   // publish.max_per_hour, default 10
	CloneMaxBytes  int64 // projects.clone_max_bytes: a publication is refused while the clone passes half of it (published branches are kept in the clone)
	MaxObjectBytes int64 // publish.max_object_bytes, default 16 MiB: the largest blob a bundle may carry
	// SameUserHarness is true where a harness runs with a shell as the Bridge's own user (D155): the credential file is then readable by the agent. AcceptSameUser is the operator's statement, in the
	// configuration, that he knows it, that the token is fine-grained and scoped to ONE repository and that `main` of it is protected by a ruleset (D156); without it the publisher refuses (publish_credential_exposed).
	SameUserHarness bool
	AcceptSameUser  bool
	// Switches is the console's two switches (PUB-3). Nil means there are none and the key `publish.enabled` alone decides (PUB-1's behaviour, kept for a Bridge built without the console's form);
	// set, both the operator's switch and the project's must be ON, and a file that cannot be read is "off".
	Switches SwitchReader
	// Visibility reads the repository's visibility (a test sets it). Nil: the Bridge asks GitHub itself with the publish token (FIX-W25); what it cannot read is unknown, treated as public (fail closed).
	Visibility  VisibilityFunc
	RegistryDir string // where published.json and the private git homes are
	CloneRoot   string // <clone_root>/<project> is the Bridge's clone
	MaxOpenPRs  int    // publish.max_open_pull_requests (PUB-2), default 10, at most 100 (one page of GitHub's list)
}

// Defaults of the bounds (A3 section 3 and 8).
const (
	DefaultMaxBundleBytes = 64 << 20
	DefaultMaxCommits     = 200
	DefaultMaxPaths       = 5000
	DefaultMaxPerHour     = 10
	DefaultMaxObjectBytes = 16 << 20
	DefaultMaxOpenPRs     = 10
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
	// StdinFile, when set, is a regular file of the Bridge's own that is the git's standard input from StdinOffset on (the pack part of a bundle for `index-pack --stdin`).
	StdinFile   string
	StdinOffset int64
}

// GitResult is git's exit status and its standard output, cut off at MaxGitOutput; its standard error is discarded.
type GitResult struct {
	ExitCode  int
	Stdout    []byte
	Truncated bool // the output passed MaxGitOutput and was cut: a caller that reads a list refuses
}

// MaxGitOutput bounds what the Bridge reads of one git's output.
const MaxGitOutput = 1 << 20

// The limits every git child of a publication runs under (FIX-2143, P1-2 of review #2138: a few kilobytes of bundle can inflate to a 256 MiB object and make git use gigabytes): virtual memory in KiB
// (`ulimit -v`), CPU seconds (`ulimit -t`) and the size of a file git writes in 512-byte blocks (`ulimit -f`).
const (
	GitMemoryKiB  = 512 << 10
	GitCPUSeconds = 120
	GitFileBlocks = 256 << 11
)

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
	// every git runs under the limits above: the shell below only sets them and executes git with the arguments as they are ("$@": nothing is interpreted), so a delta bomb or an endless
	// loop in a pack ends in the child and not in the Bridge's host (review #2138 P1-2).
	args := []string{"-c", `ulimit -v "$1" && ulimit -t "$2" && ulimit -f "$3" && shift 3 && exec "$0" "$@"`, g.Path,
		strconv.Itoa(GitMemoryKiB), strconv.Itoa(GitCPUSeconds), strconv.Itoa(GitFileBlocks)}
	cmd := exec.Command("/bin/sh", append(args, spec.Argv[1:]...)...)
	cmd.Env = append(make([]string, 0, len(spec.Env)), spec.Env...)
	cmd.Dir = spec.Dir
	if spec.StdinFile != "" {
		in, err := os.Open(spec.StdinFile)
		if err != nil {
			return GitResult{}, err
		}
		defer in.Close()
		if fi, err := in.Stat(); err != nil || !fi.Mode().IsRegular() {
			return GitResult{}, errors.New("the standard input is not a regular file")
		}
		if _, err := in.Seek(spec.StdinOffset, io.SeekStart); err != nil {
			return GitResult{}, err
		}
		cmd.Stdin = in
	}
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
			return GitResult{Stdout: out.b.Bytes(), Truncated: out.over}, nil
		case errors.As(err, &ee):
			return GitResult{ExitCode: ee.ExitCode(), Stdout: out.b.Bytes(), Truncated: out.over}, nil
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
	PR          *PullRequest // PUB-2: the pull request to open (or find) for the branch; nil for none
	Type        string       // D168: the branch type (feat, fix, ...); "" keeps the recorded type, or feat for a branch that has none
	Key         string       // the tool's idempotency_key: a replay of a finished publication returns its recorded outcome and touches neither GitHub nor the workspace
}

// Result is a successful publication.
type Result struct {
	Branch   string // <type>/cirak-<workspace>[-<agent>] (D168), or cirak/<workspace>/<agent> for a branch published before
	Base     string
	Tip      string
	Commits  int
	Bytes    int64
	PR       *PRResult // PUB-2
	Replayed bool      // the recorded outcome of an earlier call with the same idempotency_key
	// WorkspacePausedMS (FREEZE, task #2749) is how long the workspace was paused to read the bundle: whole milliseconds, at least 1 when it was paused, 0 when it was stopped.
	WorkspacePausedMS int64
}

var (
	nameShape  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	agentShape = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)
	oidShape   = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Publisher publishes branches. Its zero value is not usable: use New.
type Publisher struct {
	cfg func() Config
	b   Bundler
	git Git
	now func() time.Time
	log *slog.Logger
	// timeout overrides MaxPublishTime (a test)
	timeout time.Duration
	gh      *GitHub    // PUB-2: nil, and a pull request is refused (publish_off)
	cu      CatchUpper // BRANCH-CATCH-UP: nil, and a catch-up is refused (publish_off)
	mu      sync.Mutex
	hist    []time.Time
	vmu     sync.Mutex
	vseen   map[string]visSeen // the repositories' visibility as readiness last read it (FIX-W25), kept visKeep
}

type visSeen struct {
	v  Visibility
	at time.Time
}

// New builds a Publisher. cfg is read at every call.
func New(cfg func() Config, b Bundler, g Git, log *slog.Logger) *Publisher {
	if log == nil {
		log = slog.Default()
	}
	return &Publisher{cfg: cfg, b: b, git: g, now: time.Now, log: log}
}

// UseGitHub sets the client of the pull request's calls (cmd/cirak: NewGitHub; a test: its fake).
func (p *Publisher) UseGitHub(g *GitHub) { p.gh = g }

func (p *Publisher) lockFor(project string) *sync.Mutex { return lockFor(p.cfg().RegistryDir, project) }

// projectLocks are the Bridge's locks per project, shared by every Publisher and by ForgetRecord of the process: a publication and a "forget" of one project never run together.
var projectLocks = struct {
	mu sync.Mutex
	m  map[string]*sync.Mutex
}{m: map[string]*sync.Mutex{}}

func lockFor(registryDir, project string) *sync.Mutex {
	projectLocks.mu.Lock()
	defer projectLocks.mu.Unlock()
	k := registryDir + "\x00" + project
	m := projectLocks.m[k]
	if m == nil {
		m = &sync.Mutex{}
		projectLocks.m[k] = m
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
	cfg := p.cfg().ForProject(req.Project, req.Remote, p.now()) // PROJECT-KEY: the project's key, the common one or its own, decided in one place
	branch := ""                                                // D168: known once the record is read (a recorded branch keeps its name); the audit line says what it was when the call ended
	defer func() {
		out := "pushed"
		switch {
		case err != nil:
			out = "refused:" + err.Word
		case res.Replayed:
			out = "replayed"
		}
		p.audit(req, branch, res, out)
	}()
	if e := p.personsGate(ctx, cfg, req, true); e != nil {
		return res, e
	}
	if !nameShape.MatchString(req.Workspace) || !agentShape.MatchString(req.Agent) || (req.Type != "" && !ValidType(req.Type)) || req.Project == "" || ctx.Err() != nil || filepath.Base(req.Project) != req.Project || req.Project == ".." || req.Project == "." {
		return res, fail(WordBadBundle)
	}
	if !credentialSet(cfg) {
		return res, fail(WordNoCredential)
	}
	if cfg.MaxBundleBytes <= 0 || cfg.MaxCommits <= 0 || cfg.MaxPaths <= 0 || cfg.MaxPerHour <= 0 || cfg.MaxObjectBytes <= 0 || cfg.RegistryDir == "" || cfg.CloneRoot == "" {
		return res, fail(WordOff)
	}
	if req.PR != nil { // PUB-2: the text is checked before anything moves, and a pull request needs its client and its bound
		if e := checkPRText(req.PR); e != nil {
			return res, e
		}
		if p.gh == nil || cfg.MaxOpenPRs <= 0 || cfg.MaxOpenPRs > ghPerPage {
			return res, fail(WordOff)
		}
	}
	lk := p.lockFor(req.Project)
	if !lk.TryLock() {
		return res, fail(WordBusy)
	}
	defer lk.Unlock()
	if kh, ih := req.hashes(); kh != "" { // the tool's idempotency_key (PUB-2): its hash is in the record, so a replay after a restart finds it
		rec0, rerr := loadRecord(cfg.RegistryDir, req.Project)
		if rerr != nil {
			return res, fail(WordRecordDamaged)
		}
		for k0, e := range rec0.Entries {
			if e.Key != kh {
				continue
			}
			branch = rec0.branchOf(k0, e)
			if e.Input != ih {
				return res, fail(WordKeyConflict)
			}
			if e.Pending == "" && e.Commit != "" && (req.PR == nil || e.PR > 0) { // finished: its recorded outcome, and nothing is asked of GitHub or of the workspace
				res = Result{Branch: branch, Tip: e.Commit, Replayed: true}
				if req.PR != nil {
					res.PR = &PRResult{Number: e.PR, URL: prURL(req.Remote, e.PR), Draft: e.Draft}
				}
				return res, nil
			}
			// unfinished (a crash, or a pull request GitHub did not open): the publication runs again, and each of its steps finds what is already done
		}
	}
	if !p.allow(cfg.MaxPerHour) {
		return res, fail(WordLimit)
	}
	bound := p.timeout
	if bound <= 0 {
		bound = MaxPublishTime
	}
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	defer func() {
		if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fail(WordTimeout) // a stopped git is not "GitHub could not be reached"
		}
	}()

	rec, rerr := loadRecord(cfg.RegistryDir, req.Project)
	if rerr != nil {
		return res, fail(WordRecordDamaged)
	}
	var berr0 *Error
	if branch, berr0 = rec.chooseBranch(string(req.WorkspaceID), req.Workspace, req.Agent, req.Type); berr0 != nil {
		return res, berr0
	}
	last, pend, _ := rec.lookup(req.WorkspaceID, req.Workspace, req.Agent)
	if last != "" || pend != "" {
		// a record whose branch was deleted on GitHub is stale: the person's own way out of a stuck publication (review #2161 P2-2) is to delete the branch, which the Bridge made
		if e := p.reconcile(ctx, cfg, req, branch); e != nil {
			return res, e
		}
		if rec, rerr = loadRecord(cfg.RegistryDir, req.Project); rerr != nil {
			return res, fail(WordRecordDamaged)
		}
		last, _, _ = rec.lookup(req.WorkspaceID, req.Workspace, req.Agent)
	}
	var plan prPlan
	if req.PR != nil { // PUB-2: the default branch, the branch's own open pull request and the count are known before anything is pushed: a refusal here moves nothing
		if plan, err = p.preparePR(ctx, cfg, req, branch, rec); err != nil {
			return res, err
		}
	}
	base := "-"
	if last != "" {
		base = last
	}
	var bytesN int64
	var out Result
	var perr *Error
	freeze := &docker.FreezeNote{}
	outcome, berr := p.b.Bundle(docker.WithFreezeNote(ctx, freeze), req.WorkspaceID, req.Agent, base, cfg.MaxBundleBytes, func(path string) error {
		out, bytesN, perr = p.accept(ctx, cfg, req, branch, rec, path)
		return nil
	})
	switch {
	case berr != nil:
		var we *workspace.Error
		if errors.As(berr, &we) && we.Reason == workspace.ReasonBusy {
			return res, fail(WordWorkspaceRunning) // a running workspace: the helper needs it stopped
		}
		return res, fail(WordUnreachable) // the provider's own refusal is its own closed answer; the publisher's word is the one fixed here
	case outcome == docker.BundleLayoutOne:
		return res, fail(WordLayoutOld)
	case outcome == docker.BundleNoBranch, outcome == docker.BundleNoRepo:
		return res, fail(WordNotFound)
	case outcome == docker.BundleNothingNew:
		if req.PR == nil || last == "" {
			return res, fail(WordNoCommits)
		}
		// the branch is published already and its pull request is asked for now (or again, after GitHub did not open it): nothing is pushed
		tip, e := p.remoteTip(ctx, cfg, req, branch)
		if e != nil {
			return res, e
		}
		if tip != last {
			return res, fail(WordNameTaken)
		}
		res = Result{Branch: branch, Tip: last, WorkspacePausedMS: pausedMS(freeze)}
		res.PR = p.openPR(ctx, cfg, req, branch, plan)
		return res, nil
	case outcome == docker.BundleTooBig:
		return res, fail(WordTooBig)
	case outcome == docker.BundleBadBase:
		return res, fail(WordBaseLost)
	}
	if perr != nil {
		return res, perr
	}
	out.Bytes = bytesN
	out.WorkspacePausedMS = pausedMS(freeze)
	if req.PR != nil {
		out.PR = p.openPR(ctx, cfg, req, branch, plan) // the branch is pushed: whatever GitHub answers now, the push stands
	}
	return out, nil
}

// pausedMS is what a publication tells of the freeze: 0 when the workspace was not paused, else the whole milliseconds, at least 1 (0 would read as "not paused").
func pausedMS(n *docker.FreezeNote) int64 {
	switch {
	case n == nil || !n.Paused:
		return 0
	case n.Millis < 1:
		return 1
	}
	return n.Millis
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

// header is the bundle's header: the prerequisites, the references and where the pack begins.
type header struct {
	prereqs []string
	refs    map[string]string
	packAt  int64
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
	text := string(buf[:n])
	end := strings.Index(text, "\n\n")
	if end < 0 {
		return header{}, false
	}
	lines := strings.Split(text[:end], "\n")
	if lines[0] != "# v2 git bundle" && lines[0] != "# v3 git bundle" {
		return header{}, false
	}
	h := header{refs: map[string]string{}, packAt: int64(end + 2)}
	i := 1
	if lines[0] == "# v3 git bundle" {
		for ; i < len(lines) && strings.HasPrefix(lines[i], "@"); i++ {
			if lines[i] != "@object-format=sha1" { // no @filter, no other object format
				return header{}, false
			}
		}
	}
	for ; i < len(lines); i++ {
		l := lines[i]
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
	return h, true
}

// checkClone is the preflight of the Bridge's clone before a publication touches it (review #2138 P3-1): the seed's rules on `.git` (a real directory, no alternates, no shallow file, no grafts, no
// commondir, nothing but plain files and directories in the places that matter) and the projects' own check of the origin URL and the hooks.
func checkClone(cloneRoot, project string, rem projects.Remote) error {
	root, err := os.OpenRoot(filepath.Join(cloneRoot, project))
	if err != nil {
		return err
	}
	defer root.Close()
	if gi, err := root.Lstat(".git"); err != nil || gi.Mode()&os.ModeSymlink != 0 || !gi.IsDir() {
		return errors.New("`.git` is not a real directory")
	}
	for _, p := range []string{".git/objects/info/alternates", ".git/objects/info/http-alternates", ".git/shallow", ".git/info/grafts", ".git/commondir", ".git/replace"} {
		if _, err := root.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			return errors.New(p + " exists")
		}
	}
	if e := projects.VerifyClone(filepath.Join(cloneRoot, project), rem); e != nil {
		return e
	}
	return nil
}

// accept is steps 4 to 6 of A3 section 3 as revised: the copy, the checks in a THROWAWAY bare repository (never the shared clone), the push from it, the branch fetched back from GitHub, the record.
func (p *Publisher) accept(ctx context.Context, cfg Config, req Request, branch string, rec record, src string) (Result, int64, *Error) {
	var res Result
	if err := checkClone(cfg.CloneRoot, req.Project, req.Remote); err != nil {
		return res, 0, fail(WordCloneUnsafe)
	}
	if cfg.CloneMaxBytes > 0 && diskUse(filepath.Join(cfg.CloneRoot, req.Project, ".git")) > cfg.CloneMaxBytes/2 { // the published branches live in the clone: its share is bounded (review #2161 P2-3)
		return res, 0, fail(WordCloneFull)
	}
	home, env, err := gitHome(cfg)
	if err != nil {
		return res, 0, fail(WordUnreachable)
	}
	defer os.RemoveAll(home)
	bpath, size, err := copyBundle(src, home, cfg.MaxBundleBytes)
	if err != nil {
		return res, 0, fail(WordBadBundle)
	}
	cloneGit := filepath.Join(cfg.CloneRoot, req.Project, ".git")
	quar := filepath.Join(home, "quarantine.git")
	step := func(c context.Context, gitDir string, creds bool, args ...string) (GitResult, error) {
		return p.git.Run(c, GitSpec{Argv: GitArgv(gitDir, creds, req.Remote, cfg.Helper, args...), Env: env, Dir: home})
	}
	run := func(c context.Context, creds bool, args ...string) (GitResult, error) {
		return step(c, quar, creds, args...)
	}
	last, pending, _ := rec.lookup(req.WorkspaceID, req.Workspace, req.Agent)

	// the throwaway repository: empty, with the clone's objects as its read-only alternate (so a thin pack and a prerequisite resolve) and nothing of the clone's configuration
	if r, err := p.git.Run(ctx, GitSpec{Argv: []string{"git", "-c", "protocol.allow=never", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "pack.threads=1", "-c", "index.threads=1", "init", "--bare", "-q", "--template=", quar}, Env: env, Dir: home}); err != nil || r.ExitCode != 0 {
		return res, size, fail(WordUnreachable)
	}
	if os.WriteFile(filepath.Join(quar, "objects", "info", "alternates"), []byte(filepath.Join(cloneGit, "objects")+"\n"), 0o600) != nil {
		return res, size, fail(WordUnreachable)
	}

	fetchBack := func() bool {
		pub := "refs/cirak/published/" + req.Workspace + "/" + req.Agent
		r, err := step(ctx, cloneGit, true, "fetch", "--no-tags", "--no-recurse-submodules", "--", req.Remote.URL(), "+refs/heads/"+branch+":"+pub)
		return err == nil && r.ExitCode == 0
	}
	// the last published commit must be an object of the clone: when the fetch back after that publication failed it is not, and it is fetched now (review #2161 P2-2 a); if GitHub does not have it either, the base is lost
	if last != "" {
		if r, err := step(ctx, cloneGit, false, "cat-file", "-e", last+"^{commit}"); err != nil || r.ExitCode != 0 {
			if !fetchBack() {
				return res, size, p.explain(ctx, cfg, req, WordUnreachable)
			}
			if r, err := step(ctx, cloneGit, false, "cat-file", "-e", last+"^{commit}"); err != nil || r.ExitCode != 0 {
				return res, size, fail(WordBaseLost)
			}
		}
	}
	// check 2: one ref, the agent's branch, prerequisites, a header that is the one git would write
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
	for _, pr := range h.prereqs { // each prerequisite is a commit of the Bridge's clone's own history (read-only, in the clone)
		if r, err := step(ctx, cloneGit, false, "merge-base", "--is-ancestor", pr, "HEAD"); err != nil || r.ExitCode != 0 {
			if last != "" && pr == last { // the last published commit is a commit of the agent's own history: its ref is the Bridge's
				continue
			}
			// BRANCH-CATCH-UP: an agent that merged what a person committed on the branch has the history of the last published commit as a boundary too: a commit that is part of it is the Bridge's own
			if last != "" {
				if r, err := step(ctx, cloneGit, false, "merge-base", "--is-ancestor", pr, last); err == nil && r.ExitCode == 0 {
					continue
				}
			}
			return res, size, fail(WordNotDescendant)
		}
	}
	// check 4: the pack, checked STRICTLY by git's own fsck (`fetch.fsckObjects` does nothing for a bundle on git 2.43: review #2138 P1-1), into the throwaway repository, under the limits
	pk, err := p.git.Run(ctx, GitSpec{Argv: GitArgv(quar, false, req.Remote, cfg.Helper, "index-pack", "--stdin", "--fix-thin", "--strict", "--fsck-objects", "--max-input-size="+strconv.FormatInt(cfg.MaxBundleBytes, 10)),
		Env: env, Dir: home, StdinFile: bpath, StdinOffset: h.packAt})
	if err != nil || pk.ExitCode != 0 {
		return res, size, fail(WordBadBundle)
	}
	tip := h.refs[want]
	inc := "refs/cirak/incoming/" + req.Workspace + "/" + req.Agent
	if r, err := run(ctx, false, "rev-parse", "--verify", "-q", tip+"^{commit}"); err != nil || r.ExitCode != 0 {
		return res, size, fail(WordBadBundle)
	}
	if r, err := run(ctx, false, "update-ref", inc, tip); err != nil || r.ExitCode != 0 {
		return res, size, fail(WordBadBundle)
	}
	// no object of the pack, of any type, inflated over the bound: with the alternate set aside the throwaway repository holds only the pack's objects, and cat-file reads the size of each from its
	// header (a delta's RESULT size: verify-pack shows the delta's own, review #2161 P3-1). The alternate is put back for the connectivity check.
	altPath := filepath.Join(quar, "objects", "info", "alternates")
	alt, rerr := os.ReadFile(altPath)
	if rerr != nil || os.Remove(altPath) != nil {
		return res, size, fail(WordUnreachable)
	}
	sz, err := run(ctx, false, "cat-file", "--batch-all-objects", "--batch-check=%(objectsize)")
	if os.WriteFile(altPath, alt, 0o600) != nil {
		return res, size, fail(WordUnreachable)
	}
	if err != nil || sz.ExitCode != 0 {
		return res, size, fail(WordBadBundle)
	}
	if sz.Truncated {
		return res, size, fail(WordTooBig)
	}
	for _, l := range strings.Fields(string(sz.Stdout)) {
		if n, e := strconv.ParseInt(l, 10, 64); e != nil || n > cfg.MaxObjectBytes {
			return res, size, fail(WordTooBig)
		}
	}
	if r, err := run(ctx, false, append([]string{"rev-list", "--objects", "--count", tip, "--not"}, h.prereqs...)...); err != nil || r.ExitCode != 0 {
		return res, size, fail(WordBadBundle) // not connected
	}
	// check 5: bounds
	cr, err := run(ctx, false, append([]string{"rev-list", "--count", tip, "--not"}, h.prereqs...)...)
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
	// check 6: EVERY commit (merges per parent), raw bytes, not the net diff and not git's quoted names (review #2138 P2-1)
	lg, err := run(ctx, false, append([]string{"log", "-m", "-z", "--name-only", "--no-renames", "--no-ext-diff", "--no-textconv", "--format=", tip, "--not"}, h.prereqs...)...)
	if err != nil || lg.ExitCode != 0 {
		return res, size, fail(WordBadBundle)
	}
	if lg.Truncated {
		return res, size, fail(WordTooBig)
	}
	paths := map[string]bool{}
	for _, pth := range strings.Split(string(lg.Stdout), "\x00") {
		if pth == "" {
			continue
		}
		if protectedPath(pth) {
			if isCodeowners(pth) {
				return res, size, fail(WordCodeowners)
			}
			return res, size, fail(WordWorkflowChange)
		}
		paths[pth] = true
	}
	if len(paths) > cfg.MaxPaths {
		return res, size, fail(WordTooBig)
	}
	// check 7: the remote's branch is absent, or the Bridge's own (its last publication, or the tip being published, or the intent written before a push that may have happened)
	ls, err := run(ctx, true, "ls-remote", "--refs", "--", req.Remote.URL(), "refs/heads/"+branch)
	if err != nil || ls.ExitCode != 0 {
		return res, size, p.explain(ctx, cfg, req, WordUnreachable)
	}
	already := false
	if got := strings.TrimSpace(string(ls.Stdout)); got != "" {
		f := strings.Fields(got)
		if len(f) != 2 || f[1] != "refs/heads/"+branch || !oidShape.MatchString(f[0]) {
			return res, size, fail(WordNameTaken)
		}
		owned := f[0] == tip || (last != "" && f[0] == last) || (pending != "" && f[0] == pending)
		if !owned {
			return res, size, fail(WordNameTaken)
		}
		already = f[0] == tip // the push (or an earlier attempt of this very tip) landed: nothing to push
	}
	// the intent first, then the push (A3 3.1 step 6)
	if err := saveRecord(cfg.RegistryDir, req.Project, req.WorkspaceID, req.Workspace, req.Agent, func(e *entry) { e.Pending, e.Branch = tip, branch; req.stamp(e) }, p.now()); err != nil {
		return res, size, fail(WordBadBundle)
	}
	if !already {
		if r, err := run(ctx, true, PushArgs(req.Remote, inc, branch)...); err != nil || r.ExitCode != 0 {
			return res, size, p.explain(ctx, cfg, req, WordRemoteChanged)
		}
	}
	if err := saveRecord(cfg.RegistryDir, req.Project, req.WorkspaceID, req.Workspace, req.Agent, func(e *entry) { e.Commit, e.Pending, e.Branch, e.Waiting = tip, "", branch, 0; req.stamp(e) }, p.now()); err != nil {
		p.log.Warn("workspace_publish_record", "project", req.Project, "outcome", "failed:record") // the intent stays: the next publish reads the remote ref equal to it as already pushed
	}
	// the pushed branch comes back from GitHub (a real transport, objects checked on transfer) as the clone's own published ref: the next incremental bundle's base objects
	if !fetchBack() {
		p.log.Warn("workspace_publish_fetch_back", "project", req.Project, "outcome", "failed:fetch_back") // healed by the next publication
	} else if r, err := step(ctx, cloneGit, false, "gc", "--quiet", "--prune=1.hour.ago"); err != nil || r.ExitCode != 0 {
		p.log.Warn("workspace_publish_gc", "project", req.Project, "outcome", "failed:gc") // what a replaced tip left behind is pruned; a failure is retried at the next publication
	}
	return Result{Branch: branch, Base: base, Tip: tip, Commits: commits}, size, nil
}

// gitHome makes the private home of a publication's gits: an empty gitconfig and the closed environment.
func gitHome(cfg Config) (home string, env []string, err error) {
	home, err = os.MkdirTemp(cfg.RegistryDir, "publish-home-")
	if err != nil {
		return "", nil, err
	}
	gc := filepath.Join(home, "gitconfig")
	if err := os.WriteFile(gc, nil, 0o600); err != nil {
		_ = os.RemoveAll(home)
		return "", nil, err
	}
	return home, projects.CloneEnv(home, gc), nil
}

// reconcile drops this workspace's entry of the record when the branch is gone from GitHub: nobody owns the name then, and a new publication starts from the beginning (the way out of the three stuck
// sequences of review #2161 is a person deleting the branch the Bridge made).
func (p *Publisher) reconcile(ctx context.Context, cfg Config, req Request, branch string) *Error {
	if err := checkClone(cfg.CloneRoot, req.Project, req.Remote); err != nil {
		return fail(WordCloneUnsafe)
	}
	home, env, err := gitHome(cfg)
	if err != nil {
		return fail(WordUnreachable)
	}
	defer os.RemoveAll(home)
	ls, err := p.git.Run(ctx, GitSpec{Argv: GitArgv(filepath.Join(cfg.CloneRoot, req.Project, ".git"), true, req.Remote, cfg.Helper, "ls-remote", "--refs", "--", req.Remote.URL(), "refs/heads/"+branch), Env: env, Dir: home})
	if err != nil || ls.ExitCode != 0 {
		return p.explain(ctx, cfg, req, WordUnreachable)
	}
	if strings.TrimSpace(string(ls.Stdout)) == "" {
		if err := dropRecord(cfg.RegistryDir, req.Project, req.Workspace, req.Agent); err != nil {
			return fail(WordRecordDamaged)
		}
	}
	return nil
}

// diskUse is the size of the files below dir.
func diskUse(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, e := d.Info(); e == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// protectedPath is a path the Bridge never publishes a change to (D151, PUB-DQ-4): the whole of `.github/` and the CODEOWNERS files, compared case-folded and on raw bytes.
func protectedPath(p string) bool {
	l := strings.ToLower(p)
	return l == ".github" || strings.HasPrefix(l, ".github/") || l == "codeowners" || l == "docs/codeowners"
}

// isCodeowners says the protected path is a CODEOWNERS file (and not something below `.github/`): its refusal has its own sentence.
func isCodeowners(p string) bool {
	l := strings.ToLower(p)
	return l == "codeowners" || l == "docs/codeowners" || l == ".github/codeowners"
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
		"-c", "fetch.recurseSubmodules=false", "-c", "submodule.recurse=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "pack.threads=1", "-c", "index.threads=1", "-c", "core.logAllRefUpdates=false",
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
	pr, prOut := 0, ""
	if res.PR != nil { // PUB-2: the number and a closed word, never GitHub's text
		switch {
		case res.PR.Word != "":
			prOut = "refused:" + res.PR.Word
		case res.Replayed:
			prOut = "replayed"
		case res.PR.Existing:
			prOut = "existing"
		default:
			prOut = "opened"
		}
		pr = res.PR.Number
	}
	p.log.Info("workspace_publish", "principal", req.Principal, owner.Key, owner.OwnerOf(req.Principal), "project", req.Project, "workspace", string(req.WorkspaceID), "agent", req.Agent, "branch", branch,
		"base", res.Base, "tip", res.Tip, "commits", res.Commits, "bytes", res.Bytes, "outcome", outcome, "pr", pr, "pr_outcome", prOut)
}

// visKeep is how long the readiness answer (can_publish) remembers what GitHub said of a repository's visibility; a publication always asks afresh. visCall bounds that one call.
const (
	visKeep = time.Minute
	visCall = 8 * time.Second
)

// credentialSet is true when the credential file and its helper are the ones the Bridge will use and the file holds something: no file, an empty one (the operator's placeholder) or an unsafe one is "not set up".
func credentialSet(cfg Config) bool {
	if cfg.CredentialFile == "" || cfg.Helper == "" {
		return false
	}
	if cfg.Own { // a project's own key: Cirak's own helper (a string for git, not a file), the file under the rules of a credential file
		if len(cfg.HelperArgv) == 0 || projects.CheckCredentialFile(cfg.CredentialFile, "the project's own key") != nil {
			return false
		}
	} else if projects.CheckCredential(&projects.Config{CredentialFile: cfg.CredentialFile, CredentialHelper: cfg.Helper}) != nil {
		return false
	}
	fi, err := os.Lstat(cfg.CredentialFile)
	return err == nil && fi.Size() > 0
}

// visibility is what the Bridge knows of the repository's visibility: the configured reader if there is one (a test), else GitHub's own answer read with the publish token. Unknown (no client, no token,
// an error, a timeout, an answer it does not read) is treated as public by the gate: fail closed. fresh asks GitHub again; otherwise a known answer is kept for visKeep.
func (p *Publisher) visibility(ctx context.Context, cfg Config, req Request, fresh bool) Visibility {
	if cfg.Visibility != nil {
		return cfg.Visibility(ctx, req.Remote)
	}
	if p.gh == nil || !credentialSet(cfg) || cfg.RegistryDir == "" {
		return VisibilityUnknown
	}
	key := strings.ToLower(req.Remote.Org + "/" + req.Remote.Repo)
	now := p.now()
	p.vmu.Lock()
	if e, ok := p.vseen[key]; ok && !fresh && now.Sub(e.at) < visKeep {
		p.vmu.Unlock()
		return e.v
	}
	p.vmu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, visCall)
	defer cancel()
	home, env, err := gitHome(cfg)
	if err != nil {
		return VisibilityUnknown
	}
	defer os.RemoveAll(home)
	tok, e := readToken(ctx, cfg, req.Remote, env, home)
	if e != nil {
		return VisibilityUnknown
	}
	defer wipe(tok)
	v := p.gh.visibility(ctx, tok, req.Remote)
	p.vmu.Lock()
	if p.vseen == nil {
		p.vseen = map[string]visSeen{}
	}
	if v == VisibilityUnknown {
		delete(p.vseen, key)
	} else {
		p.vseen[key] = visSeen{v, now}
	}
	p.vmu.Unlock()
	return v
}

// explain is the word of a git call to GitHub that failed (its own message is discarded by design): one call with the same token to the repository says whether GitHub is the problem or the token is. 401 is a
// token GitHub does not accept (wrong, revoked, expired); 403 (not a rate limit) and 404 are a token that cannot see this repository (another repository's, one the organisation has not approved, or
// without the permission); anything else, and any failure of the call itself, keeps the word given. Nothing of the answer is passed on.
func (p *Publisher) explain(ctx context.Context, cfg Config, req Request, fallback string) *Error {
	if p.gh == nil || !credentialSet(cfg) || cfg.RegistryDir == "" || ctx.Err() != nil {
		return fail(fallback)
	}
	ctx, cancel := context.WithTimeout(ctx, visCall)
	defer cancel()
	home, env, err := gitHome(cfg)
	if err != nil {
		return fail(fallback)
	}
	defer os.RemoveAll(home)
	tok, e := readToken(ctx, cfg, req.Remote, env, home)
	if e != nil {
		return fail(fallback)
	}
	defer wipe(tok)
	st, h, w := p.gh.probe(ctx, tok, req.Remote)
	switch {
	case w != "":
		return fail(fallback)
	case st == http.StatusUnauthorized:
		return fail(WordCredentialRefused)
	case st == http.StatusNotFound, st == http.StatusForbidden && h.Get("X-RateLimit-Remaining") != "0" && h.Get("Retry-After") == "":
		return fail(WordTokenScope)
	}
	return fail(fallback)
}

// visibleAsPrivate is true only when the repository is KNOWN to be private.
func (p *Publisher) visibleAsPrivate(ctx context.Context, cfg Config, req Request, fresh bool) bool {
	return p.visibility(ctx, cfg, req, fresh).Private()
}

// personsGate is the part of the checks that is the PERSON's: the key `publish.enabled`, the same-user guard (D155, D156), the console's two switches and the project's own yes to a public repository.
// Publish runs it first; Ready (what `can_publish` tells) runs the same function, so the two cannot disagree about a switch.
func (p *Publisher) personsGate(ctx context.Context, cfg Config, req Request, fresh bool) *Error {
	out, _ := p.gate(ctx, cfg, req, fresh, false, false)
	if len(out) == 0 {
		return nil
	}
	return out[0]
}

// gate is the one function of the person's checks (PUBLISH-WHY-EARLY, task #2775: nothing else decides). all false stops at the first word that refuses, in the order Publish refuses; all true goes on and
// returns every word that holds now (the visibility of the repository is asked only when no other word holds, as before, and with cacheOnly only from what was learned in the last minute: unsure then
// says it could not be told without asking GitHub).
func (p *Publisher) gate(ctx context.Context, cfg Config, req Request, fresh, all, cacheOnly bool) (out []*Error, unsure bool) {
	add := func(w string) (stop bool) {
		for _, e := range out {
			if e.Word == w {
				return !all
			}
		}
		out = append(out, fail(w))
		return !all
	}
	if !cfg.Enabled && add(WordOff) {
		return out, false
	}
	if cfg.SameUserHarness && !cfg.AcceptSameUser && add(WordCredentialExposed) { // D155: a harness with a shell runs as the Bridge's user, the credential file is within the agent's reach
		return out, false
	}
	if cfg.Switches == nil { // PUB-3: the console's switches, both off until a person turns them on (D151)
		return out, false
	}
	v, verr := cfg.Switches.View(req.Project)
	if (verr != nil || !v.OperatorOn) && add(WordOff) {
		return out, false
	}
	if verr != nil {
		return out, false
	}
	if !v.ProjectOn && add(WordProjectOff) {
		return out, false
	}
	if v.PublicOK {
		return out, false
	}
	if !credentialSet(cfg) { // the repository's visibility is read with the token: with none, "not set up" is the true sentence
		add(WordNoCredential)
		return out, false
	}
	if len(out) > 0 {
		return out, false // the visibility is not asked while another word already refuses
	}
	if cacheOnly {
		vis, known := p.visibilityKnown(cfg, req)
		if !known {
			return out, true
		}
		if !vis.Private() {
			add(WordPublicRepo)
		}
		return out, false
	}
	if !p.visibleAsPrivate(ctx, cfg, req, fresh) {
		add(WordPublicRepo)
	}
	return out, false
}

// visibilityKnown is what the Bridge learned of a repository's visibility in the last visKeep, without asking GitHub (the test reader answers as it does).
func (p *Publisher) visibilityKnown(cfg Config, req Request) (Visibility, bool) {
	if cfg.Visibility != nil {
		return cfg.Visibility(context.Background(), req.Remote), true
	}
	key := strings.ToLower(req.Remote.Org + "/" + req.Remote.Repo)
	p.vmu.Lock()
	defer p.vmu.Unlock()
	if e, ok := p.vseen[key]; ok && p.now().Sub(e.at) < visKeep {
		return e.v, true
	}
	return VisibilityUnknown, false
}

// settleOrder is the order a person can settle what stops publishing: the key, then Cirak's switch, then the project's, then the public yes, then the operator's risk.
var settleOrder = []string{WordNoCredential, WordOff, WordProjectOff, WordPublicRepo, WordCredentialExposed}

// Whys is every word that stops a publication of this project now for a reason of the person's or the credential's, in the order they can be settled (PUBLISH-WHY-EARLY, #2775). It is the gate
// that refuses, run to its end (gate) and Ready's own credential check, so it cannot say another thing than publish_branch will. Empty: ready. cacheOnly never asks GitHub; unsure is true when the
// answer would need the repository's visibility and it was not known.
func (p *Publisher) Whys(ctx context.Context, req Request, cacheOnly bool) (words []string, unsure bool) {
	cfg := p.cfg().ForProject(req.Project, req.Remote, p.now()) // PROJECT-KEY: the key this project uses, as Ready and a publication ask it
	out, unsure := p.gate(ctx, cfg, req, false, true, cacheOnly)
	have := map[string]bool{}
	for _, e := range out {
		have[e.Word] = true
	}
	if !credentialSet(cfg) {
		have[WordNoCredential] = true
	}
	for _, w := range settleOrder {
		if have[w] {
			words = append(words, w)
		}
	}
	return words, unsure && len(words) == 0
}

// Ready is nil when a publication of this project would not be refused for a reason that is the person's (the key, the guard, the two switches, the explicit yes for a public repository) or for the
// credential (none set, or a file the Bridge refuses to read). It looks at no branch and calls nothing outside the Bridge: it is what the answer of create_session tells as `can_publish`, and it
// does NOT say that the agent has commits or that GitHub will accept them.
func (p *Publisher) Ready(ctx context.Context, req Request) *Error {
	cfg := p.cfg().ForProject(req.Project, req.Remote, p.now())
	if e := p.personsGate(ctx, cfg, req, false); e != nil {
		return e
	}
	if !credentialSet(cfg) {
		return fail(WordNoCredential)
	}
	return nil
}
