package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/claudewire"
)

// ADR035-S4-PREP (#1100): the host prerequisites of the ADR-035 S4 live check and of the migration (D61), checked by `cirak doctor`
// while harness.claude.worker_roots is set. Each problem is a refusal with the exact remediation; the steps are in
// docs/runbooks/ADR-035-S4-live-check.md.
//
//   - the Bash sandbox commands (bwrap, socat) in the worker child's PATH: available. Whether the sandbox is ACTIVE is shown only
//     by a run (S4 probes d and e), so that line is always UNVERIFIED here;
//   - each worker's CLAUDE_CONFIG_DIR (Q7 a) and its parent: real directories of the service user, mode 0700;
//   - each worker's GitHub credential directory <lifecycle>/.gh/<w> (Q3) and its parent: real 0700 directories of the service user,
//     and every entry in it a regular file of the service user with mode 0600 (or a 0700 directory); no credential name directly in
//     a worker root (anything in d is readable by Read and committable);
//   - each worker's git identity (<lifecycle>/.gh/<w>/gitconfig, GIT_CONFIG_GLOBAL of the worker): user.name and user.email set,
//     and neither equal to the service user's own global git identity (Q6 a: a worker never authors as the maintainer).
//
// Nothing here opens a credential: the directories and files are only Lstat'ed and listed by name, and git is asked for exactly
// user.name and user.email with --no-includes. No value is printed.

const workerRunbook = "docs/runbooks/ADR-035-S4-live-check.md"

// workerCredentialNames are names that must never sit directly in a worker root (Q3): anything there is readable by Read and committable. The list is
// deliberately limited to names that are credentials by themselves (.ssh and .aws are the stores ADR-035 keeps unreadable); project files that only
// may hold a secret (.env, .npmrc, .pypirc) are legitimate in a repository and are not refused.
var workerCredentialNames = []string{".gh", "hosts.yml", ".git-credentials", ".netrc", "token", ".config", ".ssh", ".aws"}

// workerPrereq are the side effects of the check: Lstat, the names of a directory (readDir; production prodReadDir, which can open only a
// directory) and the two-key git reader ("" when unset or unreadable). Nothing else is read.
type workerPrereq struct {
	lstat func(string) (os.FileInfo, error)
	// readlink reads one symbolic link's target for the sandbox tool check (nil: a link is not followed, which is the strict reading).
	readlink func(string) (string, error)
	readDir  func(dir string) ([]string, error)
	gitGet   func(file, key string) string
	// sysctl reads one kernel setting under /proc/sys by its dotted name (read-only; nil: the AppArmor check is off).
	sysctl func(name string) (string, error)
}

// prodReadDir lists the names in dir. It opens with O_DIRECTORY|O_NOFOLLOW, so it can open neither a file nor a link.
func prodReadDir(dir string) ([]string, error) {
	fd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: dir, Err: err}
	}
	f := os.NewFile(uintptr(fd), dir)
	defer f.Close()
	return f.Readdirnames(-1)
}

func ownerUID(fi os.FileInfo) (uint32, bool) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Uid, true
	}
	return 0, false
}

// privateDirProblem is "" for a real directory of uid with mode 0700, else what is wrong with it.
func privateDirProblem(p workerPrereq, path string, uid int) string {
	fi, err := p.lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "does not exist"
	case err != nil:
		return "cannot be inspected"
	case fi.Mode()&fs.ModeSymlink != 0:
		return "is a symbolic link"
	case !fi.IsDir():
		return "is not a directory"
	}
	if o, ok := ownerUID(fi); !ok || int(o) != uid {
		return fmt.Sprintf("is not owned by the service user (uid %d)", uid)
	}
	if fi.Mode().Perm() != 0o700 {
		return fmt.Sprintf("is mode %04o, not 0700", fi.Mode().Perm())
	}
	return ""
}

// lstatFS adapts workerPrereq.lstat to the claudecode lstat seam, so the sandbox check is the start's own CheckSandboxTools.
type lstatFS struct{ p workerPrereq }

func (l lstatFS) Lstat(path string) (claudecode.FileInfo, error) {
	fi, err := l.p.lstat(path)
	if err != nil {
		return claudecode.FileInfo{}, err
	}
	o, _ := ownerUID(fi)
	return claudecode.FileInfo{Mode: fi.Mode(), UID: o}, nil
}

// Readlink makes lstatFS a claudecode.Readlinker when the prerequisites carry a reader.
func (l lstatFS) Readlink(path string) (string, error) {
	if l.p.readlink == nil {
		return "", errors.New("no link reader")
	}
	return l.p.readlink(path)
}

func checkWorkerPrerequisites(rep *report, wc *claudewire.WorkerConfig, childPath string, uid int, p workerPrereq, compareGlobal bool) {
	if wc == nil || len(wc.Roots) == 0 {
		return
	}
	// the Bash sandbox (Q2: no worker run without it)
	if err := claudecode.CheckSandboxTools(lstatFS{p}, childPath); err != nil {
		rep.refuse("worker sandbox: %s; install them (Debian/Ubuntu, as root: apt install bubblewrap socat) in a directory of the worker PATH (%s)",
			strings.TrimPrefix(err.Error(), "claudecode: "), childPath)
		var pf *claudecode.PathFault
		if errors.As(err, &pf) && pf.Path != "" {
			rep.block(fixSandboxHelper(pf.Path))
		} else {
			rep.block(fixSandboxTools())
		}
	} else {
		rep.ok("worker sandbox: bwrap and socat are executable regular files in the worker PATH (available)")
	}
	checkAppArmorUserns(rep, p)
	rep.unverified("worker sandbox: whether it is ACTIVE is shown only by a worker run (ADR-035 S4 probes d and e); run them with %s", workerRunbook)

	// Q7 (a): the per-worker Claude configuration directories
	if why := privateDirProblem(p, wc.ConfigBase, uid); why != "" {
		rep.refuse("worker profile: the parent of the workers' CLAUDE_CONFIG_DIR %s %s; make it with install -d -m 0700 %s", wc.ConfigBase, why, wc.ConfigBase)
		rep.dirBlock(wc.ConfigBase, why)
	}
	gh := filepath.Join(wc.Lifecycle, claudecode.WorkerGHDir)
	if why := privateDirProblem(p, gh, uid); why != "" {
		rep.refuse("worker profile: the workers' credential directory %s %s; make it with install -d -m 0700 %s", gh, why, gh)
		rep.dirBlock(gh, why)
	}
	var globalName, globalEmail string
	if compareGlobal {
		globalName, globalEmail = p.gitGet("", "user.name"), p.gitGet("", "user.email")
	}
	for _, root := range wc.Roots {
		w, err := claudecode.WorkerName(root)
		if err != nil {
			continue // refused by the configuration check already
		}
		cfg := filepath.Join(wc.ConfigBase, w)
		if why := privateDirProblem(p, cfg, uid); why != "" {
			rep.refuse("worker profile: the CLAUDE_CONFIG_DIR of worker %s (%s) %s; make it with install -d -m 0700 %s, then log that worker in once: "+
				"CLAUDE_CONFIG_DIR=%s claude (then /login; %s)", w, cfg, why, cfg, cfg, workerRunbook)
			rep.dirBlock(cfg, why)
		} else {
			rep.ok("worker profile: the CLAUDE_CONFIG_DIR of worker %s is a private directory (its login is checked by the S4 run, not here)", w)
		}
		checkWorkerCredentialDir(rep, p, w, filepath.Join(gh, w), uid)
		checkWorkerRootHoldsNoCredential(rep, p, w, root, filepath.Join(gh, w))
		checkWorkerIdentity(rep, p, w, filepath.Join(gh, w, "gitconfig"), compareGlobal, globalName, globalEmail)
		// D79: the worker uses the maintainer's own account with a fine-grained token. The doctor opens no credential file, so the token is a hand check, and says so.
		rep.unverified("worker profile: the GitHub token of worker %s is not read by the doctor (no credential file is opened); check by hand that GH_CONFIG_DIR=%s gh api user --jq .login "+
			"prints the intended account (D79: the maintainer's own) and that the token is fine-grained (it starts with github_pat_) with Contents RW, Pull requests RW and Metadata R only: "+
			"no Issues, no Workflows, no Administration, 30 to 90 days to expiry (%s)", w, filepath.Join(gh, w), workerRunbook)
	}
}

func checkWorkerCredentialDir(rep *report, p workerPrereq, w, dir string, uid int) {
	if why := privateDirProblem(p, dir, uid); why != "" {
		rep.refuse("worker profile: the credential directory of worker %s (%s) %s; make it with install -d -m 0700 %s (GH_CONFIG_DIR of the worker, outside its root; %s)",
			w, dir, why, dir, workerRunbook)
		rep.dirBlock(dir, why)
		return
	}
	names, err := p.readDir(dir)
	if err != nil {
		rep.refuse("worker profile: the credential directory of worker %s (%s) cannot be listed", w, dir)
		return
	}
	sort.Strings(names)
	bad := 0
	for _, n := range names {
		path := filepath.Join(dir, n)
		fi, err := p.lstat(path)
		var why string
		switch {
		case err != nil:
			why = "cannot be inspected"
		case fi.Mode()&fs.ModeSymlink != 0:
			why = "is a symbolic link (a credential is never reached through a link); replace it with the file itself"
		case fi.IsDir():
			why = privateDirProblem(p, path, uid)
			if why != "" {
				why += fmt.Sprintf("; chmod 0700 %s", path)
			}
		case !fi.Mode().IsRegular():
			why = "is not a regular file"
		default:
			if o, ok := ownerUID(fi); !ok || int(o) != uid {
				why = fmt.Sprintf("is not owned by the service user (uid %d)", uid)
			} else if fi.Mode().Perm() != 0o600 {
				why = fmt.Sprintf("is mode %04o; chmod 0600 %s", fi.Mode().Perm(), path)
			}
		}
		if why != "" {
			bad++
			rep.refuse("worker profile: in the credential directory of worker %s, the entry %s %s", w, claudecode.QuoteEntryName(n), why)
		}
	}
	if bad == 0 {
		rep.ok("worker profile: the credential directory of worker %s is private (0700, its %d file(s) 0600; no content read)", w, len(names))
	}
}

func checkWorkerRootHoldsNoCredential(rep *report, p workerPrereq, w, root, ghDir string) {
	for _, n := range workerCredentialNames {
		if _, err := p.lstat(filepath.Join(root, n)); err == nil {
			rep.refuse("worker profile: worker %s's root holds %s: anything in the worker root is readable by Read and committable by `git add -A` (ADR-035 Q3); "+
				"move the credential to %s and remove it from the root", w, claudecode.QuoteEntryName(n), ghDir)
		}
	}
}

func checkWorkerIdentity(rep *report, p workerPrereq, w, gitconfig string, compareGlobal bool, globalName, globalEmail string) {
	setup := fmt.Sprintf("git config --file %s user.email <the worker's noreply address> and user.name <the worker's name, for example Cirak Worker> (%s)", gitconfig, workerRunbook)
	if _, err := p.lstat(gitconfig); err != nil {
		rep.refuse("worker profile: the git identity of worker %s: %s does not exist (GIT_CONFIG_GLOBAL of the worker); set it with %s", w, gitconfig, setup)
		return
	}
	name, email := p.gitGet(gitconfig, "user.name"), p.gitGet(gitconfig, "user.email")
	switch {
	case email == "" || name == "":
		missing := "user.email"
		if name == "" {
			missing = "user.name"
		}
		rep.refuse("worker profile: the git identity of worker %s has no %s in %s; set it with %s", w, missing, gitconfig, setup)
	case !compareGlobal:
		rep.unverified("worker profile: the identity of worker %s is set; whether it differs from the maintainer's is not compared in a --from-unit check: "+
			"the token behind it is checked by hand (D79: the maintainer's own account, a fine-grained token): see the token line of worker %s", w, w)
	case globalEmail == "" && globalName == "":
		rep.unverified("worker profile: the identity of worker %s is set, but the service user has no global git identity to compare it with: "+
			"the token behind it is checked by hand (D79: the maintainer's own account, a fine-grained token): see the token line of worker %s", w, w)
	case (globalEmail != "" && strings.EqualFold(email, globalEmail)) || (globalName != "" && strings.EqualFold(name, globalName)):
		rep.refuse("worker profile: the identity of worker %s equals the service user's own git identity (the maintainer's): a worker must never author as the "+
			"maintainer (ADR-035 Q6 a); set the machine user's identity with %s", w, setup)
	default:
		rep.ok("worker profile: the identity of worker %s is set and differs from the service user's own git identity", w)
	}
}

// gitConfigTimeout bounds one identity read (a variable only so a test can shorten it).
var gitConfigTimeout = 5 * time.Second

// identityKeys are the only keys the git reader ever asks for.
var identityKeys = map[string]bool{"user.name": true, "user.email": true}

// gitIdentityArgs is the fixed argv of one identity read: --no-includes (an include.path could name a credential file), then the
// worker's file or --global, --get and the key. Any other key is refused (nil).
func gitIdentityArgs(file, key string) []string {
	if !identityKeys[key] {
		return nil
	}
	args := []string{"config", "--no-includes"}
	if file == "" {
		args = append(args, "--global")
	} else {
		args = append(args, "--file", file)
	}
	return append(args, "--get", key)
}

// prodGitConfigGet runs git with gitIdentityArgs, HOME set to the service user's home (for --global) and no system file. The value is
// returned only when git exits 0; it is compared, never printed.
func prodGitConfigGet(home string) func(file, key string) string {
	return func(file, key string) string {
		args := gitIdentityArgs(file, key)
		git, err := exec.LookPath("git")
		if args == nil || err != nil {
			return ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), gitConfigTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, git, args...)
		cmd.Env = []string{"HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "PATH=" + claudecode.DefaultChildPath, "LANG=C"}
		cmd.Stdin, cmd.Stderr = nil, io.Discard
		cmd.WaitDelay = 500 * time.Millisecond // a child that keeps the pipe open cannot outlive the deadline
		out, err := cmd.Output()
		if err != nil || len(out) > 1024 {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
}

// checkClaudeWorkerPrereqHost is the doctor's hook: in single_user with harness.claude.worker_roots set, it resolves the worker
// configuration exactly as the start does and checks its host prerequisites. A configuration that does not resolve is left to the
// configuration check, which refuses it with its own reason.
func checkClaudeWorkerPrereqHost(rep *report, env, sys func(string) string, d doctorDeps, roots []string, home func() (string, error), cfgPath string) {
	if m, err := claudeModeOf(env); err != nil || m != claudeModeSingleUser || env("CIRAK_CLAUDE_WORKER_ROOTS") == "" {
		return
	}
	h, err := home()
	if err != nil {
		return
	}
	uid := claudeEffectiveUID(d.serviceUID())
	wc, err := claudeWorkerConfig(env, sys, h, uid, roots, claudeDenyList(env, sys, h, cfgPath))
	if err != nil || wc == nil {
		return
	}
	path := claudecode.DefaultChildPath
	if extra := splitList(env("CIRAK_CLAUDE_PATH"), string(os.PathListSeparator)); len(extra) > 0 {
		path += ":" + strings.Join(extra, ":")
	}
	get := d.gitConfigGet
	if get == nil {
		get = prodGitConfigGet(h)
	}
	checkWorkerPrerequisites(rep, wc, path, uid, workerPrereq{lstat: os.Lstat, readlink: os.Readlink, readDir: prodReadDir, gitGet: get, sysctl: d.sysctl}, d.unit == nil)
}
