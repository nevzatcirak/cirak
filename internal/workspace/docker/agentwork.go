package docker

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/workstate"
)

// WORK-STATE (task #2725, D215): is an agent's work committed, and is it on GitHub? The read is lines.go's, by its rules: fixed argv, by exec, in the workspace's own container, as its user, with
// the overrides of linesGitConfig and the closed environment of linesGitEnv; nothing runs on the host. Git's answers are parsed by the workstate package, which cleans and cuts every text of the agent's
// repository. What is on GitHub is the publication record's commit (given by the caller, never a network call) compared with the agent's HEAD in the copy.

const (
	// WorkStopWait is the most a stop waits for the answer (D215): the read is asked once, bounded, and a stop never fails because of it.
	WorkStopWait  = 5 * time.Second
	workSmallMax  = 8 << 10
	workStatusMax = 16 << 10
	workLogMax    = 16 << 10
)

// workStopWait is WorkStopWait; a variable only so that a test can shorten it.
var workStopWait = WorkStopWait

// workRun is one call of the read; ok is false when the call could not be made or did not end.
func (p *Provider) workRun(ctx context.Context, id workspace.ID, dir string, max int, args ...string) (out []byte, code int, over, ok bool) {
	o, c, ov, err := p.linesRun(ctx, id, dir, linesArgv(args...), max)
	return o, c, ov, err == nil
}

// AgentWork reads the work in dir (/work or /work/<agent>) of a running workspace. published is the commit the Bridge published for this agent ("" when it never did). A workspace that is not running
// is never started: its Work says RepoNone with ok false. Every way to fail is a word of the Work, never an error.
func (p *Provider) AgentWork(ctx context.Context, id workspace.ID, dir, published string) (w workstate.Work, ok bool) {
	if !toolsDirOK(dir) {
		return workstate.Work{}, false
	}
	ictx, cancel := context.WithTimeout(ctx, callTimeout)
	info, err := p.eng.InspectContainer(ictx, ContainerName(id))
	cancel()
	if err != nil {
		return workstate.Work{}, false
	}
	if info.State.Status != "running" {
		return workstate.Work{}, false
	}
	// FIX-2814 P2-1: the filters of the agent's own config end before any call that reads a file; a config that cannot be closed is not read
	var word string
	if ctx, word = p.linesClose(ctx, id, dir); word != "" {
		if word == LinesNoGit {
			return workstate.Work{Repo: workstate.RepoNoGit}, true
		}
		return workstate.Work{}, false
	}
	// the folder's own repository: the prefix of the folder inside the repository is empty
	out, code, over, ran := p.workRun(ctx, id, dir, workSmallMax, "rev-parse", "--show-prefix")
	switch {
	case !ran:
		return workstate.Work{}, false
	case code == 127 || code == 126:
		return workstate.Work{Repo: workstate.RepoNoGit}, true
	case code != 0 || over:
		return workstate.Work{Repo: workstate.RepoNone}, true
	case strings.TrimSpace(string(out)) != "":
		return workstate.Work{Repo: workstate.RepoNested}, true
	}
	w = workstate.Work{Repo: workstate.RepoOK}
	if o, c, ov, r := p.workRun(ctx, id, dir, workSmallMax, "symbolic-ref", "-q", "--short", "HEAD"); r && c == 0 && !ov {
		w.Branch = workstate.ParseBranch(o)
	} else if r && c == 1 {
		w.Detached = true
	}
	if o, c, ov, r := p.workRun(ctx, id, dir, workSmallMax, "rev-parse", "-q", "--verify", "HEAD^{commit}"); r && c == 0 && !ov && linesOID.MatchString(strings.TrimSpace(string(o))) {
		w.Head = strings.TrimSpace(string(o))
	} else if r {
		w.NoCommit = true
	}
	if _, c, _, r := p.workRun(ctx, id, dir, workSmallMax, "rev-parse", "-q", "--verify", "REBASE_HEAD"); r && c == 0 {
		w.Rebase = true
	}
	if o, c, ov, r := p.workRun(ctx, id, dir, workStatusMax, "status", "--porcelain=v1", "-z", "--untracked-files=normal", "--no-renames", "--ignore-submodules=dirty"); r && (c == 0 || ov) {
		w.Files = workstate.ParseStatus(o, ov)
	}
	if w.Head != "" && !w.Detached && !w.Rebase {
		w.Commits = p.workCommits(ctx, id, dir, &w)
	}
	w.Pub = p.workPublished(ctx, id, dir, &w, published)
	return w.Cleaned(), true
}

// workCommits counts the commits since the work began: the merge-base of HEAD and the repository's own origin/HEAD, as AgentLines finds where the work began.
func (p *Provider) workCommits(ctx context.Context, id workspace.ID, dir string, w *workstate.Work) workstate.Commits {
	o, c, ov, r := p.workRun(ctx, id, dir, workSmallMax, "merge-base", "HEAD", "refs/remotes/origin/HEAD")
	base := strings.TrimSpace(string(o))
	if !r || c != 0 || ov || !linesOID.MatchString(base) {
		w.NoBase = true
		return workstate.Commits{}
	}
	o, c, ov, r = p.workRun(ctx, id, dir, workSmallMax, "rev-list", "--count", base+"..HEAD")
	n, many, good := workstate.ParseCount(o)
	if !r || c != 0 || ov || !good {
		return workstate.Commits{}
	}
	cm := workstate.Commits{Known: true, Count: n, Many: many}
	if n > 0 {
		if o, c, ov, r = p.workRun(ctx, id, dir, workLogMax, "log", "-z", "--format=%s", "-n", "3", "--no-color", base+"..HEAD"); r && (c == 0 || ov) {
			cm.Titles = workstate.ParseTitles(o)
		}
	}
	return cm
}

// workPublished compares the published commit (from the record) with HEAD: the same, some commits ahead, or not in the history any more.
func (p *Provider) workPublished(ctx context.Context, id workspace.ID, dir string, w *workstate.Work, published string) string {
	if published == "" {
		return workstate.PubNever
	}
	if !linesOID.MatchString(published) || w.Head == "" {
		return workstate.PubUnknown
	}
	if published == w.Head {
		return workstate.PubSame
	}
	_, c, _, r := p.workRun(ctx, id, dir, workSmallMax, "merge-base", "--is-ancestor", published, w.Head)
	switch {
	case !r:
		return workstate.PubUnknown
	case c == 0:
		o, cc, ov, rr := p.workRun(ctx, id, dir, workSmallMax, "rev-list", "--count", published+".."+w.Head)
		if n, _, good := workstate.ParseCount(o); rr && cc == 0 && !ov && good {
			w.Ahead = n
			return workstate.PubAhead
		}
		return workstate.PubUnknown
	}
	return workstate.PubDiverge
}

// snapshotWork asks the read once for each folder before a stop and keeps the answer, with its time, in the workspace's state directory. It is bounded by WorkStopWait as a whole and never
// returns an error: a stop never fails because of it. A folder whose read did not end is left out, and the older record is removed first, so a stop by the daemon or a crash leaves nothing.
func (p *Provider) snapshotWork(ctx context.Context, id workspace.ID) {
	dir := p.stateDirOf(id)
	workstate.Forget(dir)
	if p.cfg.WorkDirs == nil {
		return
	}
	wctx, cancel := context.WithTimeout(ctx, workStopWait)
	defer cancel()
	got := map[string]workstate.Work{}
	for _, d := range p.cfg.WorkDirs(wctx, id) {
		if wctx.Err() != nil {
			break
		}
		pub := ""
		if p.cfg.PublishedCommit != nil {
			pub = p.cfg.PublishedCommit(id, d)
		}
		if w, ok := p.AgentWork(wctx, id, d, pub); ok {
			got[d] = w
		}
	}
	if len(got) > 0 && wctx.Err() == nil {
		_ = workstate.Save(dir, p.workNow(), got)
	}
}

// StoppedWork is what the last stop saw of the folder, with the stop's time; ok is false when there is none ("Not known while it sleeps").
func (p *Provider) StoppedWork(id workspace.ID, dir string) (w workstate.Work, at time.Time, ok bool) {
	rec, err := workstate.Load(p.stateDirOf(id))
	if err != nil {
		return workstate.Work{}, time.Time{}, false
	}
	w, ok = rec.Work[dir]
	return w, rec.At, ok
}

func (p *Provider) stateDirOf(id workspace.ID) string {
	return filepath.Join(p.cfg.StateDir, string(id))
}

func (p *Provider) workNow() time.Time {
	if p.cfg.Now != nil {
		return p.cfg.Now()
	}
	return time.Now()
}
