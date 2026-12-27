package seed

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// SHARE-1 (task #2012, ADR-022 A2 slice 3, D128, D139): several agents of one project in one workspace. A workspace made after A2 has the layout 2: `<dir>/work/<agent>/` per agent,
// siblings, each an independent clone of the Bridge's own clone (DQ-2: no worktree, no alternates), each on its own branch `cirak/<agent>`. A workspace made before has layout 1 (`work/`
// is the one repository, one agent `main`, nothing changes for it).

// Layout is the layout of a workspace directory: 2 when `<dir>/layout` says so, 1 when there is no such file (every workspace made before A2). The file is the Bridge's own, outside
// work/; anything else in it is an error, never a guess.
func Layout(dir string) (int, error) {
	if !cleanAbs(dir) {
		return 0, refuse(ReasonInvalid)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return 0, refuse(ReasonInvalid)
	}
	defer r.Close()
	fi, err := r.Lstat(layoutName)
	if errors.Is(err, fs.ErrNotExist) {
		return 1, nil
	}
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxMarkerBytes {
		return 0, refuse(ReasonMarker)
	}
	f, err := r.Open(layoutName)
	if err != nil {
		return 0, refuse(ReasonMarker)
	}
	defer f.Close()
	b := make([]byte, maxMarkerBytes+1)
	n, _ := f.Read(b)
	if strings.TrimSpace(string(b[:n])) != "2" {
		return 0, refuse(ReasonMarker)
	}
	return 2, nil
}

// Agents lists the agents of a layout 2 workspace: the directories of `work/` that carry an agent's name and are real directories with a real `.git` directory (no link is followed).
// What else is in work/ is not an agent. Sorted.
func Agents(dir string) ([]string, error) {
	if !cleanAbs(dir) {
		return nil, refuse(ReasonInvalid)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, refuse(ReasonInvalid)
	}
	defer r.Close()
	w, err := r.OpenRoot("work")
	if err != nil {
		return nil, refuse(ReasonInvalid)
	}
	defer w.Close()
	all, err := listNamesBounded(w, maxWorkEntries)
	if err != nil {
		return nil, refuse(ReasonFailed)
	}
	var out []string
	for _, n := range all {
		if !ValidAgent(n) {
			continue
		}
		fi, err := w.Lstat(n)
		if err != nil || fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
			continue
		}
		sub, err := w.OpenRoot(n)
		if err != nil {
			continue
		}
		gi, gerr := sub.Lstat(".git")
		sub.Close()
		if gerr == nil && gi.Mode()&fs.ModeSymlink == 0 && gi.IsDir() {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, nil
}

// WorkNames lists every name in a workspace's `work/`, whatever it is: a repository, a plain directory, a file or a link (the container can make any of them). A name in this list is not
// free for a new agent, even when Agents does not list it (task #2033, P3-1 of #2027: a plain directory `a2` must not block every create without a name). Sorted.
func WorkNames(dir string) ([]string, error) {
	if !cleanAbs(dir) {
		return nil, refuse(ReasonInvalid)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, refuse(ReasonInvalid)
	}
	defer r.Close()
	w, err := r.OpenRoot("work")
	if err != nil {
		return nil, refuse(ReasonInvalid)
	}
	defer w.Close()
	all, err := listNamesBounded(w, maxWorkEntries)
	if err != nil {
		return nil, refuse(ReasonFailed)
	}
	sort.Strings(all)
	return all, nil
}

// AgentRequest is one agent's copy into a workspace that may be running.
type AgentRequest struct {
	Dir          string          // the workspace's host directory, <state_dir>/<id>
	Source       string          // the Bridge's clone, <clone_root>/<name>
	Remote       projects.Remote // the registry's remote: its https address becomes `origin`
	ContainerUID uint32
	Agent        string
	// Space is the free-space check (docker.CheckSpace for the state directory and the template's disk): it runs before the clone, because the stage is a third place that fills the disk. An
	// error is ReasonNoSpace with nothing made. A request without it is not clean.
	Space func() error
}

// agentBeforeRename runs just before the rename that moves the copy in (a test makes the taken name here).
var agentBeforeRename = func() {}

// agentBranchName is the branch the Bridge makes in an agent's copy.
func agentBranchName(agent string) string { return "cirak/" + agent }

// AddAgent makes `<dir>/work/<agent>` in a layout 2 workspace, whether or not its container runs (ADR-022 A2 2.2): free space first, then an independent clone from the Bridge's own clone in
// `<dir>/stage/<agent>` (a directory the container never sees, 0700), the seed's checks on the copy, the branch `cirak/<agent>` without a checkout, the grant of the tree to the container's
// user, and one rename into work/ that never replaces: a name that is taken (an agent's, or a directory the container made meanwhile) is ReasonAgentExists and nothing in work/ is touched.
// Whatever fails, the stage copy is removed.
func (s *Seeder) AddAgent(ctx context.Context, req AgentRequest) error {
	if s.Git == nil || !cleanAbs(s.HomeDir) || s.MaxBytes <= 0 || !cleanAbs(req.Dir) || !cleanAbs(req.Source) || req.ContainerUID == 0 || req.ContainerUID == s.BridgeUID || req.Space == nil || !ValidAgent(req.Agent) {
		return refuse(ReasonInvalid)
	}
	if _, err := projects.ParseRemote(req.Remote.String(), []string{req.Remote.Org}); err != nil {
		return refuse(ReasonInvalid)
	}
	name := filepath.Base(req.Source)
	cloneRoot := filepath.Dir(req.Source)
	if projects.ValidName(name) != nil || projects.CheckCloneRoot(cloneRoot) != nil {
		return refuse(ReasonInvalid)
	}
	l := s.lockFor(req.Dir)
	l.Lock()
	defer l.Unlock()

	wsRoot, err := os.OpenRoot(req.Dir)
	if err != nil {
		return refuse(ReasonInvalid)
	}
	defer wsRoot.Close()
	if lay, err := Layout(req.Dir); err != nil || lay != 2 {
		return refuse(ReasonInvalid) // an agent is made only in a layout 2 workspace
	}
	if st, err := readMarker(wsRoot); err != nil || st != markerDone {
		return refuse(ReasonNotEmpty) // the first agent is not there (yet): nothing is added to a workspace the seed has not finished
	}
	workRoot, err := wsRoot.OpenRoot("work")
	if err != nil {
		return refuse(ReasonInvalid)
	}
	defer workRoot.Close()
	if _, err := workRoot.Lstat(req.Agent); !errors.Is(err, fs.ErrNotExist) {
		return refuse(ReasonAgentExists) // taken, or unreadable: never replaced
	}
	home, err := os.MkdirTemp(s.HomeDir, "seed-home-")
	if err != nil {
		return refuse(ReasonFailed)
	}
	defer os.RemoveAll(home)
	cfgFile := filepath.Join(home, "gitconfig")
	if os.WriteFile(cfgFile, nil, 0o600) != nil {
		return refuse(ReasonFailed)
	}
	env := projects.CloneEnv(home, cfgFile)
	if err := s.checkGit(ctx, env); err != nil {
		return err
	}
	if err := s.checkSource(cloneRoot, name); err != nil {
		return err
	}
	if req.Space() != nil {
		return refuse(ReasonNoSpace)
	}
	if err := wsRoot.Mkdir(stageName, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return refuse(ReasonFailed)
	}
	if fi, err := wsRoot.Lstat(stageName); err != nil || fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
		return refuse(ReasonFailed)
	}
	stageRoot, err := wsRoot.OpenRoot(stageName)
	if err != nil {
		return refuse(ReasonFailed)
	}
	defer stageRoot.Close()
	if stageRoot.RemoveAll(req.Agent) != nil { // a copy a crash left
		return refuse(ReasonFailed)
	}
	moved := false
	defer func() {
		if !moved {
			_ = stageRoot.RemoveAll(req.Agent)
		}
	}()
	stage := filepath.Join(req.Dir, stageName, req.Agent)
	if err := s.clone(ctx, Request{Source: req.Source, Remote: req.Remote}, stage, home, env); err != nil {
		return err
	}
	if projects.VerifyClone(stage, req.Remote) != nil {
		return refuse(ReasonFailed)
	}
	if err := s.agentBranch(ctx, home, env, stage, req.Agent); err != nil {
		return err
	}
	_ = stageRoot.RemoveAll(filepath.Join(req.Agent, ".git/logs")) // after the branch, which may write a reflog that would name the Bridge host's identity
	// the copy is the Bridge's own files (git makes them 0644 and 0755): the container's user writes them only through the list GrantTree sets, and a directory moved in by rename keeps its own
	if _, err := docker.GrantTree(stage, s.BridgeUID, req.ContainerUID, 0); err != nil {
		return refuse(ReasonFailed)
	}
	agentBeforeRename() // a test seam: the container may make the name between the check above and the rename
	if err := renameNoReplace(stageRoot, workRoot, req.Agent); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return refuse(ReasonAgentExists)
		}
		return refuse(ReasonFailed)
	}
	moved = true
	return nil
}

// agentBranch makes `cirak/<agent>` in the new copy and points HEAD at it, WITHOUT a checkout: `git branch` then `git symbolic-ref` (not `git switch -c`), so no filter and no hook runs
// (A2 2.2, P3-1). The branch is made at the commit the clone checked out. A repository whose own branch is `cirak` blocks `cirak/<agent>` (a ref cannot be both a branch and a directory
// of branches): ReasonAgentBranch.
func (s *Seeder) agentBranch(ctx context.Context, home string, env []string, repo, agent string) error {
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = defaultSeedTimeout
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	gd := "--git-dir=" + filepath.Join(repo, ".git")
	br := agentBranchName(agent)
	for _, argv := range [][]string{{"branch", br}, {"symbolic-ref", "HEAD", "refs/heads/" + br}} {
		spec := projects.RunSpec{Dir: home, Env: env, Argv: append([]string{"git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "credential.helper=", "-c", "core.logAllRefUpdates=false", gd}, argv...)}
		res, err := s.Git.Run(rctx, spec)
		switch {
		case errors.Is(err, projects.ErrNotStarted):
			return refuse(ReasonGitUnavail)
		case err != nil && errors.Is(rctx.Err(), context.DeadlineExceeded):
			return refuse(ReasonTimeout)
		case err != nil, res.ExitCode != 0:
			return refuse(ReasonAgentBranch)
		}
	}
	return nil
}
