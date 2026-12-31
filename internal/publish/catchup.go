package publish

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/owner"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// BRANCH-CATCH-UP (D220): a person made commits at GitHub on the branch the Bridge published for an agent, and the next publication was refused (publish_remote_changed). CatchUp takes exactly that
// branch in: the Bridge fetches it into its own clone (its own record, the publish key, a closed refspec, no tags, no submodules, objects checked, bounded), checks what came (the commits follow the
// last published one, the bounds, no CODEOWNERS or workflow file), and hands a bundle of last..tip to the provider, whose helper puts the objects into the agent's copy as
// refs/remotes/github/<branch> and, when the agent has no commits of its own since the publication and its tree is clean, moves its branch forward. The record then names the new tip as the last
// published one, so the next publication is a normal one.

// Catch-up states.
const (
	CatchUpUpToDate = "up_to_date" // the branch on GitHub is the last commit the Bridge published
	CatchUpMoved    = "moved"      // the agent's branch moved forward to GitHub's tip
	CatchUpWaits    = "waits"      // the commits are in the agent's copy as refs/remotes/github/<branch>, its branch is untouched: it merges them
)

// CatchUpper is the provider's closed call (docker.Provider.CatchUp).
type CatchUpper interface {
	CatchUp(ctx context.Context, id workspace.ID, agent, branch, last, tip, bundlePath string) (docker.CatchUpOutcome, error)
}

// CatchUpResult is what a catch-up did: numbers and names the Bridge made, never a commit message, a person's name or an address.
type CatchUpResult struct {
	Branch  string
	State   string
	Tip     string
	Commits int // the commits taken in (0 when up to date)
	Authors int // how many distinct authors they have
}

// UseCatchUp sets the provider's catch-up; without it a catch-up is refused (publish_off).
func (p *Publisher) UseCatchUp(c CatchUpper) { p.cu = c }

// CanCatchUp says a provider that can take commits into an agent's copy is set.
func (p *Publisher) CanCatchUp() bool { return p.cu != nil }

// CatchUp is the catch-up of one agent's published branch. It takes the project's lock as a publication does.
func (p *Publisher) CatchUp(ctx context.Context, req Request) (res CatchUpResult, err *Error) {
	cfg := p.cfg()
	defer func() {
		out := res.State
		if err != nil {
			out = "refused:" + err.Word
		}
		p.log.Info("workspace_catch_up", "principal", req.Principal, owner.Key, owner.OwnerOf(req.Principal), "project", req.Project, "workspace", string(req.WorkspaceID), "agent", req.Agent,
			"branch", res.Branch, "tip", res.Tip, "commits", res.Commits, "authors", res.Authors, "outcome", out)
	}()
	if e := p.personsGate(ctx, cfg, req, true); e != nil {
		return res, e
	}
	if !nameShape.MatchString(req.Workspace) || !agentShape.MatchString(req.Agent) || req.Project == "" || ctx.Err() != nil || filepath.Base(req.Project) != req.Project || req.Project == "." || req.Project == ".." {
		return res, fail(WordBadBundle)
	}
	if !credentialSet(cfg) {
		return res, fail(WordNoCredential)
	}
	if p.cu == nil || cfg.MaxBundleBytes <= 0 || cfg.MaxCommits <= 0 || cfg.MaxPaths <= 0 || cfg.MaxPerHour <= 0 || cfg.RegistryDir == "" || cfg.CloneRoot == "" {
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
	bound := p.timeout
	if bound <= 0 {
		bound = MaxPublishTime
	}
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	defer func() {
		if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fail(WordTimeout)
		}
	}()

	rec, rerr := loadRecord(cfg.RegistryDir, req.Project)
	if rerr != nil {
		return res, fail(WordRecordDamaged)
	}
	k, e, ok := rec.entryFor(string(req.WorkspaceID), req.Workspace, req.Agent)
	if !ok || e.Commit == "" {
		return res, fail(WordNotPublished)
	}
	if e.Pending != "" && e.Pending != e.Commit {
		return res, fail(WordCatchUpPending)
	}
	branch, last := rec.branchOf(k, e), e.Commit
	res.Branch = branch
	if err := checkClone(cfg.CloneRoot, req.Project, req.Remote); err != nil {
		return res, fail(WordCloneUnsafe)
	}
	if cfg.CloneMaxBytes > 0 && diskUse(filepath.Join(cfg.CloneRoot, req.Project, ".git")) > cfg.CloneMaxBytes/2 {
		return res, fail(WordCloneFull)
	}
	home, env, herr := gitHome(cfg)
	if herr != nil {
		return res, fail(WordUnreachable)
	}
	defer os.RemoveAll(home)
	cloneGit := filepath.Join(cfg.CloneRoot, req.Project, ".git")
	step := func(creds bool, args ...string) (GitResult, error) {
		return p.git.Run(ctx, GitSpec{Argv: GitArgv(cloneGit, creds, req.Remote, cfg.Helper, args...), Env: env, Dir: home})
	}
	ok0 := func(r GitResult, err error) bool { return err == nil && r.ExitCode == 0 }

	// exactly this branch, asked of GitHub with the publish key: equal to the last published commit, there is nothing to take in
	ls, lerr := step(true, "ls-remote", "--refs", "--", req.Remote.URL(), "refs/heads/"+branch)
	if lerr != nil || ls.ExitCode != 0 {
		return res, p.explain(ctx, cfg, req, WordUnreachable)
	}
	f := strings.Fields(string(ls.Stdout))
	switch {
	case len(f) == 0:
		return res, fail(WordCatchUpGone)
	case len(f) != 2 || f[1] != "refs/heads/"+branch || !oidShape.MatchString(f[0]):
		return res, fail(WordCatchUpDiverged)
	case f[0] == last:
		res.State, res.Tip = CatchUpUpToDate, last
		return res, nil
	}
	// the closed refspec into a ref of the Bridge's own that nothing else uses
	in := "refs/cirak/catchup/" + req.Workspace + "/" + req.Agent
	// FIX-2853 P3-1: the ref and, after a refusal, the objects of this fetch are gone however the call ends (git's gc is off in GitArgv: only an explicit gc takes them away; the project's lock is held, so
	// nothing else of the clone is in flight, and every ref that matters, the published ones included, keeps its objects)
	kept := false
	defer func() {
		_, _ = step(false, "update-ref", "-d", in)
		if !kept {
			_, _ = step(false, "gc", "--quiet", "--prune=now")
		}
	}()
	if !ok0(step(true, "fetch", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--", req.Remote.URL(), "+refs/heads/"+branch+":"+in)) {
		return res, p.explain(ctx, cfg, req, WordUnreachable)
	}
	// FIX-2853 P2-3: git has no byte bound for a fetch, so what it brought is measured before anything else is done with it: the clone's size again against its cap, and no blob of last..tip over the
	// per-object bound of publishing (rev-list's own filter names every blob at or over the limit as "~<oid>")
	if cfg.CloneMaxBytes > 0 && diskUse(cloneGit) > cfg.CloneMaxBytes {
		return res, fail(WordCloneFull)
	}
	if cfg.MaxObjectBytes > 0 {
		ob, oerr := step(false, "rev-list", "--objects", "--no-object-names", "--filter=blob:limit="+strconv.FormatInt(cfg.MaxObjectBytes+1, 10), "--filter-print-omitted", in, "--not", last)
		if oerr != nil || ob.ExitCode != 0 || ob.Truncated {
			if oerr == nil && ob.ExitCode == 0 {
				return res, fail(WordTooBig)
			}
			return res, fail(WordBadBundle)
		}
		for _, l := range strings.Fields(string(ob.Stdout)) {
			if strings.HasPrefix(l, "~") {
				return res, fail(WordTooBig)
			}
		}
	}
	rv, verr := step(false, "rev-parse", "--verify", "-q", in+"^{commit}")
	tip := strings.TrimSpace(string(rv.Stdout))
	if verr != nil || rv.ExitCode != 0 || !oidShape.MatchString(tip) {
		return res, fail(WordBadBundle)
	}
	if tip == last {
		res.State, res.Tip = CatchUpUpToDate, last
		return res, nil
	}
	if !ok0(step(false, "cat-file", "-e", last+"^{commit}")) {
		return res, fail(WordBaseLost)
	}
	if !ok0(step(false, "merge-base", "--is-ancestor", last, tip)) {
		return res, fail(WordCatchUpDiverged)
	}
	cr, cerr := step(false, "rev-list", "--count", tip, "--not", last)
	n, _ := strconv.Atoi(strings.TrimSpace(string(cr.Stdout)))
	if cerr != nil || cr.ExitCode != 0 || n <= 0 {
		return res, fail(WordBadBundle)
	}
	if n > cfg.MaxCommits {
		return res, fail(WordTooBig)
	}
	// every commit, merges per parent, raw bytes: the protected-files rule of publishing holds for what a person published too (the agent's copy, and so the next publication, never carries it)
	lg, gerr := step(false, "log", "-m", "-z", "--name-only", "--no-renames", "--no-ext-diff", "--no-textconv", "--format=", tip, "--not", last)
	if gerr != nil || lg.ExitCode != 0 {
		return res, fail(WordBadBundle)
	}
	if lg.Truncated {
		return res, fail(WordTooBig)
	}
	paths := map[string]bool{}
	for _, pth := range strings.Split(string(lg.Stdout), "\x00") {
		if pth == "" {
			continue
		}
		if protectedPath(pth) {
			if isCodeowners(pth) {
				return res, fail(WordCodeowners)
			}
			return res, fail(WordWorkflowChange)
		}
		paths[pth] = true
	}
	if len(paths) > cfg.MaxPaths {
		return res, fail(WordTooBig)
	}
	// who wrote them: a count of distinct author addresses, nothing else is kept or said
	au, aerr := step(false, "log", "-z", "--format=%aE", tip, "--not", last)
	if aerr != nil || au.ExitCode != 0 || au.Truncated {
		return res, fail(WordBadBundle)
	}
	seen := map[string]bool{}
	for _, a := range strings.Split(string(au.Stdout), "\x00") {
		if a = strings.ToLower(strings.TrimSpace(a)); a != "" {
			seen[a] = true
		}
	}
	authors := len(seen)
	// the bundle last..tip from the Bridge's own clone, bounded
	bundle := filepath.Join(home, "catchup.bundle")
	if !ok0(step(false, "bundle", "create", bundle, in, "^"+last)) {
		return res, fail(WordBadBundle)
	}
	if fi, serr := os.Lstat(bundle); serr != nil || !fi.Mode().IsRegular() || fi.Size() > cfg.MaxBundleBytes {
		return res, fail(WordTooBig)
	}
	out, cuerr := p.cu.CatchUp(ctx, req.WorkspaceID, req.Agent, branch, last, tip, bundle)
	if cuerr != nil {
		var we *workspace.Error
		if errors.As(cuerr, &we) && (we.Reason == workspace.ReasonBusy || we.Reason == workspace.ReasonNotStopped || we.Reason == workspace.ReasonAgentRunning) {
			return res, fail(WordWorkspaceRunning)
		}
		return res, fail(WordUnreachable)
	}
	state := CatchUpMoved
	switch out {
	case docker.CatchUpMoved:
	case docker.CatchUpOwn, docker.CatchUpDirty:
		state = CatchUpWaits
	case docker.CatchUpNoRepo, docker.CatchUpNoBranch:
		return res, fail(WordNotFound)
	case docker.CatchUpBadBase:
		return res, fail(WordBaseLost)
	default:
		return res, fail(WordBadBundle)
	}
	// the objects are in the agent's copy: the new tip is the last one the Bridge published, so the next publication is a normal one (an agent that has not merged the commits is refused as not
	// descending from it, which is true)
	wait := 0
	if state == CatchUpWaits {
		wait = n
	}
	if err := saveRecord(cfg.RegistryDir, req.Project, req.WorkspaceID, req.Workspace, req.Agent, func(e *entry) { e.Commit, e.Pending, e.Branch, e.Waiting, e.Authors = tip, "", branch, wait, authors }, p.now()); err != nil {
		return res, fail(WordRecordDamaged)
	}
	pub := "refs/cirak/published/" + req.Workspace + "/" + req.Agent // the objects of the new base stay in the clone for the next incremental bundle
	if !ok0(step(false, "update-ref", pub, tip)) {
		p.log.Warn("workspace_catch_up", "project", req.Project, "outcome", "failed:published_ref")
	}
	kept = true
	res.State, res.Tip, res.Commits, res.Authors = state, tip, n, authors
	return res, nil
}
