package main

import (
	"bufio"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// Task #1310 (D85 item 3): every detector the doctor has for a host blocker prints a fix block (exact commands, who runs them, why); `--fix`
// changes only the service user's own worker directories and never runs a printed command.

func blockOf(t *testing.T, out, marker string) string {
	t.Helper()
	i := strings.Index(out, marker)
	if i < 0 {
		t.Fatalf("no %q in:\n%s", marker, out)
	}
	return out[i:]
}

func TestFixBlockTokenExpiryNamesTheServiceUser(t *testing.T) {
	var buf bytes.Buffer
	rep := &report{out: &buf, svcUser: "hbclaude"}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	checkTokenDeadline(rep, func(k string) string {
		if k == "CIRAK_TOKEN_EXPIRES" {
			return "2026-11-01T00:00:00Z"
		}
		return ""
	}, now)
	want := "warning  token deadline passed on 2026-11-01: run `cirak token rotate` (local mode enforces no expiry, ADR-019)\n" +
		"         fix, run as the service user (hbclaude): issue a new token and restart the Bridge so the connector's old one stops working\n" +
		"           cirak token rotate\n"
	if buf.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", buf.String(), want)
	}
	if len(rep.fixes) != 1 || rep.warnings != 1 {
		t.Fatalf("fixes %d warnings %d", len(rep.fixes), rep.warnings)
	}
}

func TestFixBlockMissingSandboxToolsListsPackagesPerFamily(t *testing.T) {
	p := newPrereqFix(t)
	rep, out := p.runWith(virtualPrereq(map[string]vnode{}, nil, os.Lstat), "/usr/bin")
	b := blockOf(t, out, "         fix, run as root: the worker's Bash sandbox needs bwrap and socat")
	for _, w := range []string{"apt install bubblewrap socat", "dnf install bubblewrap socat", "zypper install bubblewrap socat", "pacman -S bubblewrap socat", "apk add bubblewrap socat"} {
		if !strings.Contains(b, w) {
			t.Errorf("no %q in the block:\n%s", w, b)
		}
	}
	if len(rep.fixes) == 0 || rep.fixes[0].RunAs != "root" {
		t.Fatalf("fixes %+v", rep.fixes)
	}
}

func TestFixBlockForAnUntrustedSandboxHelperNamesTheElement(t *testing.T) {
	p := newPrereqFix(t)
	nodes, links := ubuntuNodes()
	l := nodes["/usr/bin/socat"]
	l.uid = 4242 // a link owned by neither root nor the service user
	nodes["/usr/bin/socat"] = l
	_, out := p.runWith(virtualPrereq(nodes, links, os.Lstat), "/usr/bin")
	b := blockOf(t, out, "         fix, run as root: the sandbox helper must be a root-owned regular file")
	for _, w := range []string{"ls -ld /usr/bin/socat\n", "chown root:root /usr/bin/socat\n", "chmod go-w /usr/bin/socat\n"} {
		if !strings.Contains(b, w) {
			t.Errorf("no %q in the block:\n%s", w, b)
		}
	}
}

func TestFixBlockAppArmorUsernsOnlyWhenTheKernelRestrictsIt(t *testing.T) {
	for _, tc := range []struct {
		val  string
		err  error
		want bool
	}{{"1", nil, true}, {"0", nil, false}, {"", fs.ErrNotExist, false}} {
		var buf bytes.Buffer
		rep := &report{out: &buf}
		checkAppArmorUserns(rep, workerPrereq{sysctl: func(n string) (string, error) {
			if n != "kernel.apparmor_restrict_unprivileged_userns" {
				t.Fatalf("read %q", n)
			}
			return tc.val, tc.err
		}})
		got := strings.Contains(buf.String(), "fix, run as root")
		if got != tc.want {
			t.Errorf("value %q: block=%v want %v\n%s", tc.val, got, tc.want, buf.String())
		}
		if tc.want {
			for _, w := range []string{"cat > /etc/apparmor.d/bwrap <<'EOF'", "profile bwrap /usr/bin/bwrap flags=(unconfined) {", "  userns,", "apparmor_parser -r /etc/apparmor.d/bwrap"} {
				if !strings.Contains(buf.String(), w) {
					t.Errorf("no %q:\n%s", w, buf.String())
				}
			}
			if rep.warnings != 1 || rep.refused != 0 {
				t.Errorf("warnings %d refused %d", rep.warnings, rep.refused)
			}
		}
	}
	// the check is off without the seam
	var buf bytes.Buffer
	checkAppArmorUserns(&report{out: &buf}, workerPrereq{})
	if buf.Len() != 0 {
		t.Fatalf("output without the seam: %q", buf.String())
	}
}

func TestFixBlockHeldGuardFillsInTheReleaseCommand(t *testing.T) {
	var buf bytes.Buffer
	rep := &report{out: &buf, svcUser: "hbclaude"}
	reportHeldGuards(rep, admin.Status{Unresolved: []execution.UnresolvedRun{
		{SessionID: "claudecode:11111111-2222-3333-4444-555555555555", ExecutionID: "0123456789abcdef0123456789abcdef"},
		{SessionID: "claudecode:bad;rm -rf /", ExecutionID: "ex_x"}, // never printed: the ids are validated
	}}, "/run/cirak/admin.sock")
	out := buf.String()
	want := "cirak admin release-guard --session claudecode:11111111-2222-3333-4444-555555555555 --execution 0123456789abcdef0123456789abcdef --ticket TICKET --socket /run/cirak/admin.sock\n"
	if !strings.Contains(out, want) || strings.Contains(out, "rm -rf") || !strings.Contains(out, "run as the service user (hbclaude)") {
		t.Fatalf("output:\n%s", out)
	}
	if len(rep.fixes) != 1 {
		t.Fatalf("fixes %d", len(rep.fixes))
	}
}

func TestFixBlockWorkerDirectoryCases(t *testing.T) {
	cases := []struct{ why, runAs, cmd string }{
		{"does not exist", "the service user", "install -d -m 0700 /srv/w/.gh"},
		{"is mode 0755, not 0700", "the service user", "chmod 0700 /srv/w/.gh"},
		{"is not owned by the service user (uid 1000)", "root", "chown SERVICEUSER /srv/w/.gh"},
		{"is a symbolic link", "the service user", "mv /srv/w/.gh /srv/w/.gh.moved"},
	}
	for _, c := range cases {
		b := fixPrivateDir("/srv/w/.gh", c.why, "")
		if b.RunAs != c.runAs || !strings.Contains(strings.Join(b.Cmds, "\n"), c.cmd) {
			t.Errorf("%q: %+v", c.why, b)
		}
	}
}

func TestFixQuotesHostileNamesAndPrintsNoControlByte(t *testing.T) {
	for in, want := range map[string]string{
		"/srv/w/ok-1.json": "/srv/w/ok-1.json",
		"/srv/a b":         "'/srv/a b'",
		"/srv/it's":        `'/srv/it'\''s'`,
		"/srv/a\x1b[2Jb":   "'/srv/a?[2Jb'",
		"/srv/$(id)":       "'/srv/$(id)'",
		"":                 "''",
	} {
		if got := fixq(in); got != want {
			t.Errorf("fixq(%q) = %q, want %q", in, got, want)
		}
	}
	var buf bytes.Buffer
	rep := &report{out: &buf}
	rep.dirBlock("/srv/w/a\x1b[2J b", "is mode 0755, not 0700")
	if strings.ContainsRune(buf.String(), 0x1b) {
		t.Fatalf("an ESC byte reached the output: %q", buf.String())
	}
}

// --fix: only a real directory of the caller, only the directories the doctor listed for their mode, and only chmod 0700.
func TestDoctorFixWorkerDirsChangesOnlyTheListedOwnDirectories(t *testing.T) {
	base := t.TempDir()
	listed := filepath.Join(base, "cfg")
	other := filepath.Join(base, "other") // wrong mode too, but never listed: not touched
	for _, d := range []string{listed, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	mode := func(p string) fs.FileMode { fi, _ := os.Lstat(p); return fi.Mode().Perm() }
	var out bytes.Buffer
	d := doctorDeps{stdout: &out, uid: os.Geteuid()}
	// dry run: nothing changes
	if n := fixWorkerDirs([]string{listed}, doctorOptions{fix: true, dryRun: true}, d, bufio.NewReader(strings.NewReader(""))); n != 0 || mode(listed) != 0o755 || !strings.Contains(out.String(), "would chmod 0700") {
		t.Fatalf("dry run: n=%d mode=%04o\n%s", n, mode(listed), out.String())
	}
	// answered no: nothing changes
	if n := fixWorkerDirs([]string{listed}, doctorOptions{fix: true}, d, bufio.NewReader(strings.NewReader("n\n"))); n != 0 || mode(listed) != 0o755 {
		t.Fatalf("no answer: n=%d mode=%04o", n, mode(listed))
	}
	// a file and a symlink listed by mistake are refused, whatever the answer
	out.Reset()
	if n := fixWorkerDirs([]string{file, link}, doctorOptions{fix: true, yes: true}, d, bufio.NewReader(strings.NewReader(""))); n != 0 || mode(file) != 0o644 || mode(other) != 0o755 || strings.Count(out.String(), "not fixed:") != 2 {
		t.Fatalf("file and link: n=%d\n%s", n, out.String())
	}
	// --yes on the listed directory: that one only
	out.Reset()
	if n := fixWorkerDirs([]string{listed}, doctorOptions{fix: true, yes: true}, d, bufio.NewReader(strings.NewReader(""))); n != 1 || mode(listed) != 0o700 || mode(other) != 0o755 {
		t.Fatalf("yes: n=%d listed=%04o other=%04o\n%s", n, mode(listed), mode(other), out.String())
	}
	// a directory of another owner is refused
	if _, _, err := fixPrivateDirMode(listed, os.Geteuid()+1); err == nil || !strings.Contains(err.Error(), "not yours") {
		t.Fatalf("another owner: %v", err)
	}
	if _, _, err := fixPrivateDirMode("relative/dir", os.Geteuid()); err == nil {
		t.Fatal("a relative path was accepted")
	}
	// only the mode problem lists a directory for --fix
	rep := &report{out: &bytes.Buffer{}}
	rep.dirBlock("/a", "does not exist")
	rep.dirBlock("/b", "is not owned by the service user (uid 1)")
	rep.dirBlock("/c", "is a symbolic link")
	rep.dirBlock("/d", "is mode 0755, not 0700")
	if len(rep.modeDirs) != 1 || rep.modeDirs[0] != "/d" {
		t.Fatalf("modeDirs %v", rep.modeDirs)
	}
	_ = syscall.Getuid
}

// P3-ROLLUP (#1393), review #1326 P3-1: a C1 control (U+0080 to U+009F, among them CSI U+009B and NEL U+0085) is a terminal control too; it never reaches the output.
func TestFixqReplacesC1Controls(t *testing.T) {
	for in, want := range map[string]string{
		"/srv/a\u009b2Jb": "'/srv/a?2Jb'",
		"/srv/a\u0085b":   "'/srv/a?b'",
		"/srv/a\u0080b":   "'/srv/a?b'",
		"/srv/a\u009fb":   "'/srv/a?b'",
		"/srv/a\u00a0b":   "'/srv/a\u00a0b'", // NBSP (U+00A0) is not a control: unchanged
		"/srv/é":          "'/srv/é'",
	} {
		if got := fixq(in); got != want {
			t.Errorf("fixq(%q) = %q, want %q", in, got, want)
		}
	}
}

// Review #1326 P3-6: when the doctor knows the service user, the chown line names it; with no known user the placeholder stays, and a name is quoted like any word.
func TestFixPrivateDirNamesTheServiceUserWhenKnown(t *testing.T) {
	for _, c := range []struct{ user, want string }{
		{"hbclaude", "chown hbclaude /srv/w/.gh"},
		{"", "chown SERVICEUSER /srv/w/.gh"},
		{"odd user", "chown 'odd user' /srv/w/.gh"},
	} {
		b := fixPrivateDir("/srv/w/.gh", "is not owned by the service user (uid 1000)", c.user)
		if !strings.Contains(strings.Join(b.Cmds, "\n"), c.want) {
			t.Errorf("user %q: %v", c.user, b.Cmds)
		}
	}
	var buf bytes.Buffer
	rep := &report{out: &buf, svcUser: "hbclaude"}
	rep.dirBlock("/srv/w/.gh", "is not owned by the service user (uid 1000)")
	if !strings.Contains(buf.String(), "chown hbclaude /srv/w/.gh") || strings.Contains(buf.String(), "SERVICEUSER") {
		t.Errorf("the block does not name the known service user:\n%s", buf.String())
	}
}
