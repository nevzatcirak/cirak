package projects

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// ADR-033 S2 (D55 Q3): Cirak runs the clone. The argv is a Go slice built from validated parts, there is no shell in Cirak's own argv, git runs in a private
// environment, the destination is measured while git runs, and the result is verified before the project counts as cloned. The credential reaches git only
// through the configured helper (the helper protocol): never argv, never the environment, never the URL, never .git/config.

// Error is the closed outcome of an onboarding step. The MCP layer maps Code to the typed error the client sees. Message never carries a URL, a credential or
// any git output; it may name the exact destination path the operator must look at (ADR-033 section 5).
type Error struct {
	Code      string
	Reason    string
	Message   string
	Retryable bool
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func fail(code, reason, msg string) *Error { return &Error{Code: code, Reason: reason, Message: msg} }

// ErrNotStarted is returned by a Runner when git could not be started at all: nothing ran, nothing changed.
var ErrNotStarted = errors.New("git could not be started")

// RunSpec is one git invocation: Argv[0] is the literal "git", Env the COMPLETE environment (nothing is inherited), Dir the working directory.
type RunSpec struct {
	Argv []string
	Env  []string
	Dir  string
	// Capture (PROJECT-REMOVE) is how many bytes of git's stdout the result keeps (the first ones; 0 keeps none, as every clone and fetch). It is for a question that git answers by printing.
	Capture int
	// Stdin and Stdout (PROJECT-REMOVE, D230) feed and drain a git that streams (a bundle made to stdout, a bundle verified from stdin). Stdout, when set, takes ALL of git's stdout and Capture is not used.
	Stdin  io.Reader
	Stdout io.Writer
}

// RunResult is the exit status of a git run and, for a failed one, the closed Kind its stderr was read as (CLONE-KEY, D210). The text of git's stderr is read through a cap only
// to choose that word and is dropped inside the runner: it can reach neither a log nor a result.
type RunResult struct {
	ExitCode int
	Kind     string // "" or one of the GitKind words
	Out      []byte // the first spec.Capture bytes of stdout
}

// The closed reading of a failed git's stderr (CLONE-KEY, D210). A text that fits none is "".
const (
	GitKindLogin    = "needs_login" // git asked for a login, or the login was refused (GitHub answers a private repository to no key like that)
	GitKindNotFound = "not_found"   // the server says it is not there, or that the key cannot read it
	GitKindNetwork  = "network"     // the host could not be reached
)

// maxGitStderr bounds what is read of git's stderr: the last part, where git's `fatal:` line is.
const maxGitStderr = 4 << 10

// ClassifyGitStderr reads the (capped) stderr of a failed git as one closed word, "" for a text that fits none. LC_ALL=C is set in CloneEnv, so the words are git's English ones.
func ClassifyGitStderr(b []byte) string {
	// Only git's own lines are read: `fatal:` and `remote:`. An `error:` or `warning:` line can carry a file name that the repository chose.
	var own []string
	for _, ln := range strings.Split(string(b), "\n") {
		ln = strings.ToLower(strings.TrimSpace(ln))
		if strings.HasPrefix(ln, "fatal:") || strings.HasPrefix(ln, "remote:") {
			own = append(own, ln)
		}
	}
	t := strings.Join(own, "\n")
	has := func(w ...string) bool {
		for _, x := range w {
			if strings.Contains(t, x) {
				return true
			}
		}
		return false
	}
	switch {
	case has("could not read username", "could not read password", "terminal prompts disabled", "authentication failed", "invalid username or password", "bad credentials", "error: 401"):
		return GitKindLogin
	case has("repository not found", "not found", "error: 404", "error: 403", "access denied", "permission to", "permission denied"):
		return GitKindNotFound
	case has("could not resolve host", "failed to connect", "connection refused", "connection timed out", "operation timed out", "network is unreachable", "couldn't connect", "ssl connection", "tls connection", "ssl certificate"):
		return GitKindNetwork
	}
	return ""
}

// headWriter keeps the first max bytes written to it and discards the rest.
type headWriter struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (w *headWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if room := w.max - len(w.b); room > 0 {
		w.b = append(w.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (w *headWriter) bytes() []byte {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.b...)
}

// tailWriter keeps the last max bytes written to it and discards the rest, so git never blocks on a full pipe.
type tailWriter struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (w *tailWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.b = append(w.b, p...)
	if len(w.b) > w.max {
		w.b = append(w.b[:0], w.b[len(w.b)-w.max:]...)
	}
	return len(p), nil
}

func (w *tailWriter) bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.b...)
}

// Runner starts git. The production runner is ExecRunner; the tests use a fake, so no test starts a process or touches a network.
type Runner interface {
	Run(ctx context.Context, spec RunSpec) (RunResult, error)
}

// ExecRunner runs the git binary at Path directly (os/exec, never a shell), with exactly spec.Env, its own process group (the whole group is killed when the
// context ends) and its stdout discarded; its stderr is kept only as far as ClassifyGitStderr needs, and dropped.
type ExecRunner struct{ Path string }

// Available reports whether there is a git binary to start.
func (r *ExecRunner) Available() bool { return r != nil && r.Path != "" }

// Run implements Runner.
func (r *ExecRunner) Run(ctx context.Context, spec RunSpec) (RunResult, error) {
	if r == nil || r.Path == "" || len(spec.Argv) == 0 {
		return RunResult{}, ErrNotStarted
	}
	cmd := exec.Command(r.Path, spec.Argv[1:]...)
	cmd.Args[0] = spec.Argv[0]
	cmd.Env = append(make([]string, 0, len(spec.Env)), spec.Env...) // non-nil: an empty list is an empty environment, never "inherit"
	cmd.Dir = spec.Dir
	cmd.Stdin = spec.Stdin
	errTail := &tailWriter{max: maxGitStderr}
	cmd.Stdout, cmd.Stderr = io.Discard, errTail
	var head *headWriter
	if spec.Capture > 0 {
		head = &headWriter{max: spec.Capture}
		cmd.Stdout = head
	}
	if spec.Stdout != nil {
		cmd.Stdout = spec.Stdout
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return RunResult{}, fmt.Errorf("%w: %v", ErrNotStarted, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var ee *exec.ExitError
		switch {
		case err == nil:
			return RunResult{Out: head.bytes()}, nil
		case errors.As(err, &ee):
			return RunResult{ExitCode: ee.ExitCode(), Kind: ClassifyGitStderr(errTail.bytes()), Out: head.bytes()}, nil
		default:
			return RunResult{}, err
		}
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		return RunResult{}, ctx.Err()
	}
}

// CloneArgv is the clone of ADR-033 section 5, element by element: no shell, `--` before the built URL and the destination, protocols restricted to https,
// hooks and fsmonitor off, an empty template (git would otherwise copy the system template's executable hooks/*.sample into every clone), the inherited credential helpers reset and the helper scoped to the organisation's URL (omitted without a helper: an anonymous
// clone), fsck on transfer, redirects off, one branch and no tags. The URL is the one Remote.URL builds from the validated parts.
func CloneArgv(rem Remote, helper, dest string) []string {
	argv := []string{"git",
		"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
		"-c", "credential.helper="}
	if helper != "" {
		argv = append(argv, "-c", "credential.https://github.com/"+rem.Org+".helper="+helper)
	}
	return append(argv, "-c", "credential.useHttpPath=true", "-c", "transfer.fsckObjects=true", "-c", "http.followRedirects=false",
		"clone", "--template=", "--no-tags", "--single-branch", "--", rem.URL(), dest)
}

// clonePath is the PATH of git and of the credential helper it runs: fixed, never the Bridge's own.
const clonePath = "/usr/bin:/bin"

// CloneEnv is the COMPLETE private environment of git (ADR-033 section 4): an empty Cirak-owned HOME and gitconfig, the system config off, no prompt, no LFS
// filter driver, a fixed locale and PATH. No GIT_* variable and no proxy variable of the Bridge's own environment is inherited.
func CloneEnv(home, gitConfig string) []string {
	return []string{"HOME=" + home, "GIT_CONFIG_GLOBAL=" + gitConfig, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1",
		"PATH=" + clonePath, "LC_ALL=C"}
}

// Cloner clones one repository under projects.clone_root. It reads its bounds from the configuration at every call.
type Cloner struct {
	cfg  *Config
	reg  *Registry
	run  Runner
	poll time.Duration // how often the destination is measured while git runs
}

// NewCloner builds a Cloner over a Runner.
func NewCloner(cfg *Config, reg *Registry, run Runner) *Cloner {
	return &Cloner{cfg: cfg, reg: reg, run: run, poll: 250 * time.Millisecond}
}

const gitHomePrefix = "git-home-"

// RemoveStaleHomes deletes the private git homes a killed Bridge left in the registry directory. Only real directories with Cirak's own prefix go, through
// an os.Root so nothing outside the registry directory can be reached. Call it at start, before any clone.
func (c *Cloner) RemoveStaleHomes() error {
	root, err := os.OpenRoot(c.cfg.RegistryDir)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), gitHomePrefix) {
			if err := root.RemoveAll(e.Name()); err != nil {
				return err
			}
		}
	}
	return nil
}

// Dest is the destination of a project: always <clone_root>/<name>, never a path from a request.
func (c *Cloner) Dest(name string) string { return filepath.Join(c.cfg.CloneRoot, name) }

// Preflight is everything that can refuse a clone before any state changes: the clone root itself is Lstat-ed and owner-checked, and the destination must
// not exist (an existing path, a symbolic link included, is CONFLICT: nothing here reuses, overwrites or deletes it).
func (c *Cloner) Preflight(name string) *Error {
	if err := CheckCloneRoot(c.cfg.CloneRoot); err != nil {
		return fail("FORBIDDEN", "clone_root_unsafe", err.Error())
	}
	if a, ok := c.run.(interface{ Available() bool }); ok && !a.Available() { // answered in the call, before any state changes
		return &Error{Code: "UPSTREAM_FAILURE", Reason: "git_unavailable", Message: "git could not be started; nothing was cloned", Retryable: true}
	}
	dest := c.Dest(name)
	if filepath.Dir(dest) != c.cfg.CloneRoot {
		return fail("INVALID_INPUT", "destination_outside", "the destination is not directly under the clone root")
	}
	_, err := os.Lstat(dest)
	switch {
	case err == nil:
		return fail("CONFLICT", "destination_exists", "the destination "+dest+" already exists and is never reused or overwritten; look at it, remove it by hand if it is a leftover, and onboard again with a new idempotency key")
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return &Error{Code: "UPSTREAM_FAILURE", Reason: "destination_unreadable", Message: "the destination cannot be inspected", Retryable: true}
	}
}

// Run clones rem into <clone_root>/<name> (Preflight has passed) and verifies the result. The timeout and the disk bound abort git; a timeout or a lost
// process is UNKNOWN_OUTCOME (never retried here), every other failure UPSTREAM_FAILURE. Nothing is deleted on a failure, except one thing (CLONE-KEY): when git itself failed and the
// destination, which did not exist when this call began, is an EMPTY directory, this call removes that directory (os.Remove: never a file, a link or a tree).
func (c *Cloner) Run(ctx context.Context, name string, rem Remote) *Error {
	dest := c.Dest(name)
	home, err := os.MkdirTemp(c.cfg.RegistryDir, gitHomePrefix)
	if err != nil {
		return &Error{Code: "UPSTREAM_FAILURE", Reason: "private_home", Message: "the private git home could not be created", Retryable: true}
	}
	defer os.RemoveAll(home) // Cirak's own temporary directory, created just above; never a clone or a registry entry
	gitConfig := filepath.Join(home, "gitconfig")
	if err := os.WriteFile(gitConfig, nil, 0o600); err != nil {
		return &Error{Code: "UPSTREAM_FAILURE", Reason: "private_home", Message: "the private git config could not be created", Retryable: true}
	}
	helper := c.cfg.EffectiveHelper()
	spec := RunSpec{Argv: CloneArgv(rem, helper, dest), Env: CloneEnv(home, gitConfig), Dir: c.cfg.CloneRoot}
	_, lerr := os.Lstat(dest)
	absentAtStart := errors.Is(lerr, fs.ErrNotExist) // only a directory that was not there when this call began can be this call's own

	rctx, cancel := context.WithTimeout(ctx, c.cfg.CloneTimeout)
	defer cancel()
	var over atomic.Bool
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // the disk bound: a timeout alone is not a size bound
		defer wg.Done()
		t := time.NewTicker(c.poll)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if n, err := diskUse(dest); err == nil && n > c.cfg.CloneMaxBytes {
					over.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	res, rerr := c.run.Run(rctx, spec)
	close(stop)
	wg.Wait()
	switch {
	case errors.Is(rerr, ErrNotStarted):
		return &Error{Code: "UPSTREAM_FAILURE", Reason: "git_unavailable", Message: "git could not be started; nothing was cloned", Retryable: true}
	case over.Load():
		return fail("UPSTREAM_FAILURE", "over_clone_max_bytes", fmt.Sprintf("the clone was aborted: it passed projects.clone_max_bytes (%d); the partial directory %s was left in place, remove it by hand before onboarding again", c.cfg.CloneMaxBytes, dest))
	case rerr != nil && errors.Is(rctx.Err(), context.DeadlineExceeded):
		return fail("UNKNOWN_OUTCOME", "clone_timeout", "the clone did not finish within projects.clone_timeout_s and was stopped; it is NOT retried: look at "+dest+", remove it by hand if it is partial, and onboard again with a new idempotency key")
	case rerr != nil:
		return fail("UNKNOWN_OUTCOME", "clone_lost", "the clone process was lost; it is NOT retried: look at "+dest+", remove it by hand if it is partial, and onboard again with a new idempotency key")
	case res.ExitCode != 0:
		return c.gitFailed(dest, res.Kind, absentAtStart, helper != "")
	}
	return verifyClone(dest, rem)
}

// gitFailed is the answer to a git that ran and failed (CLONE-KEY, D210): the closed reason the stderr was read as, said with what is missing and where it is set. The advice about a
// partial directory is given only when there is one after the failure; an empty one that this call made is removed here.
func (c *Cloner) gitFailed(dest, kind string, absentAtStart, keyed bool) *Error {
	left := ""
	if fi, err := os.Lstat(dest); err == nil {
		if absentAtStart && fi.IsDir() && os.Remove(dest) == nil { // Lstat: a link is not a directory; rmdir refuses a directory that holds anything
			fi = nil
		}
		if fi != nil {
			left = "; the directory " + dest + " may hold a partial clone, remove it by hand before onboarding again"
		}
	}
	switch {
	case fetched(dest): // the clone reached the repository: nothing of the network or the key can be the reason now
		return fail("UPSTREAM_FAILURE", "fetched_not_written", "It was fetched, but its files could not be written here"+left)
	case kind == GitKindNetwork:
		e := fail("UPSTREAM_FAILURE", "github_unreachable", "GitHub could not be reached; try again later"+left)
		e.Retryable = true
		return e
	case (kind == GitKindLogin || kind == GitKindNotFound) && !keyed:
		return fail("UPSTREAM_FAILURE", "no_read_key", "It is private, or the name is wrong; there is no key for reading private projects: add it under Settings, GitHub"+left)
	case kind == GitKindLogin:
		return fail("UPSTREAM_FAILURE", "key_refused", "GitHub did not accept the key for reading private projects: replace it under Settings, GitHub"+left)
	case kind == GitKindNotFound:
		return fail("UPSTREAM_FAILURE", "not_found", "GitHub cannot find it with the key for reading private projects: the name is wrong, or the key cannot read it"+left)
	}
	return fail("UPSTREAM_FAILURE", "clone_failed", "git clone failed"+left)
}

// fetched tells whether the clone got as far as the repository's refs (a remote-tracking ref or packed refs under dest/.git): git writes them after the objects arrived, so a later
// failure (the checkout of a path this disk cannot hold) is not a failure of the network or the key.
func fetched(dest string) bool {
	found := false
	_ = filepath.WalkDir(filepath.Join(dest, ".git", "refs", "remotes"), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	if found {
		return true
	}
	if b, err := os.ReadFile(filepath.Join(dest, ".git", "packed-refs")); err == nil && strings.Contains(string(b), " refs/remotes/") {
		return true
	}
	return false
}

const maxGitConfigBytes = 64 << 10

// verifyClone is the post-clone check of ADR-033 section 5, before any session: the destination is a real directory owned by the service user, .git is a real
// directory directly in it (no symbolic link, no gitdir: file, so the Git top level is the destination), the single origin is exactly the built URL
// without credentials, and no hook is executable. Nothing in a failure message repeats text read from the clone.
func verifyClone(dest string, rem Remote) *Error {
	fi, err := os.Lstat(dest)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fail("UPSTREAM_FAILURE", "verify_dest", "the destination is not a real directory after the clone")
	}
	if owner, ok := ownerFn(fi); !ok || owner != uint32(os.Geteuid()) {
		return fail("UPSTREAM_FAILURE", "verify_dest", "the destination is not owned by the service user after the clone")
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return fail("UPSTREAM_FAILURE", "verify_dest", "the destination cannot be opened after the clone")
	}
	defer root.Close()
	gi, err := root.Lstat(".git")
	if err != nil || gi.Mode()&os.ModeSymlink != 0 || !gi.IsDir() {
		return fail("UPSTREAM_FAILURE", "verify_git_dir", ".git is not a real directory in the destination (no symbolic link, no gitdir: file)")
	}
	if err := checkOrigin(root, rem.URL()); err != nil {
		return fail("UPSTREAM_FAILURE", "verify_origin", "the origin of the clone is not the built URL")
	}
	if err := checkHooks(root); err != nil {
		return fail("UPSTREAM_FAILURE", "verify_hook", "the clone has an executable or unexpected hook")
	}
	return nil
}

// checkOrigin reads .git/config (written by git itself, bounded) and requires exactly one url under [remote "origin"], equal to want.
func checkOrigin(root *os.Root, want string) error {
	ci, err := root.Lstat(".git/config")
	if err != nil || !ci.Mode().IsRegular() || ci.Size() > maxGitConfigBytes {
		return errors.New("config")
	}
	f, err := root.Open(".git/config")
	if err != nil {
		return errors.New("config")
	}
	defer f.Close()
	var urls []string
	inOrigin := false
	sc := bufio.NewScanner(io.LimitReader(f, maxGitConfigBytes+1))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "["):
			inOrigin = strings.EqualFold(strings.Join(strings.Fields(line), " "), `[remote "origin"]`)
		case inOrigin:
			if k, v, ok := strings.Cut(line, "="); ok && strings.EqualFold(strings.TrimSpace(k), "url") {
				urls = append(urls, strings.TrimSpace(v))
			}
		}
	}
	if sc.Err() != nil || len(urls) != 1 || urls[0] != want {
		return errors.New("origin")
	}
	return nil
}

// checkHooks refuses an executable file (or a symbolic link) in .git/hooks: clone copies no hooks, so any entry that can run is unexpected.
func checkHooks(root *os.Root) error {
	hi, err := root.Lstat(".git/hooks")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || hi.Mode()&os.ModeSymlink != 0 || !hi.IsDir() {
		return errors.New("hooks")
	}
	d, err := root.Open(".git/hooks")
	if err != nil {
		return errors.New("hooks")
	}
	defer d.Close()
	entries, err := d.ReadDir(-1)
	if err != nil {
		return errors.New("hooks")
	}
	for _, e := range entries {
		info, err := root.Lstat(".git/hooks/" + e.Name())
		if err != nil || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o111 != 0 {
			return errors.New("hooks")
		}
	}
	return nil
}

// diskUse sums the size of the files under dir with Lstat semantics (a symbolic link counts as itself, its target is never followed). A directory that does
// not exist yet is zero.
func diskUse(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		total += info.Size()
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	return total, err
}

// VerifyClone is verifyClone for a caller that copies a clone (the workspace seed, ADR-022 A1 WP2): the same checks of the destination, its .git, its single origin and its hooks.
func VerifyClone(dest string, rem Remote) *Error { return verifyClone(dest, rem) }

// DiskUse is the bytes under dir, measured without following links (the bound of a clone, and of a seed).
func DiskUse(dir string) (int64, error) { return diskUse(dir) }
