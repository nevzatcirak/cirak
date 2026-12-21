package main

// WORKER-ADD-LINKS (#1448): what `cirak worker add` hands to the person at the keyboard (the links to open), the bounded poll that replaces "Press Enter", the
// reuse of an existing worker's GitHub login (--gh-from) and the JSON result (--json). No secret is read, printed or logged here: the token is typed on GitHub's
// page and saved by the person's own `gh auth login`, or the existing worker's hosts.yml is copied as a file after a repository check.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

const (
	// ghTokenPage is GitHub's fine-grained token page. The query parameters below are the ones GitHub documents (docs.github.com, "Managing your personal access
	// tokens", "Pre-filling fine-grained personal access token details using URL parameters"): name (at most 40 characters), description (at most 1024), target_name,
	// expires_in (1 to 366 or none) and a permission name with read, write or admin. The repository CANNOT be prefilled, so the output says which one to select.
	ghTokenPage = "https://github.com/settings/personal-access-tokens/new"
	// workerPollEvery and workerPollFor bound the wait for the logins that replaces "Press Enter".
	workerPollEvery = 3 * time.Second
	workerPollFor   = 10 * time.Minute
	// maxHostsYML bounds the gh login file that --gh-from copies.
	maxHostsYML = 64 << 10
)

// ghTokenPermissions are the D79 permissions of a worker token, as the documented parameter names with their level.
var ghTokenPermissions = []string{"contents:write", "pull_requests:write", "metadata:read"}

// githubTokenURL is the token page with the documented prefill parameters of a worker's token (D79: Contents RW, Pull requests RW, Metadata R; 30 days).
func githubTokenURL(worker, owner, repo string) string {
	q := url.Values{}
	q.Set("name", "cirak-worker-"+worker)
	q.Set("description", "Cirak worker "+worker+" for "+owner+"/"+repo+": Contents RW, Pull requests RW, Metadata R")
	q.Set("target_name", owner)
	q.Set("expires_in", "30")
	for _, p := range ghTokenPermissions {
		k, v, _ := strings.Cut(p, ":")
		q.Set(k, v)
	}
	return ghTokenPage + "?" + q.Encode()
}

// workerLoginResult is the --json document: the two links and the state of each login.
type workerLoginResult struct {
	Worker   string `json:"worker"`
	Repo     string `json:"repo"`
	Complete bool   `json:"complete"`
	Claude   struct {
		OK      bool   `json:"ok"`
		Command string `json:"command"`
	} `json:"claude"`
	GitHub struct {
		OK          bool     `json:"ok"`
		URL         string   `json:"url"`
		Permissions []string `json:"permissions"`
		Repository  string   `json:"repository"`
		ReusedFrom  string   `json:"reused_from,omitempty"`
	} `json:"github"`
}

// realSleep waits dt and reports false when ctx ended first.
func realSleep(ctx context.Context, dt time.Duration) bool {
	t := time.NewTimer(dt)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// workerLogins shows the links of the missing logins, optionally reuses a GitHub login (--gh-from), and polls (bounded) until both logins pass. Logins that already pass
// are not asked for again. The login state is checked by exit code only. jsonOut gets the --json document when asked for (the steps then go to stderr).
func workerLogins(ctx context.Context, o workerOptions, d workerDeps, st workerStep, env []string, p workerPaths, claudeCmd, repo string, jsonOut io.Writer) int {
	if claudeCmd == "" {
		claudeCmd = "claude"
	}
	owner, _, _ := strings.Cut(repo, "/")
	claudeLine := "CLAUDE_CONFIG_DIR=" + shq(p.cfg) + " " + shq(claudeCmd) + " auth login"
	checkClaude := func(c context.Context) bool { return d.status(c, env, claudeCmd, "auth", "status") == 0 }
	checkGH := func(c context.Context) bool {
		return d.status(c, env, "gh", "auth", "status", "--hostname", "github.com") == 0
	}
	check := func() (bool, bool) { return checkClaude(ctx), checkGH(ctx) }
	var res workerLoginResult
	res.Worker, res.Repo = o.name, repo
	res.Claude.Command = claudeLine
	res.GitHub.URL, res.GitHub.Permissions, res.GitHub.Repository = githubTokenURL(o.name, owner, strings.TrimPrefix(repo, owner+"/")), ghTokenPermissions, repo
	emit := func(cOK, gOK bool) {
		if jsonOut == nil {
			return
		}
		res.Claude.OK, res.GitHub.OK, res.Complete = cOK, gOK, cOK && gOK
		enc := json.NewEncoder(jsonOut)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
	}
	cOK, gOK := check()
	if !gOK && o.ghFrom != "" {
		if err := reuseGitHubLogin(ctx, d, st, env, p, o.ghFrom, repo); err != nil {
			st.say("FAILED", "--gh-from %s: %v", o.ghFrom, err)
			fmt.Fprintf(d.stdout, "nothing after this step was done; fix it, or log in as the links say, and run the same command again (finished steps are kept and skipped)\n")
			emit(cOK, gOK)
			return 1
		}
		res.GitHub.ReusedFrom = o.ghFrom
		cOK, gOK = check()
		if gOK {
			st.say("done", "worker %s reuses the GitHub login of worker %s (hosts.yml copied, mode 0600): its token can read %s (GET only; write permissions are not checked), under both workers' GH_CONFIG_DIR; both workers now share ONE token: expiry, revocation and repository scope are worker %s's", o.name, o.ghFrom, repo, o.ghFrom)
		}
	}
	if cOK && gOK {
		st.say("ok", "worker %s is logged in to Claude (CLAUDE_CONFIG_DIR=%s) and to GitHub (GH_CONFIG_DIR=%s): exit codes of the status commands only", o.name, p.cfg, p.gh)
		emit(cOK, gOK)
		return 0
	}
	fmt.Fprintf(d.stdout, "login steps for worker %s (nothing here reads or prints a secret):\n", o.name)
	if !cOK {
		fmt.Fprintf(d.stdout, "  Claude:  %s   (or start CLAUDE_CONFIG_DIR=%s %s and type /login)\n", claudeLine, shq(p.cfg), shq(claudeCmd))
	}
	if !gOK {
		fmt.Fprintf(d.stdout, "  GitHub:  open %s\n", res.GitHub.URL)
		fmt.Fprintf(d.stdout, "           under Repository access select only %s; permissions Contents RW, Pull requests RW, Metadata R (D79); no Issues, Workflows or Administration; 30 days\n", repo)
		fmt.Fprintf(d.stdout, "           put the token in a file only you can read, then: GH_CONFIG_DIR=%s gh auth login --hostname github.com --git-protocol https --insecure-storage --with-token < TOKEN_FILE\n", shq(p.gh))
		fmt.Fprintf(d.stdout, "           --insecure-storage keeps the token in hosts.yml of that directory: the worker sandbox cannot reach a keyring\n")
		fmt.Fprintf(d.stdout, "           or reuse the login of an existing worker: cirak worker add %s --repo %s --gh-from <worker>\n", o.name, repo)
	}
	if !o.noWait {
		every, total := workerPollEvery, workerPollFor
		sleep := d.sleep
		if sleep == nil {
			sleep = realSleep
		}
		fmt.Fprintf(d.stdout, "waiting for the logins (checked every %s, up to %s; Ctrl-C stops, finished steps are kept)\n", every, total)
		// the bound is the clock (a slow check does not stretch it), a check cannot outlive it, and only the login still missing is asked again
		now := d.now
		if now == nil {
			now = time.Now
		}
		deadline := now().Add(total)
		for !(cOK && gOK) {
			left := deadline.Sub(now())
			if left <= 0 {
				st.say("FAILED", "timed out waiting for the logins after %s", total)
				break
			}
			if !sleep(ctx, min(every, left)) {
				st.say("FAILED", "interrupted while waiting for the logins")
				fmt.Fprintf(d.stdout, "nothing after this step was done; finished steps are kept: run the same command again\n")
				emit(cOK, gOK)
				return 1
			}
			cctx, ccancel := context.WithDeadline(ctx, deadline)
			if !cOK {
				cOK = checkClaude(cctx)
			}
			if !gOK {
				gOK = checkGH(cctx)
			}
			ccancel()
		}
	}
	result := "FAILED"
	if o.noWait {
		result = "pending"
	}
	for _, l := range []struct {
		ok         bool
		what, argv string
	}{{cOK, "Claude", "CLAUDE_CONFIG_DIR=" + p.cfg + " " + claudeCmd + " auth status"}, {gOK, "GitHub", "GH_CONFIG_DIR=" + p.gh + " gh auth status"}} {
		if l.ok {
			st.say("ok", "worker %s is logged in to %s (%s exits 0)", o.name, l.what, l.argv)
		} else {
			st.say(result, "worker %s is not logged in to %s (%s does not exit 0)", o.name, l.what, l.argv)
		}
	}
	emit(cOK, gOK)
	if (!cOK || !gOK) && !o.noWait {
		fmt.Fprintf(d.stdout, "nothing after this step was done; finish the login and run the same command again (finished steps are kept and skipped)\n")
		return 1
	}
	return 0
}

// reuseGitHubLogin copies the gh hosts.yml of an existing worker into this worker's GH_CONFIG_DIR. The source must be a regular file of the caller with mode 0600 (opened
// without following a link and checked again on the descriptor) in directories of the caller that nobody else can write, and its token must be able to READ the repository:
// `gh api repos/<repo>` (a GET; the write permissions of D79 are not checked) exits 0 under the SOURCE worker's GH_CONFIG_DIR before the copy and under the NEW worker's
// after it, and a copy that fails the second check is removed. The target is never overwritten (a hard link of a temporary file, which fails when the name exists). The
// two workers then share ONE token: its expiry, revocation and repository scope are the source's. The file's content is never printed or logged.
func reuseGitHubLogin(ctx context.Context, d workerDeps, st workerStep, env []string, p workerPaths, src, repo string) error {
	srcPaths := newWorkerPaths(p.lifecycle, filepath.Dir(p.cfgBase), src)
	srcHosts := filepath.Join(srcPaths.gh, "hosts.yml")
	if _, err := os.Lstat(srcHosts); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("worker %s has no GitHub login (no hosts.yml in %s)", src, srcPaths.gh)
	}
	// the directories above the file decide who can swap it: real directories of the caller that group and others cannot write
	for _, dir := range []string{filepath.Dir(srcPaths.gh), srcPaths.gh} {
		if err := checkOwnPrivateDir(dir, d.uid); err != nil {
			return err
		}
	}
	data, err := readOwnedPrivateFile(srcHosts, d.uid)
	if err != nil {
		return err
	}
	// the token of the SOURCE worker must read the repository: the closed environment of the source, one `gh api` call, the exit code only
	srcEnv := make([]string, 0, len(env))
	for _, e := range env {
		if !strings.HasPrefix(e, "GH_CONFIG_DIR=") {
			srcEnv = append(srcEnv, e)
		}
	}
	srcEnv = append(srcEnv, "GH_CONFIG_DIR="+srcPaths.gh)
	if code := d.status(ctx, srcEnv, "gh", "api", "repos/"+repo); code != 0 {
		return fmt.Errorf("the token of worker %s cannot read %s (gh api repos/%s under its GH_CONFIG_DIR did not exit 0): log in as the links say instead", src, repo, repo)
	}
	dst := filepath.Join(p.gh, "hosts.yml")
	// a fresh random name (O_EXCL, mode 0600): a file left by a crash never blocks a rerun
	tmp, err := os.CreateTemp(p.gh, ".hosts.yml.tmp-*")
	if err != nil {
		return fmt.Errorf("cannot create a temporary file in %s: %v", p.gh, unwrapErr(err))
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	_, werr := tmp.Write(data)
	cerr := tmp.Chmod(0o600)
	serr := tmp.Sync()
	if err := errors.Join(werr, cerr, serr, tmp.Close()); err != nil {
		return fmt.Errorf("cannot write the copy: %v", unwrapErr(err))
	}
	if err := os.Link(tmpName, dst); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%s exists: it is not overwritten (remove it yourself if that login is wrong)", dst)
		}
		return fmt.Errorf("cannot place %s: %v", dst, unwrapErr(err))
	}
	// the copy is what the worker will use: the same read check under the NEW worker's GH_CONFIG_DIR (the bytes the source check saw and the bytes copied may differ)
	if code := d.status(ctx, env, "gh", "api", "repos/"+repo); code != 0 {
		if rerr := os.Remove(dst); rerr != nil {
			return fmt.Errorf("the copied login cannot read %s (gh api under %s did not exit 0) and could not be removed (%v): remove %s yourself", repo, p.gh, unwrapErr(rerr), dst)
		}
		return fmt.Errorf("the copied login cannot read %s (gh api repos/%s under %s did not exit 0): the copy was removed", repo, repo, p.gh)
	}
	return nil
}

// checkOwnPrivateDir refuses a path that is not a real directory (a link is refused), is not owned by uid, or can be written by group or others.
func checkOwnPrivateDir(dir string, uid int) error {
	fi, err := os.Lstat(dir)
	switch {
	case err != nil:
		return fmt.Errorf("%s cannot be inspected: %v", dir, unwrapErr(err))
	case !fi.IsDir():
		return fmt.Errorf("%s is not a directory (a link is refused)", dir)
	}
	if o, ok := ownerUID(fi); !ok || int(o) != uid {
		return fmt.Errorf("%s is not owned by uid %d", dir, uid)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is writable by group or others (mode %04o): chmod 0700 it first", dir, fi.Mode().Perm())
	}
	return nil
}

// readOwnedPrivateFile reads a small credential file of the caller without following a link: a regular file, owned by uid, mode exactly 0600, checked on the descriptor.
func readOwnedPrivateFile(path string, uid int) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("%s is not a regular file (a link is refused)", path)
		}
		return nil, fmt.Errorf("%s cannot be opened: %v", path, unwrapErr(err))
	}
	defer f.Close()
	fi, err := f.Stat()
	switch {
	case err != nil:
		return nil, fmt.Errorf("%s cannot be inspected: %v", path, err)
	case !fi.Mode().IsRegular():
		return nil, fmt.Errorf("%s is not a regular file", path)
	case fi.Size() == 0 || fi.Size() > maxHostsYML:
		return nil, fmt.Errorf("%s is empty or larger than %d bytes", path, maxHostsYML)
	}
	if o, ok := ownerUID(fi); !ok || int(o) != uid {
		return nil, fmt.Errorf("%s is not owned by uid %d", path, uid)
	}
	if fi.Mode().Perm() != 0o600 {
		return nil, fmt.Errorf("%s is mode %04o, not 0600: chmod 0600 it first", path, fi.Mode().Perm())
	}
	data, err := io.ReadAll(io.LimitReader(f, maxHostsYML+1))
	if err != nil || len(data) > maxHostsYML {
		return nil, fmt.Errorf("%s cannot be read within %d bytes", path, maxHostsYML)
	}
	return data, nil
}

// validGHFrom checks the --gh-from worker name before anything is made: a valid worker name that is not the new worker itself.
func validGHFrom(src, self string) error {
	switch {
	case !claudecode.ValidWorkerName(src):
		return fmt.Errorf("--gh-from %q is not a worker name (1 to 8 characters [a-z0-9])", src)
	case src == self:
		return fmt.Errorf("--gh-from names the worker itself (%s): name an existing worker", self)
	}
	return nil
}
