package main

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/nevzatcirak/cirak/internal/admin"
	"golang.org/x/sys/unix"
)

// Task #1310 (D85 item 3): for a host blocker the doctor can detect, the report carries a FIX BLOCK under the finding: the exact commands, who
// runs them (root, or the service user, named), and a one-line why. A block is text. Only `cirak doctor --fix` ever changes anything, and only
// what needs no root and touches the service user's own directories (fixPrivateDirMode); it never runs sudo and never runs a printed command.

// fixBlock is one fix for one finding.
type fixBlock struct {
	RunAs string   // "root" or "the service user"
	Why   string   // one line
	Cmds  []string // the exact commands, one per line
}

// block prints b under the finding just printed. Nothing in a block is a value read from a file: names, paths and fixed words only.
func (r *report) block(b fixBlock) {
	who := b.RunAs
	if who == "the service user" && r.svcUser != "" {
		who = "the service user (" + r.svcUser + ")"
	}
	r.fixes = append(r.fixes, b)
	fmt.Fprintf(r.out, "         fix, run as %s: %s\n", who, b.Why)
	for _, c := range b.Cmds {
		fmt.Fprintf(r.out, "           %s\n", c)
	}
}

// fixq quotes one word for a POSIX shell. A word of safe characters is printed as it is; anything else is single-quoted, and a control byte is
// replaced by '?', so a hostile file name can neither inject a command nor reach the terminal as an escape sequence.
func fixq(s string) string {
	safe := s != ""
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("_./:@%+=,-", c)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	var b strings.Builder
	b.WriteByte('\'')
	for _, c := range s {
		switch {
		case c < 0x20 || c == 0x7f || (c >= 0x80 && c <= 0x9f): // C0, DEL and the C1 controls (CSI is U+009B)
			b.WriteByte('?')
		case c == '\'':
			b.WriteString(`'\''`)
		default:
			b.WriteRune(c)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

// fixSandboxTools is the block for a missing bwrap or socat, with the package names of the common distribution families.
func fixSandboxTools() fixBlock {
	return fixBlock{RunAs: "root", Why: "the worker's Bash sandbox needs bwrap and socat in the worker PATH; install the packages of your family",
		Cmds: []string{
			"apt install bubblewrap socat          # Debian, Ubuntu",
			"dnf install bubblewrap socat          # Fedora, RHEL and clones",
			"zypper install bubblewrap socat       # openSUSE",
			"pacman -S bubblewrap socat            # Arch",
			"apk add bubblewrap socat              # Alpine",
		}}
}

// fixSandboxHelper is the block for a sandbox helper element that the check refused for a link, an owner or a mode: the exact element is
// the one the PathFault names.
func fixSandboxHelper(element string) fixBlock {
	e := fixq(element)
	return fixBlock{RunAs: "root", Why: "the sandbox helper must be a root-owned regular file that only root can write, reached through root-owned directories (D82/#1259 rules); fix the element named",
		Cmds: []string{"ls -ld " + e, "chown root:root " + e, "chmod go-w " + e,
			"# a symbolic link that leaves root's directories: replace it by the distribution's own file (reinstall the package) instead of editing it"}}
}

// fixAppArmorUserns is the block for Ubuntu 24.04's kernel.apparmor_restrict_unprivileged_userns=1, which stops bwrap from creating a user namespace.
// The profile is a minimal one of this project's own (unconfined, userns allowed, a local include for site additions); it is not a copy of the profile that
// Ubuntu ships for other programs, and the exact syntax depends on the installed apparmor ABI (review #1326 P3-4), so the operator checks it against the
// profiles in /etc/apparmor.d before loading it.
func fixAppArmorUserns() fixBlock {
	return fixBlock{RunAs: "root", Why: "kernel.apparmor_restrict_unprivileged_userns is 1, so an unprivileged bwrap cannot create a user namespace; allow only /usr/bin/bwrap with a profile",
		Cmds: []string{
			"cat > /etc/apparmor.d/bwrap <<'EOF'",
			"abi <abi/4.0>,",
			"include <tunables/global>",
			"profile bwrap /usr/bin/bwrap flags=(unconfined) {",
			"  userns,",
			"  include if exists <local/bwrap>",
			"}",
			"EOF",
			"apparmor_parser -r /etc/apparmor.d/bwrap",
			"sysctl kernel.apparmor_restrict_unprivileged_userns   # stays 1: only bwrap is allowed",
		}}
}

// fixManagedRulesOnly is the block for allowManagedPermissionRulesOnly true in a managed settings file the worker run cannot get past. `chmod --reference` is
// GNU coreutils (the Linux hosts this runs on); where it is missing the operator sets the mode of the new file by hand (review #1326 P3-3).
func fixManagedRulesOnly(file string) fixBlock {
	f := fixq(file)
	return fixBlock{RunAs: "root", Why: "remove the key from the managed settings file, after a backup that keeps owner and mode; Claude Code then applies the worker's allow rules again",
		Cmds: []string{
			"cp -p " + f + " " + fixq(file+".bak"),
			"jq 'del(.allowManagedPermissionRulesOnly)' " + f + " > " + fixq(file+".new") + " && chmod --reference=" + f + " " + fixq(file+".new") + " && mv " + fixq(file+".new") + " " + f,
		}}
}

// fixTokenRotate is the block for a passed or near token deadline.
func fixTokenRotate() fixBlock {
	return fixBlock{RunAs: "the service user", Why: "issue a new token and restart the Bridge so the connector's old one stops working",
		Cmds: []string{"cirak token rotate"}}
}

// fixPrivateDir is the block for a worker directory that is not a private directory of the service user.
func fixPrivateDir(dir, why, svcUser string) fixBlock {
	user := "SERVICEUSER" // the doctor knows the service user unless it was asked about a unit file
	if svcUser != "" {
		user = fixq(svcUser)
	}
	d := fixq(dir)
	switch {
	case why == "does not exist":
		return fixBlock{RunAs: "the service user", Why: "create it as a private directory", Cmds: []string{"install -d -m 0700 " + d}}
	case strings.HasPrefix(why, "is mode"):
		return fixBlock{RunAs: "the service user", Why: "make it private (`cirak doctor --fix` does this one for you)", Cmds: []string{"chmod 0700 " + d}}
	case strings.HasPrefix(why, "is not owned"):
		return fixBlock{RunAs: "root", Why: "hand it to the service user, then make it private", Cmds: []string{"chown " + user + " " + d, "chmod 0700 " + d}}
	}
	return fixBlock{RunAs: "the service user", Why: "it is a link or not a directory: look at it, move it aside, then create the directory",
		Cmds: []string{"ls -ld " + d, "mv " + d + " " + fixq(dir+".moved"), "install -d -m 0700 " + d}}
}

// fixReleaseGuard is the block for executions whose child exited while the session guard is still held.
func fixReleaseGuard(session, execution, socket string) fixBlock {
	return fixBlock{RunAs: "the service user", Why: "the child of this execution exited and its process group is empty, but the session guard is held; release it (the release re-checks live; TICKET is a label of your own)",
		Cmds: []string{"cirak admin release-guard --session " + session + " --execution " + execution + " --ticket TICKET" + socketArg(socket)}}
}

// fixPrivateDirMode is the one change `doctor --fix` makes for the worker directories: chmod 0700 on a REAL directory that the caller owns. The path is
// opened with O_NOFOLLOW|O_DIRECTORY and the owner is read from the same descriptor that is changed, so a path swapped for a link between the
// check and the change is never followed; a directory of another owner is refused.
func fixPrivateDirMode(path string, uid int) (before, after fs.FileMode, err error) {
	if !strings.HasPrefix(path, "/") {
		return 0, 0, fmt.Errorf("%s: refused (the path must be absolute)", fixq(path))
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, 0, fmt.Errorf("%s: refused (not a directory, a symbolic link, or inaccessible)", fixq(path))
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return 0, 0, fmt.Errorf("%s: cannot be inspected", fixq(path))
	}
	if st.Uid != uint32(uid) {
		return 0, 0, fmt.Errorf("%s: not yours (owned by uid %d); ask its owner", fixq(path), st.Uid)
	}
	before = fs.FileMode(st.Mode & 0o777)
	if err := unix.Fchmod(fd, 0o700); err != nil {
		return before, before, fmt.Errorf("%s: chmod 0700 failed: %v", fixq(path), err)
	}
	return before, 0o700, nil
}

// dirBlock attaches the block of a worker directory problem; a directory whose ONLY problem is its mode is also offered to `doctor --fix`.
func (r *report) dirBlock(dir, why string) {
	r.block(fixPrivateDir(dir, why, r.svcUser))
	if strings.HasPrefix(why, "is mode") {
		r.modeDirs = append(r.modeDirs, dir)
	}
}

// prodSysctl reads /proc/sys/<name with dots as slashes>; the name is a fixed literal of this package, never input.
func prodSysctl(name string) (string, error) {
	b, err := os.ReadFile("/proc/sys/" + strings.ReplaceAll(name, ".", "/"))
	return strings.TrimSpace(string(b)), err
}

const appArmorUserns = "kernel.apparmor_restrict_unprivileged_userns"

// checkAppArmorUserns warns, for a host with worker roots, when the kernel restricts unprivileged user namespaces (Ubuntu 24.04): bwrap then
// fails to start, which a worker run would show only as a sandbox error. An absent setting (no AppArmor, an older kernel) says nothing.
func checkAppArmorUserns(rep *report, p workerPrereq) {
	if p.sysctl == nil {
		return
	}
	if v, err := p.sysctl(appArmorUserns); err == nil && v == "1" {
		rep.warn("worker sandbox: %s is 1: an unprivileged bwrap may be refused a user namespace unless /usr/bin/bwrap has an AppArmor profile that allows it (Ubuntu 24.04); whether yours does is not read here", appArmorUserns)
		rep.block(fixAppArmorUserns())
	}
}

// reportHeldGuards warns for each execution whose child is gone while its session guard is held, with the release command filled in.
func reportHeldGuards(rep *report, st admin.Status, socket string) {
	for _, u := range validUnresolved(st.Unresolved) {
		rep.warn("session guard held: %s, execution %s ended with an unresolved identity and its child is gone", u.SessionID, u.ExecutionID)
		rep.block(fixReleaseGuard(u.SessionID, u.ExecutionID, socket))
	}
}

// fixWorkerDirs is the worker-directory part of `doctor --fix`: chmod 0700 for each directory the caller owns whose only problem was its mode.
// It follows the same prompts as fixChain (--yes, --dry-run) and returns how many it changed.
func fixWorkerDirs(dirs []string, o doctorOptions, d doctorDeps, answers *bufio.Reader) int {
	fixed := 0
	seen := map[string]bool{}
	for _, dir := range dirs {
		if seen[dir] {
			continue
		}
		seen[dir] = true
		switch {
		case o.dryRun:
			fmt.Fprintf(d.stdout, "would chmod 0700 %s\n", fixq(dir))
			continue
		case !o.yes:
			fmt.Fprintf(d.stdout, "chmod 0700 %s? [y/N] ", fixq(dir))
			line, _ := answers.ReadString('\n')
			fmt.Fprintln(d.stdout)
			if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
				fmt.Fprintf(d.stdout, "skipped: %s (still offending)\n", fixq(dir))
				continue
			}
		}
		before, after, err := fixPrivateDirMode(dir, d.uid)
		if err != nil {
			fmt.Fprintf(d.stdout, "not fixed: %v\n", err)
			continue
		}
		fixed++
		fmt.Fprintf(d.stdout, "fixed: %s %04o -> %04o\n", fixq(dir), before.Perm(), after.Perm())
	}
	return fixed
}
