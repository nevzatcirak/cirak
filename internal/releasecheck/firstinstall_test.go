package releasecheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// DOCKER-6 part 3 (task #2639, D198): the way with workspaces as ONE script. It shows what it will do and asks once; it can be run again; it undoes nothing it did not make; it says what Ubuntu 24.04 needs
// instead of changing it in silence; and the README never pipes a download into a shell. The privileged parts all go through `sudo`, so the tests put a `sudo` on the path that only writes down what it
// was asked, and fakes of the commands that tell the script what is already there.

const installScript = "deploy/cirak-container/first-install.sh"

type fi struct {
	t    *testing.T
	dir  string // the person's directory: the compose files, .env, the record
	bin  string // fake commands
	log  string // what sudo and the other fakes were asked
	data string
	env  []string
}

func newFI(t *testing.T) *fi {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	f := &fi{t: t, dir: t.TempDir(), bin: t.TempDir()}
	f.log = filepath.Join(f.bin, "calls.log")
	f.data = filepath.Join(t.TempDir(), "cirak-data")
	for _, n := range []string{"compose.filtered.yaml", "compose.workspaces.yaml", ".env.example"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "cirak-container", n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.dir, n), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// every fake writes its argv; the ones that report state read it from a file named after them in the bin directory (a file's contents are the answer; no file, the command fails)
	fake := func(name, body string) {
		if err := os.WriteFile(filepath.Join(f.bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	say := `echo "` + `$(basename "$0") $*" >> "` + f.log + `"` + "\n"
	// sudo writes down what it was asked and runs nothing, with two exceptions that only touch the test's own directories: `install` (without the owner and group options, which a test cannot give) and `test`
	// (answered from a state file). The world's answers are files named state.* in the bin directory.
	fake("sudo", `[ "$1" = test ] || echo "sudo $*" >> "`+f.log+`"
case "$1" in
test) if [ "$2" = -e ]; then grep -qx "$3" "`+f.bin+`/state.exists" 2>/dev/null && exit 0; exit 1; fi; [ "$2" = -S ] && [ -f "`+f.bin+`/state.daemon" ] && exit 0; exit 1;;
install)
  shift; out=""
  while [ $# -gt 0 ]; do case "$1" in -o|-g) shift 2;; *) out="$out $1"; shift;; esac; done
  last=""; for a in $out; do last="$a"; done
  case "$last" in `+f.dir+`/*|`+filepath.Dir(f.data)+`/*) exec /usr/bin/install $out;; esac;;
*) [ -x "`+f.bin+`/$1" ] && exec "$@";; # the fakes of the world's commands (useradd, systemctl, ...) change the fake world as the real ones would
esac
exit 0
`)
	fake("apt-get", say+`touch "`+f.bin+`/state.packages"; exit 0`+"\n")
	fake("dpkg-query", `[ -f "`+f.bin+`/state.packages" ]`+"\n")
	fake("useradd", say+`echo 1005 > "`+f.bin+`/state.id.cirakws"; echo "cirakws:x:1005:1005::/home/cirakws:/bin/bash" > "`+f.bin+`/state.passwd.cirakws"; exit 0`+"\n")
	fake("userdel", say+"exit 0\n")
	fake("loginctl", `case "$1" in show-user) cat "`+f.bin+`/state.linger" 2>/dev/null;; *) echo "loginctl $*" >> "`+f.log+`"; [ "$1" = enable-linger ] && echo Linger=yes > "`+f.bin+`/state.linger";; esac; exit 0`+"\n")
	fake("systemctl", say+"exit 0\n")
	fake("setfacl", say+"exit 0\n")
	fake("systemd-tmpfiles", say+"exit 0\n")
	fake("apparmor_parser", say+"exit 0\n")
	fake("dockerd-rootless-setuptool.sh", say+"exit 0\n")
	fake("getent", `f="`+f.bin+`/state.$1.$2"; [ -f "$f" ] && cat "$f" && exit 0; exit 2`+"\n")
	fake("sysctl", `f="`+f.bin+`/state.sysctl"; [ -f "$f" ] && cat "$f" && exit 0; echo 0`+"\n")
	fake("id", `case "$1" in -u) [ -z "$2" ] && { cat "`+f.bin+`/state.uid" 2>/dev/null || echo 1000; exit 0; }; f="`+f.bin+`/state.id.$2"; [ -f "$f" ] && cat "$f" && exit 0; exit 1;; -g) f="`+f.bin+`/state.id.$2"; [ -f "$f" ] && cat "$f" && exit 0; exit 1;; *) exec /usr/bin/id "$@";; esac`+"\n")
	fake("docker", `case "$1" in version) echo 27.3.1;; compose) [ "$2" = version ] && echo "Docker Compose version v2.29.1"; case "$*" in *" up "*) echo "docker $*" >> "`+f.log+`";; esac;; esac; exit 0`+"\n")
	f.env = []string{"PATH=" + f.bin + ":/usr/bin:/bin", "HOME=" + t.TempDir(), "CIRAK_FIRST_INSTALL_OS=ubuntu:24.04", "CIRAK_FIRST_INSTALL_WAIT=0", "LC_ALL=C"}
	return f
}

func (f *fi) state(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.bin, "state."+name), []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fi) run(stdin string, args ...string) (int, string) {
	f.t.Helper()
	script, _ := filepath.Abs(filepath.Join("..", "..", installScript))
	cmd := exec.Command("bash", append([]string{script, "--dir", f.dir, "--data", f.data}, args...)...)
	cmd.Dir, cmd.Env = f.dir, f.env
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		f.t.Fatal(err)
	}
	return code, string(out)
}

func (f *fi) calls() string { b, _ := os.ReadFile(f.log); return string(b) }

const goodArgs = "--image ghcr.io/example/cirak@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef --workspace-image ghcr.io/example/ws@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210 --orgs nevzatcirak --name owner"

func args(extra ...string) []string { return append(strings.Fields(goodArgs), extra...) }

func TestTheScriptExistsIsExecutableAndPassesTheShellsOwnSyntaxCheck(t *testing.T) {
	fi, err := os.Stat(filepath.Join("..", "..", installScript))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Error("the script is not executable")
	}
	if out, err := exec.Command("bash", "-n", filepath.Join("..", "..", installScript)).CombinedOutput(); err != nil {
		t.Errorf("bash -n: %v %s", err, out)
	}
	src := read(t, installScript)
	for _, bad := range []string{"curl ", "wget ", "| sh", "| bash", "eval "} {
		if strings.Contains(src, bad) {
			t.Errorf("the script contains %q: it downloads nothing and runs no downloaded text", bad)
		}
	}
}

func TestTheDryRunShowsThePlanAndChangesNothing(t *testing.T) {
	f := newFI(t)
	f.state("sysctl", "1\n") // Ubuntu 24.04 with the restriction on: the plan has the profile step
	code, out := f.run("", append(args(), "--dry-run")...)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	for _, want := range []string{"What this script will do", "install the packages", "make the user", "narrow AppArmor profile", "lingering", "socket directory", "rootless daemon", "state tree", "templates file", ".env", "docker compose", "Nothing was changed"} {
		if !strings.Contains(out, want) {
			t.Errorf("the plan lacks %q:\n%s", want, out)
		}
	}
	if c := f.calls(); c != "" {
		t.Errorf("a dry run ran something: %s", c)
	}
	if _, err := os.Stat(filepath.Join(f.dir, ".env")); err == nil {
		t.Error("a dry run wrote .env")
	}
}

func TestItAsksOnceAndStopsOnAnythingButYes(t *testing.T) {
	f := newFI(t)
	for _, answer := range []string{"\n", "no\n", "n\n", "yes please\n", ""} {
		code, out := f.run(answer, args()...)
		if code == 0 {
			t.Errorf("answer %q went on:\n%s", answer, out)
		}
		if strings.Count(out, "Do this? [y/N]") != 1 {
			t.Errorf("answer %q: asked %d times", answer, strings.Count(out, "Do this? [y/N]"))
		}
	}
	if c := f.calls(); c != "" {
		t.Errorf("something ran without a yes: %s", c)
	}
	code, out := f.run("y\n", args()...)
	if code != 0 || strings.Count(out, "Do this? [y/N]") != 1 {
		t.Fatalf("a y: exit %d\n%s", code, out)
	}
}

func TestUbuntu2404GetsANarrowProfileAskedForInThePlanAndNeverTheSysctl(t *testing.T) {
	f := newFI(t)
	f.state("sysctl", "1\n")
	code, out := f.run("y\n", args()...)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "Ubuntu 24.04") || !strings.Contains(out, "kernel.apparmor_restrict_unprivileged_userns") {
		t.Errorf("the plan does not say what Ubuntu 24.04 needs:\n%s", out)
	}
	c := f.calls()
	if !strings.Contains(c, "apparmor_parser") {
		t.Errorf("no profile loaded: %s", c)
	}
	if strings.Contains(c, "sysctl") || strings.Contains(c, "kernel.apparmor") {
		t.Errorf("the global setting was touched: %s", c)
	}
	// not Ubuntu 24.04, or the restriction off: the step is not in the plan
	g := newFI(t)
	g.env = append(g.env, "CIRAK_FIRST_INSTALL_OS=ubuntu:22.04")
	if _, out := g.run("", append(args(), "--dry-run")...); strings.Contains(out, "narrow AppArmor profile") {
		t.Errorf("the Ubuntu 24.04 step is in the plan of 22.04:\n%s", out)
	}
	h := newFI(t) // 24.04 with the restriction already off
	if _, out := h.run("", append(args(), "--dry-run")...); strings.Contains(out, "narrow AppArmor profile") {
		t.Errorf("the profile is in the plan though the restriction is off:\n%s", out)
	}
}

func TestRunAgainDoesNothingItDidAndNeverTouchesWhatItDidNotMake(t *testing.T) {
	f := newFI(t)
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Fatalf("first run: %d\n%s", code, out)
	}
	first := f.calls()
	if !strings.Contains(first, "useradd") || !strings.Contains(first, "dockerd-rootless-setuptool.sh") {
		t.Fatalf("the first run did not do the work: %s", first)
	}
	envPath := filepath.Join(f.dir, ".env")
	if err := os.WriteFile(envPath, append([]byte(read2(t, envPath)), []byte("# mine\n")...), 0o644); err != nil { // the person edited it
		t.Fatal(err)
	}
	env1, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	// now the world says the user, the daemon and the tree are there
	f.state("passwd.cirakws", "cirakws:x:1005:1005::/home/cirakws:/bin/bash\n")
	f.state("id.cirakws", "1005\n")
	if err := os.MkdirAll(f.data, 0o710); err != nil {
		t.Fatal(err)
	}
	f.state("daemon", "up\n")
	_ = os.Remove(f.log)
	code, out := f.run("y\n", args()...)
	if code != 0 {
		t.Fatalf("second run: %d\n%s", code, out)
	}
	second := f.calls()
	if strings.Contains(second, "useradd") || strings.Contains(second, "dockerd-rootless-setuptool.sh") {
		t.Errorf("the second run did what was done:\n%s", second)
	}
	if !strings.Contains(out, "already there") {
		t.Errorf("the second run does not say what is already there:\n%s", out)
	}
	env2, _ := os.ReadFile(filepath.Join(f.dir, ".env"))
	if string(env1) != string(env2) {
		t.Error(".env changed on the second run")
	}
}

func TestItWritesTheTemplatesFileAndTheEnvFileWithTheValuesAndNoSecret(t *testing.T) {
	f := newFI(t)
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	env := read2(t, filepath.Join(f.dir, ".env"))
	for _, want := range []string{"CIRAK_IMAGE=ghcr.io/example/cirak@sha256:0123456789abcdef", "CIRAK_REMOTE_ALLOW=nevzatcirak", "CIRAK_PRINCIPAL=owner", "CIRAK_DATA=" + f.data, "CIRAK_WORKSPACES_FILE=" + filepath.Join(f.dir, "workspaces.json"), "CIRAK_DAEMON_UID="} {
		if !strings.Contains(env, want) {
			t.Errorf(".env lacks %q:\n%s", want, env)
		}
	}
	if strings.Contains(env, "# CIRAK_WORKSPACES_FILE") || strings.Contains(env, "# CIRAK_DAEMON_UID") {
		t.Error(".env still has the commented workspace settings")
	}
	tpl := read2(t, filepath.Join(f.dir, "workspaces.json"))
	if !strings.Contains(tpl, `"image":"ghcr.io/example/ws@sha256:fedcba`) || !strings.Contains(tpl, `"formatVersion":1`) {
		t.Errorf("the templates file: %s", tpl)
	}
	// the privileged writes went through sudo, and the templates file is the Bridge's user's (65532) and 0600
	okTpl := false
	for _, l := range strings.Split(f.calls(), "\n") {
		okTpl = okTpl || strings.HasPrefix(l, "sudo install") && strings.Contains(l, "-o 65532 -g 65532") && strings.Contains(l, "-m 0600") && strings.HasSuffix(l, "workspaces.json")
	}
	if !okTpl {
		t.Errorf("the templates file is not installed for 65532 with 0600:\n%s", f.calls())
	}
	for _, l := range strings.Split(env, "\n") { // the settings, not the comments that say no secret belongs here
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		for _, bad := range []string{"password", "token", "secret"} {
			if strings.Contains(strings.ToLower(l), bad) {
				t.Errorf(".env has a setting that mentions %q: %s", bad, l)
			}
		}
	}
}

func read2(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestItRefusesWhatItCannotDoBeforeAnythingIsChanged(t *testing.T) {
	cases := map[string][]string{
		"an image that is not pinned by digest": {"--image", "ghcr.io/example/cirak:latest"},
		"a workspace image with a tag":          {"--workspace-image", "alpine:3.20"},
		"an organisation that is not a name":    {"--orgs", "A/B"},
		"a name with a space":                   {"--name", "ow ner"},
	}
	for name, over := range cases {
		f := newFI(t)
		a := args()
		for i := 0; i+1 < len(a); i++ {
			if a[i] == over[0] {
				a[i+1] = over[1]
			}
		}
		if code, out := f.run("y\n", a...); code == 0 {
			t.Errorf("%s: accepted\n%s", name, out)
		}
		if c := f.calls(); c != "" {
			t.Errorf("%s: something ran: %s", name, c)
		}
	}
	f := newFI(t)
	f.env = append(f.env, "CIRAK_FIRST_INSTALL_OS=fedora:40")
	if code, out := f.run("y\n", args()...); code == 0 || !strings.Contains(out, "packages") {
		t.Errorf("another system: exit %d, %s", code, out)
	}
	if c := f.calls(); c != "" {
		t.Errorf("another system: something ran: %s", c)
	}
	g := newFI(t)
	_ = os.Remove(filepath.Join(g.dir, "compose.workspaces.yaml"))
	if code, out := g.run("y\n", args()...); code == 0 || !strings.Contains(out, "compose.workspaces.yaml") {
		t.Errorf("a missing compose file: exit %d, %s", code, out)
	}
}

func TestUndoRemovesOnlyWhatTheScriptRecordedItMade(t *testing.T) {
	f := newFI(t)
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	rec := read2(t, filepath.Join(f.dir, ".first-install-made"))
	for _, want := range []string{"user cirakws", "tmpfiles /etc/tmpfiles.d/cirak-ws.conf", "tree " + f.data, "file " + filepath.Join(f.dir, "workspaces.json")} {
		if !strings.Contains(rec, want) {
			t.Errorf("the record lacks %q:\n%s", want, rec)
		}
	}
	_ = os.Remove(f.log)
	code, out := f.run("y\n", "undo")
	if code != 0 {
		t.Fatalf("undo: %d\n%s", code, out)
	}
	c := f.calls()
	if !strings.Contains(c, "userdel") || strings.Contains(c, "apt-get") || !strings.Contains(c, "sudo rmdir") || strings.Contains(c, "rm -rf") {
		t.Errorf("undo: %s", c)
	}
	if !strings.Contains(out, "Packages are not removed") {
		t.Errorf("undo does not say it leaves the packages:\n%s", out)
	}
	// a thing that was there before (no record) is never removed: a run that made nothing has nothing to undo
	g := newFI(t)
	g.state("passwd.cirakws", "cirakws:x:1005:1005::/home/cirakws:/bin/bash\n")
	g.state("id.cirakws", "1005\n")
	if code, out := g.run("y\n", args()...); code != 0 {
		t.Fatalf("run with the user there: %d\n%s", code, out)
	}
	if rec := read2(t, filepath.Join(g.dir, ".first-install-made")); strings.Contains(rec, "user cirakws") {
		t.Errorf("the record claims a user that was already there:\n%s", rec)
	}
}

func TestTheReadmeDownloadsReadsAndRunsTheScriptAndNeverPipesItIntoAShell(t *testing.T) {
	readme := read(t, "README.md")
	i := strings.Index(readme, "## Install with Docker (experimental)")
	sec := readme[i : i+strings.Index(readme[i+3:], "\n## ")+3]
	if !strings.Contains(sec, "first-install.sh") {
		t.Error("the README's Docker section does not name the script")
	}
	for _, bad := range []string{"| sh", "| bash", "|sh", "|bash", "sh -c \"$(curl", "bash <(curl"} {
		if strings.Contains(readme, bad) {
			t.Errorf("the README pipes a download into a shell: %q", bad)
		}
	}
}

func TestItRefusesToRunAsRoot(t *testing.T) {
	f := newFI(t)
	f.state("uid", "0\n")
	if code, out := f.run("y\n", args()...); code == 0 || !strings.Contains(out, "do not run this as root") {
		t.Errorf("as root: exit %d\n%s", code, out)
	}
	if c := f.calls(); c != "" {
		t.Errorf("as root: something ran: %s", c)
	}
}

// FIX-DOCKER6 (task #2669, R-DOCKER6-D #2648 P2-1): a flag value reached `sed` as program text, and GNU sed's `s///e` runs a line as a command. The payloads below are the reviewer's: each, given to the
// script, must be REFUSED before anything runs, and the file it would have made in the test's own directory must not appear. (A real sed runs here, so a script that still pastes values into its text
// makes the file; the payload names only the test's directory.)
func TestNoFlagValueReachesSedOrAnyCommandAsCode(t *testing.T) {
	hex := strings.Repeat("a", 64)
	for name, mk := range map[string]func(dir string) []string{
		"image: a payload that passes the per-line digest check": func(d string) []string {
			return []string{"--image", "a;touch${IFS}" + d + "/PWNED#e;#@sha256:" + hex}
		},
		"image: starts with a dash": func(string) []string { return []string{"--image", "--privileged@sha256:" + hex} },
		"image: a quote":            func(string) []string { return []string{"--image", `a"b@sha256:` + hex} },
		"workspace image: a payload": func(d string) []string {
			return []string{"--workspace-image", "a;touch${IFS}" + d + "/PWNED#e;#@sha256:" + hex}
		},
		"name: two lines, the first a payload, the second a good name": func(d string) []string {
			return []string{"--name", "x;touch${IFS}" + d + "/PWNED2#e;#\np"}
		},
		"orgs: two lines": func(d string) []string { return []string{"--orgs", "x;touch${IFS}" + d + "/PWNED3#e;#\np"} },
		"data: a payload": func(d string) []string { return []string{"--data", d + "/d#e;touch${IFS}" + d + "/PWNED4#"} },
		"data: not clean": func(d string) []string { return []string{"--data", d + "/a/../b"} },
		"data: a newline": func(d string) []string { return []string{"--data", d + "/a\nb"} },
		"dir: a payload":  func(d string) []string { return []string{"--dir", d + "/x;touch${IFS}" + d + "/PWNED5#e;#"} },
		"dir: a payload in a directory that exists and holds the compose files": func(d string) []string {
			dd := d + "/d;touch${IFS}PWNED7#e;#"
			_ = os.MkdirAll(dd, 0o755)
			for _, n := range []string{"compose.filtered.yaml", "compose.workspaces.yaml", ".env.example"} {
				b, _ := os.ReadFile(filepath.Join(d, n))
				_ = os.WriteFile(filepath.Join(dd, n), b, 0o644)
			}
			return []string{"--dir", dd}
		},
		"dir: a newline": func(d string) []string { return []string{"--dir", d + "\n/x"} },
		"daemon user: a payload": func(d string) []string {
			return []string{"--daemon-user", "x;touch${IFS}" + d + "/PWNED6#e;#"}
		},
	} {
		f := newFI(t)
		a := args()
		over := mk(f.dir)
		replaced := false
		for i := 0; i+1 < len(a); i++ {
			if a[i] == over[0] {
				a[i+1], replaced = over[1], true
			}
		}
		if !replaced {
			a = append(a, over...)
		}
		// --dir is given by run() before these; the later flag wins in the script, as in any parser of this kind
		code, out := f.run("y\n", a...)
		if code == 0 {
			t.Errorf("%s: accepted\n%s", name, out)
		}
		if ents, _ := filepath.Glob(filepath.Join(f.dir, "PWNED*")); len(ents) > 0 {
			t.Errorf("%s: a flag value ran as a command (%v)", name, ents)
		}
		if c := f.calls(); c != "" {
			t.Errorf("%s: something ran: %s", name, c)
		}
		if _, err := os.Stat(filepath.Join(f.dir, ".env")); err == nil {
			t.Errorf("%s: .env was written", name)
		}
	}
}

// The script's text pastes no value into a program text: no `sed` with a value of the person's, and `.env` is made by awk reading the values from the environment.
func TestTheEnvFileIsNotMadeByPastingValuesIntoSed(t *testing.T) {
	src := read(t, installScript)
	for _, l := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		if strings.Contains(l, "sed ") && (strings.Contains(l, "$IMAGE") || strings.Contains(l, "$NAME") || strings.Contains(l, "$ORGS") || strings.Contains(l, "$DATA") || strings.Contains(l, "$DIR") || strings.Contains(l, "$DUID") || strings.Contains(l, "$DGID") || strings.Contains(l, "$WSIMAGE")) {
			t.Errorf("a value is pasted into sed's program: %s", l)
		}
	}
	if !strings.Contains(src, "ENVIRON[") {
		t.Error(".env is not made with values read from the environment (ENVIRON)")
	}
}

// FIX-DOCKER6 (#2648 P2-2): `undo` trusts nothing in the record it did not write itself. The reviewer's planted record, and each kind or path that is not exactly what the script writes, refuse the WHOLE
// record before the question and before any removal.
func TestUndoRefusesARecordThatNamesAnythingTheScriptDoesNotWrite(t *testing.T) {
	plant := func(f *fi, lines ...string) {
		if err := os.WriteFile(filepath.Join(f.dir, ".first-install-made"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, lines := range map[string][]string{
		"the reviewer's record":              {"file /etc/shadow", "apparmor /etc/passwd", "tmpfiles /etc/sudoers", "user alice"},
		"one good line and one bad":          {"user cirakws", "file /etc/shadow"},
		"a file of the directory's parent":   {"file DIR/../x"},
		"another file of the directory":      {"file DIR/other"},
		"another tmpfiles file":              {"tmpfiles /etc/tmpfiles.d/other.conf"},
		"another apparmor file":              {"apparmor /etc/apparmor.d/usr.bin.other"},
		"the root as a tree":                 {"tree /"},
		"the root user":                      {"user root"},
		"a word the script never writes":     {"rmrf /etc"},
		"extra fields":                       {"file DIR/.env extra"},
		"a path with a newline-split second": {"file DIR/.env", "file"},
	} {
		f := newFI(t)
		for i, l := range lines {
			lines[i] = strings.ReplaceAll(l, "DIR", f.dir)
		}
		plant(f, lines...)
		code, out := f.run("y\n", "undo")
		if code == 0 {
			t.Errorf("%s: undo went on\n%s", name, out)
		}
		if c := f.calls(); c != "" {
			t.Errorf("%s: something ran: %s", name, c)
		}
		if _, err := os.Stat(filepath.Join(f.dir, ".first-install-made")); err != nil {
			t.Errorf("%s: the record was removed though it was refused", name)
		}
	}
	// what the script itself writes is accepted
	f := newFI(t)
	plant(f, "user cirakws", "tmpfiles /etc/tmpfiles.d/cirak-ws.conf", "apparmor /etc/apparmor.d/usr.bin.rootlesskit", "tree "+f.data, "file "+filepath.Join(f.dir, ".env"), "file "+filepath.Join(f.dir, "workspaces.json"))
	if code, out := f.run("y\n", "undo"); code != 0 {
		t.Errorf("the script's own record was refused: %d\n%s", code, out)
	}
}

// What the person is told before they answer: the undo of a user removes its HOME (every workspace image and volume), and the profile of Ubuntu 24.04 grants user namespaces to whatever runs under
// rootlesskit. The profile's path is pinned in the script's text: no wider path.
func TestTheQuestionsSayWhatTheyCostAndTheProfileIsPinned(t *testing.T) {
	f := newFI(t)
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	_, out := f.run("n\n", "undo")
	if !strings.Contains(out, "removes the home of the user") || !strings.Contains(out, "every workspace image and volume") {
		t.Errorf("the undo question does not say what userdel -r removes:\n%s", out)
	}
	g := newFI(t)
	g.state("sysctl", "1\n")
	_, plan := g.run("", append(args(), "--dry-run")...)
	if !strings.Contains(plan, "whatever runs under rootlesskit") || !strings.Contains(plan, "user namespaces") {
		t.Errorf("the plan does not say what the profile grants:\n%s", plan)
	}
	src := read(t, installScript)
	if !strings.Contains(src, "\n/usr/bin/rootlesskit flags=(unconfined) {\n") || strings.Contains(src, "/usr/bin/**") || strings.Contains(src, "/usr/bin/* ") {
		t.Error("the AppArmor profile's path is not exactly /usr/bin/rootlesskit")
	}
	if !strings.Contains(src, "PROFILE=/etc/apparmor.d/usr.bin.rootlesskit") {
		t.Error("the profile's file is not pinned")
	}
	// set -eu and not pipefail, and why
	if !strings.Contains(src, "\nset -eu\n") || !strings.Contains(src, "pipefail") {
		t.Error("the script does not say which of `set -eu` and `pipefail` it uses and why")
	}
}

// P3-3: when the user in the record cannot be found, undo does not stop the manager of uid 0 (`user@0.service`) in its place.
func TestUndoNeverStopsTheManagerOfUID0WhenTheUserCannotBeFound(t *testing.T) {
	f := newFI(t)
	if err := os.WriteFile(filepath.Join(f.dir, ".first-install-made"), []byte("user cirakws\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := f.run("y\n", "undo"); code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	if c := f.calls(); strings.Contains(c, "user@0") || strings.Contains(c, "user@.service") {
		t.Errorf("undo stopped a manager it could not name: %s", c)
	}
}

// FIX-2672 (D204, R-DOCKER6-D P3-2 of #2648): a system directory as --data, and root or a system account as --daemon-user, are refused BEFORE the plan: nothing is called (not apt-get, not useradd, not setfacl).
func TestASystemDirectoryAndASystemUserAreRefusedBeforeAnythingRuns(t *testing.T) {
	for name, over := range map[string][]string{
		"data /etc":           {"--data", "/etc"},
		"data /home":          {"--data", "/home"},
		"data /":              {"--data", "/"},
		"data /usr":           {"--data", "/usr"},
		"data /var":           {"--data", "/var"},
		"data /var/lib":       {"--data", "/var/lib"},
		"data /root":          {"--data", "/root"},
		"data /opt":           {"--data", "/opt"},
		"data /usr/local":     {"--data", "/usr/local"},
		"dir /etc":            {"--dir", "/etc"},
		"dir /usr/local":      {"--dir", "/usr/local"},
		"user root":           {"--daemon-user", "root"},
		"user daemon (uid 1)": {"--daemon-user", "daemon"},
	} {
		f := newFI(t)
		f.state("passwd.daemon", "daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin\n")
		f.state("id.daemon", "1\n")
		f.state("passwd.root", "root:x:0:0:root:/root:/bin/bash\n")
		f.state("id.root", "0\n")
		a := args()
		a = append(a, over...)
		code, out := f.run("y\n", a...)
		if code == 0 {
			t.Errorf("%s: accepted\n%s", name, out)
		}
		if strings.Contains(out, "What this script will do") {
			t.Errorf("%s: the plan was shown before the refusal", name)
		}
		if (strings.HasPrefix(name, "dir ") || strings.HasPrefix(name, "data ")) && name != "data /" { // "/" is refused earlier still, by the path rule
			if !strings.Contains(out, "not the system directory") {
				t.Errorf("%s: refused for another reason than the system directory:\n%s", name, out)
			}
		}
		if c := f.calls(); c != "" {
			t.Errorf("%s: something ran: %s", name, c)
		}
	}
	// a deeper directory of the operator's own, and a user the script would make, are fine
	f := newFI(t)
	if code, out := f.run("", append(args(), "--dry-run", "--data", "/srv/cirak/data", "--daemon-user", "wsdaemon")...); code != 0 {
		t.Errorf("a directory of the operator's own was refused: %d\n%s", code, out)
	}
}

// FIX-2672 (D204, P3-4 of #2648): what the script CHANGES that was already there is in the plan (so the one question covers it), and a copy of a replaced file is kept: an existing daemon.json of the
// daemon user is replaced and the plan says so with the copy's name; an existing state tree gets an ACL entry and the plan says so.
func TestAnExistingDaemonJSONAndAnExistingTreeAreInThePlanAndTheFileIsKeptAsACopy(t *testing.T) {
	f := newFI(t)
	f.state("passwd.cirakws", "cirakws:x:1005:1005::/home/cirakws:/bin/bash\n")
	f.state("id.cirakws", "1005\n")
	f.state("exists", "/home/cirakws/.config/docker/daemon.json\n")
	if err := os.MkdirAll(f.data, 0o710); err != nil {
		t.Fatal(err)
	}
	_, plan := f.run("", append(args(), "--dry-run")...)
	for _, want := range []string{"REPLACES the existing /home/cirakws/.config/docker/daemon.json", "daemon.json.first-install.bak", "ACL entry for cirakws on the EXISTING directory " + f.data} {
		if !strings.Contains(plan, want) {
			t.Errorf("the plan lacks %q:\n%s", want, plan)
		}
	}
	// a clean host: neither sentence
	g := newFI(t)
	_, clean := g.run("", append(args(), "--dry-run")...)
	if strings.Contains(clean, "REPLACES") || strings.Contains(clean, "EXISTING directory") {
		t.Errorf("a clean host's plan names a replacement:\n%s", clean)
	}
	// with the yes: the copy is made BEFORE the new file is written; with a no: nothing
	if code, out := f.run("n\n", args()...); code == 0 {
		t.Errorf("a no went on:\n%s", out)
	}
	if c := f.calls(); c != "" {
		t.Errorf("something ran after a no: %s", c)
	}
	f.state("daemon", "up\n") // the daemon is there, so the install step is skipped; the file step is asked for by its own condition
	f2 := newFI(t)
	f2.state("passwd.cirakws", "cirakws:x:1005:1005::/home/cirakws:/bin/bash\n")
	f2.state("id.cirakws", "1005\n")
	f2.state("exists", "/home/cirakws/.config/docker/daemon.json\n")
	if code, out := f2.run("y\n", args()...); code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	cp, inst := -1, -1
	for n, l := range strings.Split(f2.calls(), "\n") {
		if strings.HasPrefix(l, "sudo cp") && strings.Contains(l, "daemon.json.first-install.bak") && cp < 0 {
			cp = n
		}
		if strings.HasPrefix(l, "sudo install -D") && strings.HasSuffix(l, "daemon.json") && inst < 0 {
			inst = n
		}
	}
	if cp < 0 || inst < 0 || cp > inst {
		t.Errorf("the copy of the replaced file is not made before the new file is written (copy at %d, install at %d):\n%s", cp, inst, f2.calls())
	}
}
