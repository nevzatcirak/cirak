package projects

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ADR-033 A1 (WP5, D117): the Bridge refreshes its own clone before the FIRST seed of a project's workspace, so that "do X in this repository" means the repository's present state. This is the
// only write the Bridge makes to a clone after onboarding: one `git fetch` of the default branch from the recorded origin, in the same private environment as the clone, with the same
// hardening, no hook, no submodule, bounded in time and in size. It writes only objects and two refs under `.git`; it never touches the clone's working tree, and it never touches any
// workspace's `work/`.

// Reasons of a refresh that did not happen. A refresh never fails a workspace: the caller opens it from the last state and says so (WorkspaceView.RefreshFailed).
const (
	ReasonRefreshGit     = "refresh_git_unavailable"
	ReasonRefreshSource  = "refresh_source"
	ReasonRefreshBranch  = "refresh_no_branch"
	ReasonRefreshFailed  = "refresh_failed"
	ReasonRefreshTimeout = "refresh_timeout"
	ReasonRefreshTooBig  = "refresh_too_large"
)

// RefreshedMarker is the Bridge's own file in a clone's `.git`: its content is the Unix time of the last successful refresh, in decimal. A clone has none until its first refresh (the age is then the time the
// clone was made, from `.git/HEAD`, which `git clone` writes once). Nothing a repository holds can put a file there: git never copies `.git` from a remote.
const RefreshedMarker = ".git/cirak-refreshed"

var refreshBranch = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)

// safeRefreshBranch is the branch name as the refresh may put it into an argument: the shape SafeBranch of the MCP layer allows, and nothing that git reads as an option or a revision
// operator.
func safeRefreshBranch(b string) bool {
	return refreshBranch.MatchString(b) && !strings.Contains(b, "..") && !strings.Contains(b, "//") && !strings.Contains(b, "@{") &&
		!strings.HasSuffix(b, "/") && !strings.HasSuffix(b, ".") && !strings.HasSuffix(b, ".lock")
}

// RefreshArgv is the fetch, element by element (ADR-033 A1): the URL is built from the validated remote (never read from the clone's config, which verifyClone has just compared with it),
// only https, no hook, no fsmonitor, inherited credential helpers reset and the configured one scoped to the organisation, objects checked on transfer, redirects off, no submodule, no
// tag, no automatic gc or maintenance, a forced update of the clone's own branch and of its remote-tracking ref (the Bridge's clone only mirrors the default branch), and the git
// directory named so that git never starts in the clone's working tree.
func RefreshArgv(rem Remote, helper, gitDir, branch string) []string {
	argv := []string{"git",
		"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
		"-c", "credential.helper="}
	if helper != "" {
		argv = append(argv, "-c", "credential.https://github.com/"+rem.Org+".helper="+helper)
	}
	return append(argv, "-c", "credential.useHttpPath=true", "-c", "transfer.fsckObjects=true", "-c", "fetch.fsckObjects=true", "-c", "http.followRedirects=false",
		"-c", "fetch.recurseSubmodules=false", "-c", "submodule.recurse=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "core.logAllRefUpdates=false",
		"--git-dir="+gitDir,
		"fetch", "--no-tags", "--no-recurse-submodules", "--update-head-ok", "--",
		rem.URL(), "+HEAD:refs/heads/"+branch, "+HEAD:refs/remotes/origin/"+branch)
}

// Refresher refreshes one project's clone. It reads its bounds from the configuration at every call (projects.clone_timeout_s, projects.clone_max_bytes).
type Refresher struct {
	cfg  *Config
	run  Runner
	now  func() time.Time
	poll time.Duration
	mu   sync.Mutex
	busy map[string]bool
}

// NewRefresher builds a Refresher over a Runner (ExecRunner in production, a fake in a test).
func NewRefresher(cfg *Config, run Runner) *Refresher {
	return &Refresher{cfg: cfg, run: run, now: time.Now, poll: 250 * time.Millisecond}
}

// MaxRefreshTime is the longest one refresh may take: the clone's own bound (projects.clone_timeout_s, 600 s by default) is for the first clone of a whole repository, a refresh is a delta
// that improves an interactive call (create_session) which holds the project's lock while it runs (FIX-1926, review #1934 P3-2).
const MaxRefreshTime = 60 * time.Second

// Refresh fetches the default branch of the clone <clone_root>/<name> from rem and returns nil; on a refusal or a failure the clone's refs and objects are as they were (git updates its refs
// last, after every object is checked) and what git was writing when it was stopped (a partial pack) is removed, so the clone's disk measure is the one it had before (cleanPartial); the error is closed. age is how old the clone's state is when the refresh did not happen (the last refresh, or the clone's own creation), and 0 when it
// did. The caller serialises a project's refresh and seed (the ensurer's lock of the project's root); a second refresh of the same clone at the same time is refused here as well.
func (r *Refresher) Refresh(ctx context.Context, name string, rem Remote) (age time.Duration, err *Error) {
	if r == nil || r.cfg == nil || r.run == nil {
		return 0, fail("UPSTREAM_FAILURE", ReasonRefreshGit, "the refresh is not wired")
	}
	if ValidName(name) != nil || !validRemote(rem) {
		return 0, fail("INVALID_INPUT", ReasonRefreshSource, "the project is not a valid one")
	}
	if cerr := CheckCloneRoot(r.cfg.CloneRoot); cerr != nil {
		return 0, fail("FORBIDDEN", ReasonRefreshSource, "the clone root is not safe")
	}
	if a, ok := r.run.(interface{ Available() bool }); ok && !a.Available() {
		return 0, fail("UPSTREAM_FAILURE", ReasonRefreshGit, "git could not be started")
	}
	dest := filepath.Join(r.cfg.CloneRoot, name)
	if filepath.Dir(dest) != r.cfg.CloneRoot {
		return 0, fail("INVALID_INPUT", ReasonRefreshSource, "the destination is not directly under the clone root")
	}
	r.mu.Lock()
	if r.busy == nil {
		r.busy = map[string]bool{}
	}
	if r.busy[dest] {
		r.mu.Unlock()
		return 0, fail("CONFLICT", ReasonRefreshSource, "the clone is being refreshed")
	}
	r.busy[dest] = true
	r.mu.Unlock()
	defer func() { r.mu.Lock(); delete(r.busy, dest); r.mu.Unlock() }()

	branch, since, serr := r.checkSource(dest, rem)
	if serr != nil {
		return r.ageSince(since), serr
	}
	if ferr := r.fetch(ctx, dest, rem, branch); ferr != nil {
		return r.ageSince(since), ferr
	}
	_ = markRefreshed(dest, r.now()) // the fetch worked: if only the age cannot be recorded, the next failure reports the older age
	return 0, nil
}

func validRemote(rem Remote) bool {
	_, err := ParseRemote(rem.String(), []string{rem.Org})
	return err == nil
}

func (r *Refresher) ageSince(t time.Time) time.Duration {
	if t.IsZero() {
		return 0
	}
	if d := r.now().Sub(t); d >= time.Second {
		return d
	}
	return time.Second // the time is known and it is less than a second ago: a clone just made is "less than a minute", never "its age is not known" (START-23, task #2099)
}

// checkSource is the preflight of the clone to refresh: the post-clone checks of ADR-033 section 5 (a real directory of the Bridge's own, a real `.git`, the single origin equal to the built
// URL, no executable hook), no alternates, shallow file, grafts or commondir, and a HEAD that names a branch. since is when the clone's state dates from (zero when it cannot be read).
func (r *Refresher) checkSource(dest string, rem Remote) (branch string, since time.Time, err *Error) {
	if verr := verifyClone(dest, rem); verr != nil {
		return "", time.Time{}, fail("UPSTREAM_FAILURE", ReasonRefreshSource, "the clone is not as the clone check wants it")
	}
	root, rerr := os.OpenRoot(dest)
	if rerr != nil {
		return "", time.Time{}, fail("UPSTREAM_FAILURE", ReasonRefreshSource, "the clone cannot be opened")
	}
	defer root.Close()
	since = clonedAt(root)
	cleanPartial(root) // what a stopped fetch of an earlier run left is not the clone's size
	for _, p := range []string{".git/objects/info/alternates", ".git/objects/info/http-alternates", ".git/shallow", ".git/info/grafts", ".git/commondir"} {
		if _, lerr := root.Lstat(p); !errors.Is(lerr, fs.ErrNotExist) {
			return "", since, fail("UPSTREAM_FAILURE", ReasonRefreshSource, "the clone has an entry the refresh does not accept")
		}
	}
	b, berr := headBranch(root)
	if berr != nil || !safeRefreshBranch(b) {
		return "", since, fail("UPSTREAM_FAILURE", ReasonRefreshBranch, "the clone's HEAD is not a branch the refresh can name")
	}
	if n, derr := diskUse(dest); derr != nil || n > r.cfg.CloneMaxBytes {
		return "", since, fail("UPSTREAM_FAILURE", ReasonRefreshTooBig, "the clone is already past projects.clone_max_bytes")
	}
	return b, since, nil
}

// clonedAt is when the clone's state dates from: the last refresh marker's content, or the modification time of `.git/HEAD` (written once by `git clone`). Both are read through the root, only
// when regular files, the marker at most 32 bytes.
func clonedAt(root *os.Root) time.Time {
	if fi, err := root.Lstat(RefreshedMarker); err == nil && fi.Mode().IsRegular() {
		if f, err := root.Open(RefreshedMarker); err == nil {
			buf := make([]byte, 32)
			n, _ := io.ReadFull(f, buf)
			_ = f.Close()
			if sec, perr := strconv.ParseInt(strings.TrimSpace(string(buf[:n])), 10, 64); perr == nil && sec > 0 {
				return time.Unix(sec, 0)
			}
		}
	}
	if fi, err := root.Lstat(".git/HEAD"); err == nil && fi.Mode().IsRegular() {
		return fi.ModTime()
	}
	return time.Time{}
}

// headBranch reads `.git/HEAD` through the root, at most 256 bytes, only as `ref: refs/heads/<name>`.
func headBranch(root *os.Root) (string, error) {
	fi, err := root.Lstat(".git/HEAD")
	if err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("head")
	}
	f, err := root.Open(".git/HEAD")
	if err != nil {
		return "", errors.New("head")
	}
	defer f.Close()
	buf := make([]byte, 256)
	n, _ := io.ReadFull(f, buf)
	name, ok := strings.CutPrefix(strings.TrimSuffix(string(buf[:n]), "\n"), "ref: refs/heads/")
	if !ok || name == "" {
		return "", errors.New("head")
	}
	return name, nil
}

func (r *Refresher) fetch(ctx context.Context, dest string, rem Remote, branch string) *Error {
	home, err := os.MkdirTemp(r.cfg.RegistryDir, gitHomePrefix)
	if err != nil {
		return fail("UPSTREAM_FAILURE", ReasonRefreshFailed, "the private git home could not be created")
	}
	defer os.RemoveAll(home) // Cirak's own temporary directory, created just above
	gitConfig := filepath.Join(home, "gitconfig")
	if err := os.WriteFile(gitConfig, nil, 0o600); err != nil {
		return fail("UPSTREAM_FAILURE", ReasonRefreshFailed, "the private git config could not be created")
	}
	spec := RunSpec{Argv: RefreshArgv(rem, r.cfg.EffectiveHelper(), filepath.Join(dest, ".git"), branch), Env: CloneEnv(home, gitConfig), Dir: home}

	bound := r.cfg.CloneTimeout
	if bound <= 0 || bound > MaxRefreshTime {
		bound = MaxRefreshTime
	}
	rctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	var over atomic.Bool
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // the disk bound, as the clone's: a timeout alone is not a size bound
		defer wg.Done()
		t := time.NewTicker(r.poll)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if n, derr := diskUse(dest); derr == nil && n > r.cfg.CloneMaxBytes {
					over.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	res, rerr := r.run.Run(rctx, spec)
	close(stop)
	wg.Wait()
	if n, derr := diskUse(dest); derr == nil && n > r.cfg.CloneMaxBytes { // the monitor polls: a fetch that passed the bound between two polls is measured once more
		over.Store(true)
	}
	if rerr != nil || res.ExitCode != 0 { // git was stopped (SIGKILL: it cannot clean up) or failed: what it was writing is not part of the clone
		if root, oerr := os.OpenRoot(dest); oerr == nil {
			cleanPartial(root)
			root.Close()
		}
	}
	switch {
	case errors.Is(rerr, ErrNotStarted):
		return fail("UPSTREAM_FAILURE", ReasonRefreshGit, "git could not be started")
	case over.Load():
		return fail("UPSTREAM_FAILURE", ReasonRefreshTooBig, "the fetch passed projects.clone_max_bytes and was stopped")
	case rerr != nil && errors.Is(rctx.Err(), context.DeadlineExceeded):
		return fail("UPSTREAM_FAILURE", ReasonRefreshTimeout, "the fetch did not finish within projects.clone_timeout_s and was stopped")
	case rerr != nil, res.ExitCode != 0:
		return fail("UPSTREAM_FAILURE", ReasonRefreshFailed, "git fetch failed")
	}
	// what the fetch left is checked as what the clone left: the origin still the built URL, no executable hook (a fetch writes neither; this is the proof)
	if verr := verifyClone(dest, rem); verr != nil {
		return fail("UPSTREAM_FAILURE", ReasonRefreshSource, "the clone is not as the clone check wants it after the fetch")
	}
	return nil
}

// markRefreshed writes the marker: a regular file of the Bridge's own, 0600, never through a link (a marker that is not regular is refused).
func markRefreshed(dest string, now time.Time) error {
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	if fi, err := root.Lstat(RefreshedMarker); err == nil && !fi.Mode().IsRegular() {
		return errors.New("marker")
	}
	f, err := root.OpenFile(RefreshedMarker, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(strconv.FormatInt(now.Unix(), 10) + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// cleanPartial removes what git leaves behind when it is stopped in the middle of a fetch and cannot clean up after itself: `objects/pack/tmp_pack_*` and `tmp_idx_*` (regular files) and the
// `objects/incoming-*` directories (their regular files, then the directory). Only those names, only regular files, all through the root (a link is never followed and never removed);
// they are the Bridge's own files and part of no object the clone has: git moves a finished pack to its final name, so a name with these prefixes is never a pack in use. Errors are
// ignored: a file that stays is only what it was before.
func cleanPartial(root *os.Root) {
	if d, err := root.Open(".git/objects/pack"); err == nil {
		ents, _ := d.ReadDir(-1)
		d.Close()
		for _, e := range ents {
			if n := e.Name(); e.Type().IsRegular() && (strings.HasPrefix(n, "tmp_pack_") || strings.HasPrefix(n, "tmp_idx_")) {
				_ = root.Remove(".git/objects/pack/" + n)
			}
		}
	}
	if d, err := root.Open(".git/objects"); err == nil {
		ents, _ := d.ReadDir(-1)
		d.Close()
		for _, e := range ents {
			n := e.Name()
			if !e.IsDir() || !strings.HasPrefix(n, "incoming-") {
				continue
			}
			dir := ".git/objects/" + n
			if sub, err := root.Open(dir); err == nil {
				inner, _ := sub.ReadDir(-1)
				sub.Close()
				for _, f := range inner {
					if f.Type().IsRegular() {
						_ = root.Remove(dir + "/" + f.Name())
					}
				}
			}
			_ = root.Remove(dir)
		}
	}
}
