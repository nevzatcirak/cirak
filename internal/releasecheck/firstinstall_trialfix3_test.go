package releasecheck

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// FIX-3074 (E's review #3075 of TRIAL-FIX-2): a tool "there by another way" is trusted only from a closed list of system directories owned by root and not writable by others, and run by its full
// name; what apt would install NEW is named, and a new Docker Engine package stops the script; and the small guards that survived.

func (f *fi) toolsIn(dir string, mode os.FileMode) {
	f.t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	for _, n := range []string{"dockerd-rootless-setuptool.sh", "dockerd-rootless.sh", "rootlesskit"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("#!/bin/sh\nexit 0\n"), mode); err != nil {
			f.t.Fatal(err)
		}
		_ = os.Chmod(filepath.Join(dir, n), mode) // the umask must not decide
	}
}

// P2-1: what makes a tool "there": the directory and the file are root's (here: the test's user, named by the hook) and nobody else may write them
func TestAToolIsThereByAnotherWayOnlyFromATrustedDirectoryAndRunByItsFullName(t *testing.T) {
	uid := os.Getuid()
	for _, c := range []struct {
		name    string
		prepare func(f *fi, dir string)
		trusted bool
	}{
		{"root's, not writable by others", func(f *fi, dir string) {}, true},
		{"a directory anybody may write (0777)", func(f *fi, dir string) { _ = os.Chmod(dir, 0o777) }, false},
		{"a directory the group may write (0775)", func(f *fi, dir string) { _ = os.Chmod(dir, 0o775) }, false},
		{"a file the group may write (0775)", func(f *fi, dir string) {
			_ = os.Chmod(filepath.Join(dir, "rootlesskit"), 0o775)
		}, false},
		{"a file anybody may write (0757)", func(f *fi, dir string) {
			_ = os.Chmod(filepath.Join(dir, "dockerd-rootless.sh"), 0o757)
		}, false},
		{"another owner", func(f *fi, dir string) {
			f.env = append(f.env, "CIRAK_FIRST_INSTALL_TOOLOWNER="+strconv.Itoa(uid+1))
		}, false},
	} {
		f := newFI(t)
		f.noCandidate("docker-ce-rootless-extras")
		dir := filepath.Join(t.TempDir(), "sysbin")
		f.toolsIn(dir, 0o755)
		c.prepare(f, dir)
		f.env = append(f.env, "CIRAK_FIRST_INSTALL_TOOLDIRS="+dir)
		code, out := f.run("y\n", args()...)
		if c.trusted {
			if code != 0 || !strings.Contains(out, "docker-ce-rootless-extras is not needed") {
				t.Errorf("%s: exit %d:\n%s", c.name, code, out)
			}
			// run by the full name it resolved to, with a PATH of the closed directories first
			if !strings.Contains(f.calls(), filepath.Join(dir, "dockerd-rootless-setuptool.sh")+" install") || !strings.Contains(f.calls(), "PATH="+dir+":"+dir+":"+dir+":/usr/local/sbin") {
				t.Errorf("%s: the daemon step did not run the tool by its full name:\n%s", c.name, f.calls())
			}
			continue
		}
		if code == 0 || !strings.Contains(out, "no installation candidate") || strings.Contains(out, "is not needed") || !f.nothingRan() {
			t.Errorf("%s: a tool that others can change was taken (exit %d, calls %q):\n%s", c.name, code, f.calls(), out)
		}
	}
}

func TestAToolOnThePathThatIsNotFromASystemDirectoryIsSaidAndNotUsed(t *testing.T) {
	for name, entry := range map[string]func(home string) (pathEntry string, dir string){
		"a user's ~/bin": func(home string) (string, string) { d := filepath.Join(home, "bin"); return d, d },
		"a relative entry (.)": func(home string) (string, string) {
			return ".", "" // the script runs in the person's directory
		},
		"an empty entry": func(home string) (string, string) { return "", "" },
	} {
		f := newFI(t)
		// plan only: the package has a candidate, so the script goes on, and the plan says what it did not use
		home := t.TempDir()
		pe, dir := entry(home)
		if dir == "" {
			dir = f.dir
		}
		f.toolsIn(dir, 0o755)
		f.env = append(f.env, "PATH="+pe+":"+f.bin+":/usr/bin:/bin", "CIRAK_FIRST_INSTALL_TOOLDIRS="+filepath.Join(t.TempDir(), "none"))
		code, out := f.run("", append(args(), "--dry-run")...)
		if code != 0 || strings.Contains(out, "is not needed") || !strings.Contains(out, "! on your PATH, not used") || !strings.Contains(out, "install the packages docker-ce-rootless-extras uidmap") {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
}

// P2-2: the simulation names what is new, and a new Docker Engine package stops the script before apt-get install
func TestANewDockerEnginePackageInAptsSimulationStopsTheScriptAndEveryNewPackageIsNamed(t *testing.T) {
	sim := "Inst containerd.io (1.7.22 Docker)\nInst docker-ce-cli (5:27.3 Docker)\nInst docker-ce (5:27.3 Docker)\nInst docker-ce-rootless-extras (5:27.3 Docker)\n"
	// with the flag: the simulation is read after the source is there, before apt-get install
	f := newFI(t)
	f.noCandidate("docker-ce-rootless-extras")
	f.state("sim", sim)
	code, out := f.run("y\n", append(args(), addSrc)...)
	last := lastLine(out)
	for _, want := range []string{"NEW Docker Engine package", "containerd.io", "docker-ce-cli", "docker-ce", "docker-ce-rootless-extras"} {
		if !strings.Contains(out, want) {
			t.Errorf("with the flag: the message lacks %q:\n%s", want, out)
		}
	}
	if code == 0 || strings.Contains(f.calls(), "apt-get install") || !strings.Contains(last, "STOPPED at the step: apt's own simulation") {
		t.Errorf("with the flag: exit %d, last line %q, calls:\n%s", code, last, f.calls())
	}
	// without the flag (apt has a candidate): before anything is changed
	g := newFI(t)
	g.state("sim", "Inst containerd.io (1.7.22 Docker)\nInst docker-ce-rootless-extras (5:27.3 Docker)\n")
	if code, out := g.run("y\n", args()...); code == 0 || !strings.Contains(out, "NEW Docker Engine package") || !strings.Contains(out, "containerd.io") || !g.nothingRan() {
		t.Errorf("without the flag: exit %d, calls %q:\n%s", code, g.calls(), out)
	}
	// each of the others stops too; an ordinary new package does not, and is named in the plan
	for _, pkg := range []string{"docker-ce", "docker-ce-cli", "containerd.io", "runc", "moby-engine"} {
		h := newFI(t)
		h.state("sim", "Inst "+pkg+" (1.0 x)\n")
		if code, out := h.run("y\n", args()...); code == 0 || !strings.Contains(out, "NEW Docker Engine package") || !strings.Contains(out, pkg) {
			t.Errorf("%s: exit %d:\n%s", pkg, code, out)
		}
	}
	k := newFI(t)
	k.state("sim", "Inst libslirp0 (4.7.0)\nInst slirp4netns (1.2.1)\n")
	code, out = k.run("", append(args(), "--dry-run")...)
	if code != 0 || !strings.Contains(out, "apt would install (names only, from apt's simulation): libslirp0 slirp4netns") {
		t.Errorf("the plan does not name the new packages: exit %d:\n%s", code, out)
	}
	// a line that is not a package name is not trusted
	m := newFI(t)
	m.state("sim", "Inst bad;name (1.0)\n")
	if code, out := m.run("y\n", args()...); code == 0 || !strings.Contains(out, "not a package name") || !m.nothingRan() {
		t.Errorf("a hostile simulation line: exit %d:\n%s", code, out)
	}
}

// P3-1 (three guards that survived), P3-2, P3-3, P3-4, P3-6
func TestAnExistingDockerSourceOfAnyNameIsNotAddedTo(t *testing.T) {
	for name, file := range map[string]string{"docker.sources": "sources.list.d/docker.sources", "docker.list": "sources.list.d/docker.list", "sources.list": "sources.list"} {
		f := newFI(t)
		f.state("nocandstrict.docker-ce-rootless-extras", "1") // no candidate whatever files there are
		p := filepath.Join(f.dir, "apt", file)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("deb [signed-by=/usr/share/keyrings/docker.gpg] https://download.docker.com/linux/ubuntu noble stable\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		code, out := f.run("y\n", append(args(), addSrc)...)
		if code == 0 || !strings.Contains(out, "a Docker source is there already") || !strings.Contains(out, p) || !f.nothingRan() {
			t.Errorf("%s: exit %d, calls %q:\n%s", name, code, f.calls(), out)
		}
	}
}

func TestTheCodenameComesFromOsReleaseAndAnEmptyKeyIsRefused(t *testing.T) {
	// the os-release file (the hook names a test's file)
	for name, c := range map[string]struct{ content, want string }{
		"version codename":     {"ID=ubuntu\nVERSION_CODENAME=jammy\n", "Suites: jammy\n"},
		"ubuntu codename wins": {"ID=linuxmint\nUBUNTU_CODENAME=noble\nVERSION_CODENAME=wilma\n", "Suites: noble\n"},
	} {
		f := newFI(t)
		f.noCandidate("docker-ce-rootless-extras")
		osr := filepath.Join(t.TempDir(), "os-release")
		if err := os.WriteFile(osr, []byte(c.content), 0o644); err != nil {
			t.Fatal(err)
		}
		f.env = append(f.env, "CIRAK_FIRST_INSTALL_CODENAME=", "CIRAK_FIRST_INSTALL_OSRELEASE="+osr)
		if code, out := f.run("y\n", append(args(), addSrc)...); code != 0 {
			t.Fatalf("%s: exit %d\n%s", name, code, out)
		}
		if got := read2(t, filepath.Join(f.dir, "apt", "sources.list.d", "docker.sources")); !strings.Contains(got, c.want) {
			t.Errorf("%s: the source is\n%s", name, got)
		}
	}
	g := newFI(t)
	g.noCandidate("docker-ce-rootless-extras")
	g.state("emptykey", "1")
	code, out := g.run("y\n", append(args(), addSrc)...)
	if code == 0 || !strings.Contains(out, "key file from download.docker.com is empty") || g.exists("apt/sources.list.d/docker.sources") || strings.Contains(g.calls(), "apt-get install") {
		t.Errorf("an empty key was taken (exit %d):\n%s\n%s", code, out, g.calls())
	}
}

func TestUndoRemovesTheKeyAndTheSourceOnlyWhileTheyAreWhatTheScriptWrote(t *testing.T) {
	f := newFI(t)
	f.noCandidate("docker-ce-rootless-extras")
	if code, out := f.run("y\n", append(args(), addSrc)...); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	key, src := filepath.Join(f.dir, "apt", "keyrings", "docker.asc"), filepath.Join(f.dir, "apt", "sources.list.d", "docker.sources")
	rec := read2(t, filepath.Join(f.dir, ".first-install-made"))
	if !strings.Contains(rec, "aptkey "+key+" ") || !strings.Contains(rec, "aptsource "+src+" ") {
		t.Fatalf("no sums in the record:\n%s", rec)
	}
	// the person changes the source since; the key stays as it was
	if err := os.WriteFile(src, []byte("Types: deb\nURIs: https://example.org/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out := f.run("y\n", "undo")
	if code != 0 || !strings.Contains(out, "left "+src+": it is not what this script wrote") {
		t.Errorf("undo: exit %d:\n%s", code, out)
	}
	if _, err := os.Stat(src); err != nil {
		t.Error("undo removed a source file that is not what the script wrote")
	}
	if _, err := os.Stat(key); err == nil {
		t.Error("undo left the key that is what the script wrote")
	}
	// a record line for the source without its sum is refused as a whole
	g := newFI(t)
	if err := os.WriteFile(filepath.Join(g.dir, ".first-install-made"), []byte("aptsource "+filepath.Join(g.dir, "apt", "sources.list.d", "docker.sources")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _ := g.run("y\n", "undo"); code == 0 || strings.Contains(g.calls(), "rm") {
		t.Errorf("a line without a sum was accepted (%d)", code)
	}
}

func TestTheKeyIsFetchedOverHttpsOnlyAndTheTestHooksNeedTheTestSwitch(t *testing.T) {
	f := newFI(t)
	f.noCandidate("docker-ce-rootless-extras")
	if code, out := f.run("y\n", append(args(), addSrc)...); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if !strings.Contains(f.calls(), "curl --proto =https --proto-redir =https --tlsv1.2 -fsSL https://download.docker.com/linux/ubuntu/gpg") {
		t.Errorf("the key is not fetched with https only:\n%s", f.calls())
	}
	// without the switch the hooks are ignored: a directory named by the hook is not looked in (what /usr/bin holds is the host's business, so the test looks for the named directory only)
	g := newFI(t)
	g.noCandidate("docker-ce-rootless-extras")
	hooked := filepath.Join(t.TempDir(), "hooked")
	g.toolsIn(hooked, 0o755)
	var env []string
	for _, e := range g.env {
		if !strings.HasPrefix(e, "CIRAK_FIRST_INSTALL_TEST=") && !strings.HasPrefix(e, "CIRAK_FIRST_INSTALL_TOOLDIRS=") {
			env = append(env, e)
		}
	}
	g.env = append(env, "CIRAK_FIRST_INSTALL_TOOLDIRS="+hooked)
	code, out := g.run("", append(args(), addSrc, "--dry-run")...)
	if strings.Contains(out, hooked) || strings.Contains(out, filepath.Join(g.dir, "apt")) {
		t.Errorf("a hook was honoured without the test switch (exit %d):\n%s", code, out)
	}
	// and a path with .. is refused
	h := newFI(t)
	h.env = append(h.env, "CIRAK_FIRST_INSTALL_APTDIR="+h.dir+"/a/../b")
	if code, out := h.run("", append(args(), "--dry-run")...); code == 0 || !strings.Contains(out, "no .. in them") {
		t.Errorf("a path with .. was accepted (exit %d):\n%s", code, out)
	}
}
