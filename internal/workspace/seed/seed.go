// Package seed puts a project's repository into a workspace's `work/` before the workspace's first start (ADR-022 A1, slice WP2, D117 WP-DQ-2 (a)): the Bridge copies its own clone with
// `git clone --no-hardlinks` on the host, sets `origin` to the registry's https address, and gives the tree to the container's user with `docker.GrantTree`. Nothing here talks to a
// network, a daemon or the container; the container has never run while this writes.
//
// The seam is one method: Seeder.Seed("seed this workspace's directory from this project directory"). Who decides that a workspace is a project's (WP1's binding) is not here: the caller
// names the source.
package seed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// Error is a closed refusal: Reason is one of the words below and nothing else, so no path, no git output and no text of the repository reaches a caller, a log or a person.
type Error struct{ Reason string }

func (e *Error) Error() string { return "workspace seed refused: " + e.Reason }

// The closed reasons.
const (
	ReasonInvalid    = "seed_invalid_request"   // the request itself is not clean (a path, a name, a remote)
	ReasonSource     = "seed_source_unsafe"     // the project's clone is not a plain clone the seed will copy
	ReasonTooLarge   = "seed_too_large"         // the source, or the copy while it was made, passed the bound
	ReasonGitOld     = "git_too_old"            // git cannot run the seed's argv: its version does not parse or is below the feature floor 2.30 (not a security floor)
	ReasonGitUnavail = "git_unavailable"        // git could not be started
	ReasonFailed     = "seed_failed"            // git, the check of its result or the grant failed
	ReasonTimeout    = "seed_timeout"           // the seed did not finish in time (the half-made copy is removed at the next call)
	ReasonStarted    = "seed_started"           // the container has run: nothing is written, nothing is removed
	ReasonNotEmpty   = "seed_workdir_not_empty" // work/ holds something and no marker says the seed made it
	ReasonMarker     = "seed_marker"            // the marker is not one of the two words
	// SHARE-1 (ADR-022 A2): the closed words of an agent's copy. The caller maps them onto the provider's: agent_exists is workspace_agent_exists, agent_branch is workspace_agent_branch,
	// agent_no_space is workspace_storage (and every other refusal of the copy is workspace_storage too).
	ReasonAgentExists   = "agent_exists"   // work/<agent> is taken: nothing in work/ is touched
	ReasonAgentBranch   = "agent_branch"   // cirak/<agent> cannot be made (the repository's own branch is named `cirak`, or git refused)
	ReasonNoSpace       = "agent_no_space" // the free-space check ran before the clone and refused
	layoutName          = "layout"         // `<dir>/layout`: the word 2 for a workspace of layout 2; no file is layout 1
	stageName           = "stage"          // `<dir>/stage/<agent>`: where an agent's copy is made, a directory of the Bridge's own that the container never sees
	maxMarkerBytes      = 16
	markerName          = "seed"
	markerCopying       = "copying"
	markerDone          = "done"
	maxSourceEntries    = 2_000_000
	defaultSeedTimeout  = 10 * time.Minute
	sourceGitDir        = ".git"
	maxVersionLineBytes = 256
)

func refuse(reason string) error { return &Error{Reason: reason} }

// agentPattern is an agent's name (ADR-022 A2 2.1): it is a directory name under work/, so it can never be a path.
var agentPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)

// ValidAgent reports whether s is an agent name.
func ValidAgent(s string) bool { return agentPattern.MatchString(s) }

// Git is what the seed needs of git: run it, and ask its version. The production one is ExecGit; the tests use a fake (a fake git never touches a tree) or the real one.
type Git interface {
	Run(ctx context.Context, spec projects.RunSpec) (projects.RunResult, error)
	Version(ctx context.Context, env []string) (string, error)
}

// ExecGit runs the git binary at Path directly (never a shell), with exactly the environment it is given. Run discards git's output (as projects.ExecRunner does); Version reads at most
// one short line.
type ExecGit struct{ projects.ExecRunner }

// Version runs `git --version` in env and returns its first line.
func (g *ExecGit) Version(ctx context.Context, env []string) (string, error) {
	if g.Path == "" {
		return "", projects.ErrNotStarted
	}
	cmd := exec.CommandContext(ctx, g.Path, "--version")
	cmd.Env = append(make([]string, 0, len(env)), env...)
	cmd.Stdin = nil
	var out bytes.Buffer
	cmd.Stdout = &limitWriter{w: &out, n: maxVersionLineBytes}
	cmd.Stderr = io.Discard
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%w: %v", projects.ErrNotStarted, err)
	}
	return strings.TrimSpace(out.String()), nil
}

type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		_, _ = l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}

// Seeder is the seed's configuration. Zero values are refused at the first call, never defaulted to something looser.
type Seeder struct {
	Git       Git
	HomeDir   string        // an absolute directory of the Bridge's own, where the private git homes are made (as projects.RegistryDir is)
	MaxBytes  int64         // projects.clone_max_bytes
	Timeout   time.Duration // 0: ten minutes
	BridgeUID uint32        // the uid that owns the source and the copy
	// Floor says whether a git version can run the argv. Nil is FloorOK, the feature floor 2.30. Only a test sets it.
	Floor func(major, minor, patch int) bool
	// Poll is how often the copy is measured while git runs (0: 250 ms).
	Poll time.Duration

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// Request is one seed.
type Request struct {
	Dir          string          // the workspace's host directory, <state_dir>/<id>: holds `work/` and the marker
	Source       string          // the Bridge's clone, <clone_root>/<name>
	Remote       projects.Remote // the registry's remote: its https address becomes `origin`
	ContainerUID uint32          // the container user's mapped uid (docker.ContainerUID)
	NeverStarted bool            // the caller's proof that the container has never run (docker.Provider.NeverStarted)
	// Recheck asks that proof again. The seed calls it after the copy and before the grant, and again before the marker `done`: a start in between (the console's Start, any other starter)
	// ends the seed as seed_started, with the marker left `copying` and no grant or `done` written. A request without it is not clean; an error from it is "started" (fail closed).
	Recheck func(ctx context.Context) (neverStarted bool, err error)
	// Agent is SHARE-1's layout 2: the name of the workspace's first agent, whose repository is made at work/<Agent> (and `<Dir>/layout` says 2). Empty is layout 1: the repository is work/ itself.
	Agent string
}

var versionLine = regexp.MustCompile(`^git version ([0-9]+)\.([0-9]+)\.([0-9]+)(?:[.-][A-Za-z0-9._-]*)?$`)

// FloorOK is the feature floor: 2.30, the lowest git that can run the seed's argv. It is NOT a security floor. A distribution backports the 2024 fixes of the local clone (CVE-2024-32002,
// -32004, -32020, -32021, -32465) and keeps the upstream number (Ubuntu 24.04 prints 2.43.0), so a number cannot say whether a git is patched; the seed does not depend on one: it clones
// with --no-local (the objects go through git's transport, no raw copy of objects/ and no link of the source's objects/ is read as a file) and its preflight refuses alternates, shallow, grafts,
// commondir and any link under .git (ADR-022 A1 section 5 as amended by PR #1797 at b23ea8a, FIX-1797-2). 2.30 is a round number chosen as older than every flag of the argv: UNVERIFIED
// that each flag exists from 2.30 (from memory, no network), and UNVERIFIED what each version does with --no-local on a hostile source; the real-git tests run this machine's git only.
func FloorOK(major, minor, patch int) bool {
	_ = patch
	return major > 2 || major == 2 && minor >= 30
}

func (s *Seeder) lockFor(dir string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locks == nil {
		s.locks = map[string]*sync.Mutex{}
	}
	l := s.locks[dir]
	if l == nil {
		l = &sync.Mutex{}
		s.locks[dir] = l
	}
	return l
}

func cleanAbs(p string) bool { return p != "" && filepath.IsAbs(p) && filepath.Clean(p) == p }

// Seed fills `<req.Dir>/work` with the project's repository and writes the marker `done`. It is idempotent: a marker `done` answers nil at once. A marker `copying` (a crash) or no marker
// with an empty `work/` is seeded again, but only while the container has never run: a half-made copy is removed with an os.Root and nothing else is ever removed. Any other state is a
// closed refusal and nothing is written.
func (s *Seeder) Seed(ctx context.Context, req Request) error {
	if s.Git == nil || !cleanAbs(s.HomeDir) || s.MaxBytes <= 0 || !cleanAbs(req.Dir) || !cleanAbs(req.Source) || req.ContainerUID == 0 || req.ContainerUID == s.BridgeUID || req.Recheck == nil {
		return refuse(ReasonInvalid)
	}
	if req.Agent != "" && !ValidAgent(req.Agent) {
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
	state, err := readMarker(wsRoot)
	if err != nil {
		return err
	}
	if state == markerDone {
		return nil
	}
	workRoot, err := wsRoot.OpenRoot("work")
	if err != nil {
		return refuse(ReasonInvalid)
	}
	defer workRoot.Close()
	if state == "" { // no marker: work/ must be empty, it is not ours to touch otherwise
		names, err := listNames(workRoot)
		if err != nil {
			return refuse(ReasonInvalid)
		}
		if len(names) != 0 {
			return refuse(ReasonNotEmpty)
		}
	}
	if !req.NeverStarted { // nothing is written and nothing is removed once the container may have run
		return refuse(ReasonStarted)
	}

	// everything that can refuse comes before the first write
	home, err := os.MkdirTemp(s.HomeDir, "seed-home-")
	if err != nil {
		return refuse(ReasonFailed)
	}
	defer os.RemoveAll(home) // the seed's own temporary directory, made just above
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

	if err := writeMarker(wsRoot, markerCopying); err != nil {
		return refuse(ReasonFailed)
	}
	names, err := listNames(workRoot) // a copy a crash left: this call knows the container never ran
	if err != nil {
		return refuse(ReasonFailed)
	}
	for _, n := range names {
		if workRoot.RemoveAll(n) != nil {
			return refuse(ReasonFailed)
		}
	}
	if req.Agent != "" { // layout 2: said before anything is written into work/, so that a crash leaves a seed that is seeded again as layout 2
		if writeFileAtomic(wsRoot, layoutName, "2") != nil {
			return refuse(ReasonFailed)
		}
	} else {
		_ = wsRoot.Remove(layoutName) // a layout 1 seed after a crashed layout 2 one: the word of the old attempt is not this workspace's
	}
	work := filepath.Join(req.Dir, "work")
	target := work
	if req.Agent != "" {
		target = filepath.Join(work, req.Agent)
	}
	if err := s.clone(ctx, req, target, home, env); err != nil {
		return err
	}
	if projects.VerifyClone(target, req.Remote) != nil {
		return refuse(ReasonFailed)
	}
	if req.Agent != "" {
		if err := s.agentBranch(ctx, home, env, target, req.Agent); err != nil {
			return err
		}
	}
	_ = workRoot.RemoveAll(filepath.Join(req.Agent, ".git/logs")) // belt and braces for core.logAllRefUpdates=false: a reflog would name the source path and the Bridge host's identity (after the branch, which may write one)
	if err := s.stillNeverStarted(ctx, req); err != nil {         // the proof is a snapshot: a start since it was taken leaves the copy as it is
		return err
	}
	if _, err := docker.GrantTree(target, s.BridgeUID, req.ContainerUID, 0); err != nil {
		return refuse(ReasonFailed)
	}
	if err := s.stillNeverStarted(ctx, req); err != nil {
		return err
	}
	if err := writeMarker(wsRoot, markerDone); err != nil {
		return refuse(ReasonFailed)
	}
	return nil
}

// stillNeverStarted asks the request's Recheck: false, or an error, is seed_started (nothing is removed and the marker stays `copying`).
func (s *Seeder) stillNeverStarted(ctx context.Context, req Request) error {
	never, err := req.Recheck(ctx)
	if err != nil || !never {
		return refuse(ReasonStarted)
	}
	return nil
}

// State is the marker's word of a workspace directory: "" (no marker), "copying" (a seed is running or crashed) or "done". An unreadable or unknown marker is an error (seed_marker),
// never "none": the start guard refuses a start on it.
func State(dir string) (string, error) {
	if !cleanAbs(dir) {
		return "", refuse(ReasonInvalid)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return "", refuse(ReasonInvalid)
	}
	defer r.Close()
	return readMarker(r)
}

// Seeded reports whether the workspace's marker says `done`. A missing marker is false; an unreadable one is an error.
func Seeded(dir string) (bool, error) {
	if !cleanAbs(dir) {
		return false, refuse(ReasonInvalid)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return false, refuse(ReasonInvalid)
	}
	defer r.Close()
	st, err := readMarker(r)
	if err != nil {
		return false, err
	}
	return st == markerDone, nil
}

func (s *Seeder) checkGit(ctx context.Context, env []string) error {
	line, err := s.Git.Version(ctx, env)
	if err != nil {
		if errors.Is(err, projects.ErrNotStarted) {
			return refuse(ReasonGitUnavail)
		}
		return refuse(ReasonFailed)
	}
	m := versionLine.FindStringSubmatch(line)
	if m == nil {
		return refuse(ReasonGitOld) // a version the seed cannot read is not one it accepts
	}
	ma, _ := strconv.Atoi(m[1])
	mi, _ := strconv.Atoi(m[2])
	pa, _ := strconv.Atoi(m[3])
	floor := s.Floor
	if floor == nil {
		floor = FloorOK
	}
	if !floor(ma, mi, pa) {
		return refuse(ReasonGitOld)
	}
	return nil
}

// checkSource is the preflight of the Bridge's clone: a real directory of the Bridge's own, `.git` a real directory, no alternates, no shallow file, nothing but plain files and directories
// under `.git` (no link, no device, no socket, no FIFO), and a size within the bound. It reads through an os.Root and follows nothing.
func (s *Seeder) checkSource(cloneRoot, name string) error {
	parent, err := os.OpenRoot(cloneRoot)
	if err != nil {
		return refuse(ReasonSource)
	}
	defer parent.Close()
	fi, err := parent.Lstat(name)
	if err != nil || fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() || ownerOf(fi) != s.BridgeUID {
		return refuse(ReasonSource)
	}
	src, err := parent.OpenRoot(name)
	if err != nil {
		return refuse(ReasonSource)
	}
	defer src.Close()
	if gi, err := src.Lstat(sourceGitDir); err != nil || gi.Mode()&fs.ModeSymlink != 0 || !gi.IsDir() {
		return refuse(ReasonSource) // not a directory (a `gitdir:` file or a link)
	}
	for _, p := range []string{".git/objects/info/alternates", ".git/objects/info/http-alternates", ".git/shallow", ".git/info/grafts", ".git/commondir"} {
		if _, err := src.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			return refuse(ReasonSource)
		}
	}
	var total int64
	var n int
	var bad bool
	err = fs.WalkDir(src.FS(), ".", func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			bad = true
			return werr
		}
		if n++; n > maxSourceEntries {
			bad = true
			return errors.New("too many entries")
		}
		info, ierr := d.Info()
		if ierr != nil {
			bad = true
			return ierr
		}
		inGit := p == sourceGitDir || strings.HasPrefix(p, sourceGitDir+"/")
		if inGit && !(d.IsDir() || info.Mode().IsRegular()) {
			bad = true // a link, a device, a socket or a FIFO inside .git: git would copy or follow it
			return errors.New("not a plain entry")
		}
		total += info.Size()
		if total > s.MaxBytes {
			return errTooLarge
		}
		return nil
	})
	switch {
	case errors.Is(err, errTooLarge):
		return refuse(ReasonTooLarge)
	case err != nil || bad:
		return refuse(ReasonSource)
	}
	return nil
}

var errTooLarge = errors.New("too large")

func (s *Seeder) clone(ctx context.Context, req Request, work, home string, env []string) error {
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = defaultSeedTimeout
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var over atomic.Bool
	stop := make(chan struct{})
	var wg sync.WaitGroup
	poll := s.Poll
	if poll <= 0 {
		poll = 250 * time.Millisecond
	}
	wg.Add(1)
	go func() { // the bound is on the copy while it is made too: a source that grows, or a clone that expands
		defer wg.Done()
		t := time.NewTicker(poll)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if n, err := projects.DiskUse(work); err == nil && n > s.MaxBytes {
					over.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	// The one local clone: only `file` is allowed, and only for this call; no hook, no fsmonitor, no credential helper; --no-local sends the objects through git's transport (no raw copy of
	// objects/), --no-hardlinks keeps that true if a git ever copies; no reflog (it would carry the source path and the Bridge host's identity).
	clone := projects.RunSpec{Dir: home, Env: env, Argv: []string{"git",
		"-c", "protocol.allow=never", "-c", "protocol.file.allow=always", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "credential.helper=",
		"-c", "core.logAllRefUpdates=false", "clone", "--no-local", "--no-hardlinks", "--template=", "--no-tags", "--single-branch", "--", req.Source, work}}
	res, rerr := s.Git.Run(rctx, clone)
	close(stop)
	wg.Wait()
	if n, derr := projects.DiskUse(work); derr == nil && n > s.MaxBytes { // the monitor polls: a copy that passed the bound between two polls is measured once more here
		over.Store(true)
	}
	switch {
	case errors.Is(rerr, projects.ErrNotStarted):
		return refuse(ReasonGitUnavail)
	case over.Load():
		return refuse(ReasonTooLarge)
	case rerr != nil && errors.Is(rctx.Err(), context.DeadlineExceeded):
		return refuse(ReasonTimeout)
	case rerr != nil, res.ExitCode != 0:
		return refuse(ReasonFailed)
	}
	// origin: the registry's https address (a local clone's origin is the host path, which means nothing in the container). Run against the new .git only, in the same closed environment.
	setURL := projects.RunSpec{Dir: home, Env: env, Argv: []string{"git",
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "--git-dir=" + filepath.Join(work, ".git"), "remote", "set-url", "origin", req.Remote.URL()}}
	res, rerr = s.Git.Run(rctx, setURL)
	switch {
	case errors.Is(rerr, projects.ErrNotStarted):
		return refuse(ReasonGitUnavail)
	case rerr != nil && errors.Is(rctx.Err(), context.DeadlineExceeded):
		return refuse(ReasonTimeout)
	case rerr != nil, res.ExitCode != 0:
		return refuse(ReasonFailed)
	}
	return nil
}

// ownerOf is the owner of an entry (a test replaces it: a second user is not available to a test).
var ownerOf = ownerUID

func ownerUID(i fs.FileInfo) uint32 {
	if st, ok := i.Sys().(*syscall.Stat_t); ok {
		return st.Uid
	}
	return ^uint32(0)
}

// readMarker is "" (no marker), markerCopying or markerDone. The marker is one short regular file opened without following a link; anything else is ReasonMarker.
func readMarker(r *os.Root) (string, error) {
	fi, err := r.Lstat(markerName)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxMarkerBytes {
		return "", refuse(ReasonMarker)
	}
	f, err := r.Open(markerName)
	if err != nil {
		return "", refuse(ReasonMarker)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxMarkerBytes+1))
	if err != nil {
		return "", refuse(ReasonMarker)
	}
	switch s := strings.TrimSpace(string(b)); s {
	case markerCopying, markerDone:
		return s, nil
	}
	return "", refuse(ReasonMarker)
}

// writeMarker replaces the marker atomically (a temporary file, a sync, a rename, a sync of the directory): a crash leaves the old word or the new one, never a torn one.
func writeMarker(r *os.Root, word string) error { return writeFileAtomic(r, markerName, word) }

// writeFileAtomic is writeMarker for any one short file of the workspace directory.
func writeFileAtomic(r *os.Root, name, word string) error {
	tmp := name + ".tmp"
	_ = r.Remove(tmp)
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(word + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := r.Rename(tmp, name); err != nil {
		return err
	}
	d, err := r.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// maxWorkEntries bounds what the page's and the chooser's readers take from a work/ the container can fill with anything: more is an error (the reader fails closed), never a long scan
// (task #2079, review #2076 P2-2).
const maxWorkEntries = 4096

var errTooManyEntries = errors.New("seed: too many entries in a directory the container writes")

// listNamesBounded is listNames that stops at max entries and says so.
func listNamesBounded(r *os.Root, max int) ([]string, error) {
	d, err := r.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	var out []string
	for {
		ents, err := d.ReadDir(256)
		for _, e := range ents {
			if len(out) >= max {
				return nil, errTooManyEntries
			}
			out = append(out, e.Name())
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func listNames(r *os.Root) ([]string, error) {
	d, err := r.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	var out []string
	for {
		ents, err := d.ReadDir(256)
		for _, e := range ents {
			out = append(out, e.Name())
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}
