package main

// D85 item 2: `cirak worker add <w> --repo <owner/repo>` and `cirak worker remove <w>`. One command sets up one Claude worker of the
// ADR-035 profile: the clone under the lifecycle root, the worker's CLAUDE_CONFIG_DIR and GitHub credential directory (Q3, Q7 a), the
// D79 git identity, the config keys (harness.claude.worker_roots, and the recommended worker_egress when none is set), the two
// interactive logins, the worker checks of the doctor and the restart. Every step prints its result, and a rerun of a finished setup
// changes nothing.
//
// It never reads or prints a secret: the logins are printed as commands for the operator to run, and checked only by the exit codes of
// `claude auth status` and `gh auth status`; the credential directory is created and listed, never opened. `remove` is the inverse for
// the config only; the clone and the logins stay unless --delete-files is given and confirmed by typing the worker's name.

import (
	"bufio"
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
)

const workerUsage = `usage: cirak worker add <worker> --repo <owner/repo> [--lifecycle DIR] [--git-name NAME] [--git-email ADDR] [--gh-from WORKER] [--json] [--no-wait] [--no-restart] [--config PATH]
       cirak worker remove <worker> [--delete-files] [--no-restart] [--config PATH]

add     sets up one Claude worker (D85): clone, private directories, git identity, config, guided logins, worker checks, restart.
        A rerun of a finished setup changes nothing. The links of the missing logins are printed and the command waits for them (up to
        10 minutes by the clock; Ctrl-C stops the wait and a running git, finished steps are kept; --no-wait checks once and goes on).
        --json prints one JSON document on stdout (the steps go to stderr); no JSON on stdout means the command stopped earlier (before the
        login step): read the exit code and stderr. For scripts and agents: scripts add --no-wait, or the default wait holds the document back.
        --gh-from copies the GitHub login of an existing worker after its token can read the repository (GET only; write permissions are not checked),
        checked under that worker and again under the new one. The two workers then share ONE token: its
        expiry, revocation and repository scope are the source's (D79 says one token per worker and repository; this is a convenience).
remove  takes the worker out of harness.claude.worker_roots. The clone and the logins stay unless --delete-files is given and
        confirmed by typing the worker's name.
`

// workerDefaultEgress is the recommended worker_egress of ADR-035 3.4 item 7 (Q8), written only when no worker_egress is set.
var workerDefaultEgress = []string{"github.com", "api.github.com", "codeload.github.com", "proxy.golang.org", "sum.golang.org"}

// workerDefaultGitName is the D79 worker identity (a distinct git identity on the maintainer's account).
const workerDefaultGitName = "Cirak Worker"

var (
	githubOwnerPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,38})$`)
	githubRepoPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	gitEmailPattern    = regexp.MustCompile(`^[^\s<>"@]+@[^\s<>"@]+\.[^\s<>"@]+$`)
)

// workerConfigView is what the command needs of the effective configuration.
type workerConfigView struct {
	path string              // the config file; "" when the setup is environment only
	get  func(string) string // the effective value of an environment name
	// elsewhere names the worker keys a flag or the environment sets: editing the file would change nothing for them
	elsewhere []string
}

type workerDeps struct {
	sys    func(string) string // the process environment (XDG_STATE_HOME, PATH)
	home   func() (string, error)
	uid    int
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	now    func() time.Time
	random io.Reader
	load   func(configFlag string) (workerConfigView, error)
	// git runs git with the given closed environment (dir "" is the current directory) and returns its standard output.
	git func(ctx context.Context, dir string, env []string, args ...string) (string, error)
	// gitGet reads user.name or user.email of a gitconfig ("" is --global) without includes; "" when unset.
	gitGet func(file, key string) string
	// status runs one login check and returns only its exit code (-1 when it could not run).
	status func(ctx context.Context, env []string, argv ...string) int
	// check is the config check of what was written (the S1 check init runs).
	check func(rep *report, cfgPath string)
	// doctor runs the worker checks of the doctor and returns the number of refusals.
	doctor func(cfgPath string, w io.Writer) int
	// restart applies the config to the running Bridge. Everything it prints goes to the writers it is given (--json: the steps' stream, never the real stdout).
	restart func(cfgPath string, stdout, stderr io.Writer) error
	// ghPath is the absolute path of gh for the credential helper ("" writes the bare name, found on the worker's PATH).
	ghPath string
	// sleep waits dt for the login poll and reports false when the run was interrupted (Ctrl-C); nil waits for real.
	sleep func(ctx context.Context, dt time.Duration) bool
	// interrupt is cancelled by Ctrl-C or SIGTERM (nil: never).
	interrupt context.Context
}

type workerOptions struct {
	cmd, name, repo, lifecycle, gitName, gitEmail, config string
	noWait, noRestart, deleteFiles                        bool
	ghFrom                                                string // reuse the GitHub login of this existing worker (#1448)
	json                                                  bool   // the result as one JSON document on stdout, the steps on stderr (#1448)
}

func parseWorkerArgs(args []string, stderr io.Writer) (workerOptions, error) {
	var o workerOptions
	if len(args) < 2 || (args[0] != "add" && args[0] != "remove") {
		return o, errors.New("usage")
	}
	o.cmd, o.name = args[0], args[1]
	fs := flag.NewFlagSet("cirak worker "+o.cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.config, "config", "", "path of the config file")
	fs.BoolVar(&o.noRestart, "no-restart", false, "do not restart the Bridge")
	if o.cmd == "add" {
		fs.StringVar(&o.repo, "repo", "", "the GitHub repository owner/repo")
		fs.StringVar(&o.lifecycle, "lifecycle", "", "the lifecycle root the worker root is created under")
		fs.StringVar(&o.gitName, "git-name", workerDefaultGitName, "user.name of the worker")
		fs.StringVar(&o.gitEmail, "git-email", "", "user.email of the worker (default <owner>@users.noreply.github.com)")
		fs.StringVar(&o.ghFrom, "gh-from", "", "reuse the GitHub login of this existing worker, after checking that its token can read the repository")
		fs.BoolVar(&o.json, "json", false, "print the result (the links and the state of each login) as one JSON document on stdout; the steps go to stderr")
		fs.BoolVar(&o.noWait, "no-wait", false, "check the logins once instead of waiting for them")
	} else {
		fs.BoolVar(&o.deleteFiles, "delete-files", false, "also delete the clone, the CLAUDE_CONFIG_DIR and the credential directory (asks for confirmation)")
	}
	if err := fs.Parse(args[2:]); err != nil {
		return o, err
	}
	if fs.NArg() != 0 {
		return o, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	return o, nil
}

// workerStep prints one step and its result: ok, done, skipped, pending or FAILED.
type workerStep struct{ w io.Writer }

func (s workerStep) say(result, format string, a ...any) {
	fmt.Fprintf(s.w, "%-8s %s\n", result, fmt.Sprintf(format, a...))
}

func runWorker(args []string, d workerDeps) int {
	o, err := parseWorkerArgs(args, d.stderr)
	if err != nil {
		if err.Error() != "usage" {
			fmt.Fprintln(d.stderr, "worker:", err)
		}
		fmt.Fprint(d.stderr, workerUsage)
		return 2
	}
	if !claudecode.ValidWorkerName(o.name) {
		fmt.Fprintf(d.stderr, "worker: the worker name %q must be 1 to 8 characters [a-z0-9] (ADR-035)\n", o.name)
		return 2
	}
	if o.cmd == "add" {
		return runWorkerAdd(o, d)
	}
	return runWorkerRemove(o, d)
}

// workerPaths are the derived paths of one worker; every one is a function of the lifecycle root, the state directory and the name.
type workerPaths struct {
	lifecycle, root, ghBase, gh, gitconfig, cfgBase, cfg string
}

func newWorkerPaths(lifecycleRoot, state, w string) workerPaths {
	gh := filepath.Join(lifecycleRoot, claudecode.WorkerGHDir)
	base := filepath.Join(state, "claude-worker")
	return workerPaths{lifecycle: lifecycleRoot, root: filepath.Join(lifecycleRoot, w), ghBase: gh, gh: filepath.Join(gh, w),
		gitconfig: filepath.Join(gh, w, "gitconfig"), cfgBase: base, cfg: filepath.Join(base, w)}
}

// workerChildEnv is the closed environment of git, gh and claude for one worker: never the caller's whole environment.
func workerChildEnv(d workerDeps, home string, p workerPaths) []string {
	path := d.sys("PATH")
	if path == "" {
		path = claudecode.DefaultChildPath
	}
	return []string{"HOME=" + home, "PATH=" + path, "LANG=C", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1",
		"GH_CONFIG_DIR=" + p.gh, "GIT_CONFIG_GLOBAL=" + p.gitconfig, "CLAUDE_CONFIG_DIR=" + p.cfg}
}

func runWorkerAdd(o workerOptions, d workerDeps) int {
	jsonOut := io.Writer(nil)
	if o.json { // the steps go to stderr, stdout is the one JSON document
		jsonOut, d.stdout = d.stdout, d.stderr
	}
	st := workerStep{d.stdout}
	fail := func(format string, a ...any) int {
		st.say("FAILED", format, a...)
		fmt.Fprintf(d.stdout, "nothing after this step was done; fix it and run the same command again (finished steps are kept and skipped)\n")
		return 1
	}
	// 1. validate the name, the repository and the configuration
	owner, repo, ok := strings.Cut(o.repo, "/")
	if !ok || !githubOwnerPattern.MatchString(owner) || !githubRepoPattern.MatchString(repo) || repo == "." || repo == ".." || strings.Contains(repo, "/") {
		fmt.Fprintf(d.stderr, "worker: --repo must be a GitHub repository owner/repo (got %q)\n", o.repo)
		return 2
	}
	if repo == "" || strings.EqualFold(repo, ".git") {
		fmt.Fprintf(d.stderr, "worker: --repo must be a GitHub repository owner/repo (got %q)\n", o.repo)
		return 2
	}
	repo = strings.TrimSuffix(repo, ".git") // not empty: the check above refused a repository that is only ".git"
	email := o.gitEmail
	if email == "" {
		email = owner + "@users.noreply.github.com"
	}
	if !gitEmailPattern.MatchString(email) || strings.TrimSpace(o.gitName) == "" || strings.ContainsAny(o.gitName, "\n\"\\") {
		fmt.Fprintln(d.stderr, "worker: --git-name must be a plain name and --git-email an address")
		return 2
	}
	if o.ghFrom != "" {
		if err := validGHFrom(o.ghFrom, o.name); err != nil {
			fmt.Fprintln(d.stderr, "worker:", err)
			return 2
		}
	}
	home, err := d.home()
	if err != nil {
		return fail("the home directory is unknown: %v", err)
	}
	cv, err := d.load(o.config)
	if err != nil {
		return fail("the configuration does not load: %v", err)
	}
	switch {
	case cv.path == "":
		return fail("there is no config file: the worker keys live in harness.claude.worker_roots of the config (run cirak init first)")
	case cv.get("CIRAK_CLAUDE_MODE") != claudeModeSingleUser:
		return fail("harness.claude.mode is not single_user: the Claude worker profile exists only in single_user mode (ADR-035)")
	case len(cv.elsewhere) > 0:
		return fail("%s comes from a flag or the environment, which wins over the config file: editing the file would change nothing; change it where it is set", strings.Join(cv.elsewhere, " and "))
	}
	if d.uid == 0 {
		return fail("harness.claude.worker_roots is not offered to root")
	}
	lc, err := workerLifecycleRoot(o.lifecycle, cv.get, d.uid)
	if err != nil {
		return fail("%v", err)
	}
	p := newWorkerPaths(lc, claudeStateBase(d.sys, home), o.name)
	if !claudecode.ValidWorkerPath(p.root) {
		return fail("the worker root %s is outside the worker path character set [A-Za-z0-9._/-]", p.root)
	}
	url := "https://github.com/" + owner + "/" + repo + ".git"
	st.say("ok", "worker %s: root %s, repository %s/%s, config %s", o.name, p.root, owner, repo, cv.path)
	parent := d.interrupt
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	env := workerChildEnv(d, home, p)

	// 1b. the root: absent, empty, or a clone of this repository; anything else is refused before any write
	cloned, err := workerRootState(ctx, d, env, p.root, url)
	if err != nil {
		return fail("%v", err)
	}

	// 3. the private directories and the git identity (before the clone: a private repository needs the credential helper). The
	// Cirak state directory itself is only made when it is missing; its mode is the Bridge's business, not this command's.
	if err := os.MkdirAll(filepath.Dir(p.cfgBase), 0o700); err != nil {
		return fail("cannot create %s: %v", filepath.Dir(p.cfgBase), unwrapErr(err))
	}
	for _, dir := range []string{p.cfgBase, p.cfg, p.ghBase, p.gh} {
		made, err := ensureWorkerDir(dir, d.uid)
		if err != nil {
			return fail("%v", err)
		}
		st.say(map[bool]string{true: "done", false: "ok"}[made], "%s is a 0700 directory of uid %d%s", dir, d.uid, map[bool]string{true: " (created)", false: ""}[made])
	}
	if err := ensureWorkerIdentity(ctx, d, st, env, p, o.gitName, email); err != nil {
		return fail("%v", err)
	}

	// 2. the clone: anonymous over https first (public repositories); a private one is retried after the gh login
	cloneLater := false
	if cloned {
		st.say("ok", "%s is already a clone of %s", p.root, url)
	} else if _, err := d.git(ctx, "", env, "clone", "--quiet", "--", url, p.root); err != nil {
		st.say("pending", "the clone of %s did not succeed without a login (%v); it is retried after the gh login (a private repository)", url, err)
		cloneLater = true
	} else {
		st.say("done", "cloned %s into %s", url, p.root)
	}

	// 5. the guided logins
	if code := workerLogins(ctx, o, d, st, env, p, cv.get("CIRAK_CLAUDE_COMMAND"), owner+"/"+repo, jsonOut); code != 0 {
		return code
	}
	if cloneLater {
		if _, err := d.git(ctx, "", env, "clone", "--quiet", "--", url, p.root); err != nil {
			return fail("the clone of %s failed after the gh login: %v (check that the token of %s can read the repository)", url, err, p.gh)
		}
		st.say("done", "cloned %s into %s", url, p.root)
	}

	// 4. the config keys
	code, changed := workerWriteConfig(d, st, cv.path, func(data []byte) ([]byte, []string, error) { return addWorkerRoot(data, p.root) })
	if code != 0 {
		return code
	}

	// 6. the worker checks of the doctor, then the restart
	fmt.Fprintln(d.stdout, "worker checks of the doctor:")
	if n := d.doctor(cv.path, d.stdout); n > 0 {
		written := ""
		if changed {
			written = "; the config is already written: after the fix run cirak restart (or this command again, then cirak restart)"
		}
		return fail("the doctor refused %d worker check(s): the Bridge was not restarted%s", n, written)
	}
	st.say("ok", "the worker checks refused nothing")
	workerRestart(o, d, st, cv.path, changed)
	fmt.Fprintf(d.stdout, "next: approve the worker's extensions after its first refused start: cirak claude extensions show %s, then cirak claude extensions approve %s (D81)\n", o.name, o.name)
	return 0
}

// workerLifecycleRoot is --lifecycle, or the parent of the worker roots already set, or the only lifecycle root; it must be a
// lifecycle root, and the parent of every worker root already set.
func workerLifecycleRoot(flagValue string, get func(string) string, uid int) (string, error) {
	cfg, err := lifecycle.FromEnv(get, uid)
	if err != nil {
		return "", fmt.Errorf("lifecycle.config_file does not load: %v", err)
	}
	if !cfg.Enabled() {
		return "", errors.New("a worker root needs lifecycle.config_file with a lifecycle root (ADR-035): none is configured")
	}
	parent := ""
	for _, r := range splitList(get("CIRAK_CLAUDE_WORKER_ROOTS"), string(os.PathListSeparator)) {
		parent = filepath.Dir(r)
	}
	lc := filepath.Clean(flagValue)
	switch {
	case flagValue != "" && !filepath.IsAbs(flagValue):
		return "", fmt.Errorf("--lifecycle %s must be an absolute path", flagValue)
	case flagValue != "" && parent != "" && lc != parent:
		return "", fmt.Errorf("--lifecycle %s is not the parent of the worker roots already set (%s): all worker roots are children of one lifecycle root", lc, parent)
	case flagValue == "" && parent != "":
		lc = parent
	case flagValue == "" && len(cfg.Roots) == 1:
		lc = cfg.Roots[0].Path
	case flagValue == "":
		return "", errors.New("there is more than one lifecycle root: name the one for the worker with --lifecycle")
	}
	for _, r := range cfg.Roots {
		if r.Path == lc {
			return lc, nil
		}
	}
	return "", fmt.Errorf("%s is not a lifecycle root of lifecycle.config_file", lc)
}

// workerRootState says whether the root is already a clone of url (true), absent or an empty directory (false), or refuses it.
func workerRootState(ctx context.Context, d workerDeps, env []string, root, url string) (bool, error) {
	fi, err := os.Lstat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s cannot be inspected: %v", root, err)
	}
	if !fi.IsDir() || fi.Mode()&fs.ModeSymlink != 0 {
		return false, fmt.Errorf("%s exists and is not a directory: refusing to use it as the worker root", root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return false, fmt.Errorf("%s cannot be listed: %v", root, err)
	}
	if len(entries) == 0 {
		return false, nil
	}
	// git finds a repository UPWARDS: a plain directory inside another clone would answer with that clone's origin. The root counts as a clone only when it holds its own .git
	// (a directory, or the file of a linked worktree).
	// Lstat: a link is neither a directory nor a regular file, so a .git link is refused too
	if gi, e := os.Lstat(filepath.Join(root, ".git")); e != nil || !(gi.IsDir() || gi.Mode().IsRegular()) {
		return false, fmt.Errorf("%s exists with other content (not a clone of %s): refusing to touch it; choose another worker name or move it away", root, url)
	}
	origin, err := d.git(ctx, root, env, "config", "--local", "--no-includes", "--get", "remote.origin.url")
	if err == nil && sameGitHubRepo(strings.TrimSpace(origin), url) {
		return true, nil
	}
	return false, fmt.Errorf("%s exists with other content (not a clone of %s): refusing to touch it; choose another worker name or move it away", root, url)
}

// sameGitHubRepo compares two GitHub remote URLs by owner and repository (https or ssh spelling, with or without .git, any case).
func sameGitHubRepo(a, b string) bool {
	norm := func(u string) string {
		u = strings.ToLower(strings.TrimSpace(u))
		for _, p := range []string{"https://github.com/", "git@github.com:", "ssh://git@github.com/"} {
			if strings.HasPrefix(u, p) {
				return strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(u, p), "/"), ".git")
			}
		}
		return ""
	}
	n := norm(a)
	return n != "" && n == norm(b)
}

// ensureWorkerDir makes dir with mode 0700, or accepts an existing real directory of uid with mode 0700. It never changes a
// directory it did not make: anything else is refused with the remedy.
func ensureWorkerDir(dir string, uid int) (bool, error) {
	if err := os.Mkdir(dir, 0o700); err == nil {
		if err := os.Chmod(dir, 0o700); err != nil { // the umask cannot widen 0700, but it can narrow it
			return true, fmt.Errorf("cannot set mode 0700 on %s: %v", dir, err)
		}
		return true, nil
	} else if !errors.Is(err, fs.ErrExist) {
		return false, fmt.Errorf("cannot create %s: %v", dir, unwrapErr(err))
	}
	fi, err := os.Lstat(dir)
	switch {
	case err != nil:
		return false, fmt.Errorf("%s cannot be inspected: %v", dir, err)
	case fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir():
		return false, fmt.Errorf("%s exists and is not a real directory: refusing to use it (remove it, then run this again)", dir)
	}
	if o, ok := ownerUID(fi); !ok || int(o) != uid {
		return false, fmt.Errorf("%s is not owned by uid %d: refusing to use it", dir, uid)
	}
	if fi.Mode().Perm() != 0o700 {
		return false, fmt.Errorf("%s is mode %04o, not 0700: chmod 0700 %s, then run this again", dir, fi.Mode().Perm(), dir)
	}
	return false, nil
}

// workerGitconfig is the worker's GIT_CONFIG_GLOBAL (ADR-035 Q3): the D79 identity and a credential helper that runs gh with the
// worker's GH_CONFIG_DIR (the closed environment of the worker carries it). No token is ever written here.
func workerGitconfig(name, email, gh string) []byte {
	if gh == "" || !filepath.IsAbs(gh) || strings.ContainsAny(gh, " \t\n\"\\") {
		gh = "gh"
	}
	return []byte(fmt.Sprintf("[user]\n\tname = %s\n\temail = %s\n[credential \"https://github.com\"]\n\thelper =\n\thelper = !%s auth git-credential\n", name, email, gh))
}

// ensureWorkerIdentity writes the worker's gitconfig when it is absent, and otherwise sets only a missing user.name or user.email; an
// identity that equals the service user's own global git identity is refused (ADR-035 Q6 a: a worker never authors as the maintainer).
func ensureWorkerIdentity(ctx context.Context, d workerDeps, st workerStep, env []string, p workerPaths, name, email string) error {
	globalName, globalEmail := d.gitGet("", "user.name"), d.gitGet("", "user.email")
	same := func(n, e string) bool {
		return (globalName != "" && strings.EqualFold(n, globalName)) || (globalEmail != "" && strings.EqualFold(e, globalEmail))
	}
	fi, err := os.Lstat(p.gitconfig)
	if errors.Is(err, fs.ErrNotExist) {
		if same(name, email) {
			return fmt.Errorf("the worker identity %q <%s> equals the service user's own git identity: a worker never authors as the maintainer (ADR-035 Q6 a); pass --git-name and --git-email", name, email)
		}
		if err := createExclusive(p.gitconfig, workerGitconfig(name, email, d.ghPath), 0o600); err != nil {
			return fmt.Errorf("cannot write %s: %v", p.gitconfig, err)
		}
		st.say("done", "wrote %s (0600): user %q <%s>, credential helper gh with GH_CONFIG_DIR=%s (D79)", p.gitconfig, name, email, p.gh)
		return nil
	}
	if err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s exists and is not a regular file: refusing to use it", p.gitconfig)
	}
	curName, curEmail := d.gitGet(p.gitconfig, "user.name"), d.gitGet(p.gitconfig, "user.email")
	for _, kv := range [][3]string{{"user.name", curName, name}, {"user.email", curEmail, email}} {
		if kv[1] != "" {
			continue
		}
		if _, err := d.git(ctx, "", env, "config", "--file", p.gitconfig, kv[0], kv[2]); err != nil {
			return fmt.Errorf("cannot set %s in %s: %v", kv[0], p.gitconfig, err)
		}
		st.say("done", "set %s of %s", kv[0], p.gitconfig)
		if kv[0] == "user.name" {
			curName = name
		} else {
			curEmail = email
		}
	}
	if same(curName, curEmail) {
		return fmt.Errorf("the identity in %s equals the service user's own git identity: a worker never authors as the maintainer (ADR-035 Q6 a); change it with git config --file %s", p.gitconfig, p.gitconfig)
	}
	st.say("ok", "%s holds the worker identity %q <%s> (kept as it is)", p.gitconfig, curName, curEmail)
	return nil
}

// workerWriteConfig applies edit to the config file through the backup-and-atomic-replace, runs the config check on the result and
// restores the old file when the check refuses. An edit that changes nothing writes nothing.
func workerWriteConfig(d workerDeps, st workerStep, path string, edit func([]byte) ([]byte, []string, error)) (int, bool) {
	old, err := readNoFollow(path)
	if err != nil {
		st.say("FAILED", "cannot read the config %s: %v", path, unwrapErr(err))
		return 1, false
	}
	out, notes, err := edit(old)
	if err != nil {
		st.say("FAILED", "%v: the config was not changed", err)
		return 1, false
	}
	if out == nil {
		st.say("ok", "the config %s already holds the change; not written", path)
		return 0, false
	}
	backup, err := backupAndReplace(path, out, 0o600, stamp(d.now()), d.random)
	if err != nil {
		st.say("FAILED", "cannot rewrite the config: %v", err)
		return 1, false
	}
	rep := &report{out: d.stdout}
	fmt.Fprintln(d.stdout, "config check of what was written:")
	d.check(rep, path)
	if rep.code() >= 2 {
		if err := atomicReplace(path, old, 0o600, d.random); err != nil {
			st.say("FAILED", "the new config does not check clean and the old one could not be restored (%v): restore %s by hand", err, backup)
			return 1, false
		}
		st.say("FAILED", "the new config does not check clean; the old config was restored (the backup stays at %s)", backup)
		return 1, false
	}
	for _, n := range notes {
		st.say("done", "%s", n)
	}
	st.say("done", "wrote %s (mode 0600); backup: %s", path, backup)
	return 0, true
}

// workerRestart reports whether the Bridge may still be running with the old config: false only when a restart was needed and failed.
func workerRestart(o workerOptions, d workerDeps, st workerStep, cfgPath string, changed bool) bool {
	switch {
	case o.noRestart:
		st.say("skipped", "restart (--no-restart): run cirak restart to apply the config")
	case !changed:
		st.say("skipped", "restart: the config did not change (if an earlier run stopped before its restart, run cirak restart)")
	default:
		if err := d.restart(cfgPath, d.stdout, d.stderr); err != nil {
			st.say("FAILED", "restart: %v (the config is written; run cirak restart)", err)
			return false
		}
		st.say("done", "restarted the Bridge")
	}
	return true
}

// decodeConfigObject reads a config document as a JSON object, numbers kept as written.
func decodeConfigObject(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, errors.New("the config is not a JSON object")
	}
	return m, nil
}

func encodeConfigObject(m map[string]any) ([]byte, error) {
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	out = append(out, '\n')
	if _, err := config.Parse(out); err != nil {
		return nil, fmt.Errorf("the rewritten config would not pass the strict parser (%v)", err)
	}
	return out, nil
}

// stringList reads a list key of the file: absent is nil, anything but an array of strings is an error.
func stringList(v any, key string) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s in the config is not a list", key)
	}
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		s, ok := e.(string)
		if !ok {
			return nil, fmt.Errorf("%s in the config holds a value that is not a string", key)
		}
		out = append(out, s)
	}
	return out, nil
}

func anyList(l []string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}

// addWorkerRoot adds root to harness.claude.worker_roots and, when no worker_egress is set, writes the recommended one; every other
// key is kept. nil output means the document already holds the root.
func addWorkerRoot(data []byte, root string) ([]byte, []string, error) {
	m, err := decodeConfigObject(data)
	if err != nil {
		return nil, nil, err
	}
	h, _ := m["harness"].(map[string]any)
	c, _ := h["claude"].(map[string]any)
	if c == nil {
		return nil, nil, errors.New("the config has no harness.claude section")
	}
	roots, err := stringList(c["worker_roots"], "harness.claude.worker_roots")
	if err != nil {
		return nil, nil, err
	}
	for _, r := range roots {
		if filepath.Clean(r) == root {
			return nil, nil, nil
		}
	}
	notes := []string{"added " + root + " to harness.claude.worker_roots"}
	c["worker_roots"] = anyList(append(roots, root))
	if _, set := c["worker_egress"]; !set {
		c["worker_egress"] = anyList(workerDefaultEgress)
		notes = append(notes, "set harness.claude.worker_egress to the recommended "+strings.Join(workerDefaultEgress, ",")+" (ADR-035 Q8)")
	} else {
		notes = append(notes, "kept harness.claude.worker_egress as it is")
	}
	out, err := encodeConfigObject(m)
	return out, notes, err
}

// workerFileKeys are the file paths of the worker keys (used only together with worker_roots). The three limits of a run that works are not among them (RUN-LIMITS): they also
// govern a workspace's container runs, so removing the last worker keeps them (deleting one would lower a limit the person set).
func workerFileKeys() []string {
	var out []string
	for _, env := range claudeWorkerKeys {
		if claudeWorkLimitKey(env) {
			continue
		}
		for _, k := range config.Keys {
			if k.Env == env {
				out = append(out, k.Path)
			}
		}
	}
	return out
}

// removeWorkerRoot takes every worker root named w out of harness.claude.worker_roots. When none is left, the other worker keys go
// with it: they are refused without worker_roots. nil output means w is not a worker root of the document.
func removeWorkerRoot(data []byte, w string) ([]byte, []string, error) {
	m, err := decodeConfigObject(data)
	if err != nil {
		return nil, nil, err
	}
	h, _ := m["harness"].(map[string]any)
	c, _ := h["claude"].(map[string]any)
	if c == nil {
		return nil, nil, nil
	}
	roots, err := stringList(c["worker_roots"], "harness.claude.worker_roots")
	if err != nil {
		return nil, nil, err
	}
	var keep []string
	var notes []string
	for _, r := range roots {
		if filepath.Base(filepath.Clean(r)) == w {
			notes = append(notes, "removed "+r+" from harness.claude.worker_roots")
			continue
		}
		keep = append(keep, r)
	}
	if len(notes) == 0 {
		return nil, nil, nil
	}
	if len(keep) > 0 {
		c["worker_roots"] = anyList(keep)
	} else {
		for _, path := range workerFileKeys() {
			parts := strings.Split(path, ".")
			parent := m
			for _, p := range parts[:len(parts)-1] {
				parent, _ = parent[p].(map[string]any)
				if parent == nil {
					break
				}
			}
			if parent == nil {
				continue
			}
			if _, set := parent[parts[len(parts)-1]]; set {
				delete(parent, parts[len(parts)-1])
				if path != "harness.claude.worker_roots" {
					notes = append(notes, "removed "+path+" (used only together with worker_roots, and no worker root is left)")
				}
			}
		}
	}
	out, err := encodeConfigObject(m)
	return out, notes, err
}

func runWorkerRemove(o workerOptions, d workerDeps) int {
	st := workerStep{d.stdout}
	cv, err := d.load(o.config)
	switch {
	case err != nil:
		st.say("FAILED", "the configuration does not load: %v", err)
		return 1
	case cv.path == "":
		st.say("FAILED", "there is no config file: nothing to remove")
		return 1
	case len(cv.elsewhere) > 0:
		st.say("FAILED", "%s comes from a flag or the environment, which wins over the config file: editing the file would change nothing; change it where it is set", strings.Join(cv.elsewhere, " and "))
		return 1
	}
	var root string
	for _, r := range splitList(cv.get("CIRAK_CLAUDE_WORKER_ROOTS"), string(os.PathListSeparator)) {
		if filepath.Base(r) == o.name {
			root = r
		}
	}
	code, changed := workerWriteConfig(d, st, cv.path, func(data []byte) ([]byte, []string, error) { return removeWorkerRoot(data, o.name) })
	if code != 0 {
		return code
	}
	if !changed {
		st.say("ok", "worker %s is not in harness.claude.worker_roots", o.name)
	}
	restarted := workerRestart(o, d, st, cv.path, changed)
	if !o.deleteFiles {
		if root != "" {
			fmt.Fprintf(d.stdout, "kept the clone %s and the worker's logins; --delete-files removes them after a typed confirmation\n", root)
		}
		return 0
	}
	if !restarted {
		// the Bridge may still hold the old config and run in the clone: nothing is deleted under it (--no-restart is an explicit choice and stays allowed)
		st.say("FAILED", "--delete-files: the restart did not succeed, so the clone and the logins of %s are not deleted; run cirak restart, then run the same command again", o.name)
		return 1
	}
	if root == "" {
		st.say("skipped", "--delete-files: the worker root of %s is unknown (it was not in harness.claude.worker_roots), so no file is deleted", o.name)
		return 0
	}
	home, err := d.home()
	if err != nil {
		st.say("FAILED", "the home directory is unknown: %v", err)
		return 1
	}
	p := newWorkerPaths(filepath.Dir(root), claudeStateBase(d.sys, home), o.name)
	fmt.Fprintf(d.stdout, "--delete-files deletes, with everything in them:\n  %s (the clone)\n  %s (the Claude login)\n  %s (the GitHub login and git identity)\nType the worker name %s to delete them: ", p.root, p.cfg, p.gh, o.name)
	line, err := bufio.NewReader(d.stdin).ReadString('\n')
	fmt.Fprintln(d.stdout)
	if (err != nil && !errors.Is(err, io.EOF)) || strings.TrimSpace(line) != o.name {
		st.say("skipped", "--delete-files: not confirmed; nothing was deleted")
		return 1
	}
	failed := false
	for _, dir := range []string{p.root, p.cfg, p.gh} {
		fi, err := os.Lstat(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			st.say("ok", "%s does not exist", dir)
			continue
		case err != nil || !fi.IsDir() || fi.Mode()&fs.ModeSymlink != 0:
			st.say("FAILED", "%s is not a real directory: not deleted", dir)
			failed = true
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			st.say("FAILED", "cannot delete %s: %v", dir, err)
			failed = true
			continue
		}
		st.say("done", "deleted %s", dir)
	}
	if failed {
		return 1
	}
	return 0
}

// --- production wiring ---

func productionWorker(args []string, getenv func(string) string) int {
	ictx, istop := workerSignalContext(args)
	defer istop()
	return runWorker(args, prodWorkerDeps(getenv, ictx))
}

// prodWorkerDeps is the production wiring of the worker command, for the CLI and for the console's add-worker socket (D91). interrupt ends a run (Ctrl-C for the CLI).
func prodWorkerDeps(getenv func(string) string, interrupt context.Context) workerDeps {
	home := processHome
	uid := os.Geteuid()
	d := workerDeps{interrupt: interrupt, sys: os.Getenv, home: home, uid: uid, stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr, now: time.Now, random: cryptorand.Reader,
		git: prodWorkerGit, status: prodWorkerStatus}
	d.load = func(flagPath string) (workerConfigView, error) {
		l, err := loadEffective(serveFlags{config: flagPath}, getenv, uint32(uid), home)
		if err != nil {
			return workerConfigView{}, err
		}
		v := workerConfigView{path: l.path, get: l.res.Get}
		for _, k := range []string{"harness.claude.worker_roots", "harness.claude.worker_egress"} {
			if src := l.res.Source[k]; src == config.FromFlag || src == config.FromEnv {
				v.elsewhere = append(v.elsewhere, k)
			}
		}
		return v, nil
	}
	h, _ := home()
	d.gitGet = prodGitConfigGet(h)
	if gh, err := exec.LookPath("gh"); err == nil {
		d.ghPath = gh
	}
	d.check = func(rep *report, cfgPath string) {
		generatedConfigCheck(rep, serveFlags{config: cfgPath}, getenv, nil, uid, false)
	}
	d.doctor = func(cfgPath string, w io.Writer) int {
		rep := &report{out: w}
		prodWorkerDoctor(rep, getenv, cfgPath, uid, h)
		return rep.refused
	}
	d.restart = func(cfgPath string, stdout, stderr io.Writer) error {
		sd := productionServiceDeps(getenv)
		sd.stdout, sd.stderr, sd.runner = stdout, stderr, execServiceRunner{stdout: stdout, stderr: stderr}
		if code := runService("restart", []string{"--config", cfgPath}, sd); code != 0 {
			return fmt.Errorf("cirak restart exited %d", code)
		}
		return nil
	}
	return d
}

// prodWorkerDoctor is the worker part of `cirak doctor`: the worker profile resolved as the start resolves it, the managed settings
// and the host prerequisites of every worker.
func prodWorkerDoctor(rep *report, getenv func(string) string, cfgPath string, uid int, home string) {
	l, err := loadEffective(serveFlags{config: cfgPath}, getenv, uint32(uid), processHome)
	if err != nil {
		rep.refuse("worker profile: the configuration does not load: %v", err)
		return
	}
	env := l.res.Get
	roots, _ := checkACL(&report{out: io.Discard}, env, uid, nil)
	wc, err := claudeWorkerConfig(env, os.Getenv, home, claudeEffectiveUID(uid), roots, claudeDenyList(env, os.Getenv, home, l.path))
	switch {
	case err != nil:
		rep.refuse("worker profile: %v", err)
		return
	case wc == nil:
		rep.refuse("worker profile: harness.claude.worker_roots is not set")
		return
	}
	rep.ok("worker profile: harness.claude.worker_roots resolves as the start resolves it (%d worker root(s))", len(wc.Roots))
	checkClaudeManagedSettings(rep, prodManagedSettingsFS(), true)
	path := claudecode.DefaultChildPath
	if extra := splitList(env("CIRAK_CLAUDE_PATH"), string(os.PathListSeparator)); len(extra) > 0 {
		path += ":" + strings.Join(extra, ":")
	}
	checkWorkerPrerequisites(rep, wc, path, claudeEffectiveUID(uid), workerPrereq{lstat: os.Lstat, readlink: os.Readlink, readDir: prodReadDir, gitGet: prodGitConfigGet(home)}, true)
}

// workerOutputLimit bounds what is kept of a child's output.
const workerOutputLimit = 64 << 10

type limitedBuffer struct {
	bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := workerOutputLimit - b.Len(); room > 0 {
		if len(p) > room {
			b.Buffer.Write(p[:room])
		} else {
			b.Buffer.Write(p)
		}
	}
	return len(p), nil
}

func prodWorkerGit(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return "", errors.New("git is not on PATH")
	}
	cmd := exec.CommandContext(ctx, git, args...)
	cmd.Dir, cmd.Env, cmd.Stdin = dir, env, nil
	var out, errOut limitedBuffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	// a cancelled run gets SIGINT first, so git can remove a half-made clone; WaitDelay is the kill that follows
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		last := strings.TrimSpace(errOut.String())
		if i := strings.LastIndexByte(last, '\n'); i >= 0 {
			last = last[i+1:]
		}
		if last != "" {
			return "", fmt.Errorf("git %s: %s", args[0], last)
		}
		return "", fmt.Errorf("git %s: %v", args[0], err)
	}
	return out.String(), nil
}

// prodWorkerStatus runs a status command with its output discarded: only the exit code is used.
func prodWorkerStatus(ctx context.Context, env []string, argv ...string) int {
	bin, err := exec.LookPath(argv[0])
	if err != nil {
		return -1
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, argv[1:]...)
	cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = env, nil, io.Discard, io.Discard
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		return -1
	}
	return 0
}

// workerSignalContext is the Ctrl-C and SIGTERM context of `cirak worker add` and of nothing else: `remove` keeps the default signal behaviour (its confirmation read
// cannot be interrupted by a context, so a swallowed signal would leave it stuck). Once the first signal arrived the handler is removed, so a second Ctrl-C kills.
func workerSignalContext(args []string) (context.Context, func()) {
	if len(args) == 0 || args[0] != "add" {
		return nil, func() {}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() { <-ctx.Done(); stop() }()
	return ctx, stop
}
