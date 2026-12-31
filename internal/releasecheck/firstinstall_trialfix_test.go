package releasecheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TRIAL-FIX-1 (#3042). The desk's first trial of the first install stopped at "= the packages: already there" and then at `dockerd-rootless-setuptool.sh: No such file`: the script asked dpkg-query
// for the packages and looked only at its EXIT CODE, which is 0 for a package dpkg merely knows about (`unknown ok not-installed`, `deinstall ok config-files`). The question is the STATUS of each of
// the five: `install ok installed`.

var fivePackages = []string{"docker-ce-rootless-extras", "uidmap", "dbus-user-session", "slirp4netns", "acl"}

func TestThePackagesAreThereOnlyWhenTheirStatusIsInstallOkInstalled(t *testing.T) {
	const ok = "install ok installed\n"
	for _, c := range []struct {
		name   string
		status map[string]string // a package with no entry is one dpkg does not know at all (exit 1)
		there  bool
	}{
		{"all five installed", map[string]string{"docker-ce-rootless-extras": ok, "uidmap": ok, "dbus-user-session": ok, "slirp4netns": ok, "acl": ok}, true},
		{"a package of two architectures answers twice", map[string]string{"docker-ce-rootless-extras": ok, "uidmap": ok, "dbus-user-session": ok, "slirp4netns": ok, "acl": ok + ok}, true},
		{"all five known and not installed", map[string]string{"docker-ce-rootless-extras": "unknown ok not-installed\n", "uidmap": "unknown ok not-installed\n", "dbus-user-session": "unknown ok not-installed\n", "slirp4netns": "unknown ok not-installed\n", "acl": "unknown ok not-installed\n"}, false},
		{"all five removed with their configuration left", map[string]string{"docker-ce-rootless-extras": "deinstall ok config-files\n", "uidmap": "deinstall ok config-files\n", "dbus-user-session": "deinstall ok config-files\n", "slirp4netns": "deinstall ok config-files\n", "acl": "deinstall ok config-files\n"}, false},
		{"four installed, the fifth known and not installed", map[string]string{"docker-ce-rootless-extras": "unknown ok not-installed\n", "uidmap": ok, "dbus-user-session": ok, "slirp4netns": ok, "acl": ok}, false},
		{"four installed, the last removed with its configuration left", map[string]string{"docker-ce-rootless-extras": ok, "uidmap": ok, "dbus-user-session": ok, "slirp4netns": ok, "acl": "deinstall ok config-files\n"}, false},
		{"four installed, the fifth unknown to dpkg", map[string]string{"uidmap": ok, "dbus-user-session": ok, "slirp4netns": ok, "acl": ok}, false},
		{"one of them half installed", map[string]string{"docker-ce-rootless-extras": ok, "uidmap": ok, "dbus-user-session": "install ok half-installed\n", "slirp4netns": ok, "acl": ok}, false},
		{"none", map[string]string{}, false},
	} {
		f := newFI(t)
		for p, st := range c.status {
			f.state("dpkg."+p, st)
		}
		code, out := f.run("", args("--dry-run")...)
		if code != 0 {
			t.Fatalf("%s: exit %d\n%s", c.name, code, out)
		}
		already := strings.Contains(out, "= the packages: already there")
		planned := strings.Contains(out, "- install the packages docker-ce-rootless-extras uidmap dbus-user-session slirp4netns acl (apt-get)")
		if already != c.there || planned == c.there {
			t.Errorf("%s: already there %v, install planned %v (want there %v):\n%s", c.name, already, planned, c.there, out)
		}
		// and the run itself: apt-get is asked exactly when the plan says so
		f2 := newFI(t)
		for p, st := range c.status {
			f2.state("dpkg."+p, st)
		}
		if code, out := f2.run("y\n", args()...); code != 0 {
			t.Fatalf("%s: run: exit %d\n%s", c.name, code, out)
		}
		if got := strings.Contains(f2.calls(), "apt-get install"); got == c.there {
			t.Errorf("%s: apt-get install asked = %v, packages there = %v\n%s", c.name, got, c.there, f2.calls())
		}
	}
}

// the one place the script asks dpkg-query is the one function; the other script of the repository that asks it (workspace-host.sh) already reads the status
func TestNoScriptTakesDpkgQueryExitCodeForInstalled(t *testing.T) {
	for _, p := range []string{installScript, "scripts/ops/workspace-host.sh"} {
		src := read(t, p)
		for i, line := range strings.Split(src, "\n") {
			if !strings.Contains(line, "dpkg-query") || strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			if !strings.Contains(line, "Status") && !strings.Contains(line, "command -v") && !strings.Contains(line, "for s in") {
				t.Errorf("%s:%d asks dpkg-query without reading the status: %s", p, i+1, strings.TrimSpace(line))
			}
			if strings.Contains(line, ">/dev/null 2>&1 ||") {
				t.Errorf("%s:%d takes the exit code of dpkg-query: %s", p, i+1, strings.TrimSpace(line))
			}
		}
	}
}

// ---- the last line says where it stopped, and the script can be run again

// stops are the steps of the doing, each with a part of the command that fails there (the fakes fail a command whose arguments hold it), and the step's name as the last line must say it.
var stops = []struct {
	step, fails string
	profile     bool // Ubuntu 24.04 with unprivileged user namespaces stopped: the AppArmor step is in the plan
}{
	{"Cirak's parts for the agents", "workspace apps build", false},
	{"the packages (apt-get)", "apt-get install", false},
	{"the user cirakws", "useradd", false},
	{"the AppArmor profile for rootlesskit", "apparmor_parser", true},
	{"lingering for cirakws and the user's service manager", "enable-linger", false},
	{"the socket directory /run/cirak-ws-sock", "systemd-tmpfiles", false},
	{"the rootless daemon (dockerd-rootless-setuptool.sh install)", "dockerd-rootless-setuptool.sh", false},
	{"the state tree", "-m 0710", false},
	{"the templates file", "workspaces.json", false},
	{"starting the stack (docker compose up -d)", " up -d", false},
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	return lines[len(lines)-1]
}

func TestAStopAtAnyStepSaysWhichStepAndWhatIsMadeAndASecondRunFinishesWithoutMakingItTwice(t *testing.T) {
	for _, st := range stops {
		f := newFI(t)
		if st.profile {
			f.state("sysctl", "1\n")
		}
		f.state("fail", st.fails)
		code, out := f.run("y\n", args()...)
		if code == 0 {
			t.Fatalf("%s: the failing command did not stop the script:\n%s", st.step, out)
		}
		last := lastLine(out)
		if !strings.HasPrefix(last, "first-install: STOPPED at the step: "+st.step) || !strings.Contains(last, "Made so far, as written in "+filepath.Join(f.dir, ".first-install-made")) ||
			!strings.Contains(last, "Run the same command again") || !strings.Contains(last, "bash first-install.sh undo") {
			t.Errorf("%s: the last line is %q", st.step, last)
		}
		// what the last line says is made is what the record says
		rec, _ := os.ReadFile(filepath.Join(f.dir, ".first-install-made"))
		for _, l := range strings.Split(strings.TrimSpace(string(rec)), "\n") {
			if l != "" && !strings.Contains(last, l+";") {
				t.Errorf("%s: the record has %q and the last line does not say it: %q", st.step, l, last)
			}
		}
		if len(rec) == 0 && !strings.Contains(last, "Made so far, as written in "+filepath.Join(f.dir, ".first-install-made")+": nothing.") {
			t.Errorf("%s: nothing is recorded and the line does not say nothing: %q", st.step, last)
		}
		// run it again, with the failure gone: it finishes, and what the first run made is not made again
		_ = os.Remove(filepath.Join(f.bin, "state.fail"))
		before := f.calls()
		code, out = f.run("y\n", args()...)
		if code != 0 || !strings.Contains(out, "Started.") {
			t.Errorf("%s: the second run: exit %d\n%s", st.step, code, out)
			continue
		}
		if strings.Contains(out, "STOPPED") {
			t.Errorf("%s: a finished run says it stopped:\n%s", st.step, out)
		}
		// what the first run made is not made again: the fakes write a line when THEY run (a refused command writes none), so each is there at most once in the two runs together
		after := "\n" + f.calls()
		for _, once := range []string{"\nuseradd ", "\napt-get install", "\nloginctl enable-linger", "\ndockerd-rootless-setuptool.sh"} {
			if n := strings.Count(after, once); n > 1 {
				t.Errorf("%s: %q was run %d times in two runs:\n%s", st.step, strings.TrimSpace(once), n, after)
			}
		}
		_ = before
		seen := map[string]bool{}
		rec2, _ := os.ReadFile(filepath.Join(f.dir, ".first-install-made"))
		for _, l := range strings.Split(strings.TrimSpace(string(rec2)), "\n") {
			if seen[l] {
				t.Errorf("%s: the record names %q twice:\n%s", st.step, l, rec2)
			}
			seen[l] = true
		}
		// and the undo of the second run removes exactly what the record says, once
		if code, out := f.run("y\n", "undo"); code != 0 {
			t.Errorf("%s: undo after the second run: exit %d\n%s", st.step, code, out)
		}
	}
}

// an AppArmor profile that does not load leaves no file that a second run takes for a loaded profile: the profile is loaded from the copy first, the file is put in place after
func TestTheAppArmorProfileIsLoadedBeforeItsFileIsMade(t *testing.T) {
	f := newFI(t)
	f.state("sysctl", "1\n")
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	c := f.calls()
	i, j := strings.Index(c, "apparmor_parser -r"), strings.Index(c, "install -m 0644")
	if i < 0 || j < 0 || i > j {
		t.Errorf("the profile is not loaded before its file is made:\n%s", c)
	}
	if strings.Contains(c, "apparmor_parser -r /etc/apparmor.d/") {
		t.Errorf("the profile is loaded from its file, which has to be there first:\n%s", c)
	}
}

// the upgrade says where it stopped too, and a second run keeps the copies the first made (the way back): the file the stop left changed is not copied over them
func TestAnUpgradeStoppedAfterItChangedTheFilesIsRunAgainAndKeepsTheFirstCopies(t *testing.T) {
	f := firstInstalled(t)
	oldTpl := read2(t, filepath.Join(f.dir, "workspaces.json"))
	oldEnv := read2(t, filepath.Join(f.dir, ".env"))
	f.state("imageversion", "cirak v0.9.1\n")
	f.state("fail", "--set-apps-dir")
	code, out := f.run("y\n", "upgrade", "--image", newImage)
	if code == 0 {
		t.Fatalf("the failing command did not stop the upgrade:\n%s", out)
	}
	if last := lastLine(out); !strings.HasPrefix(last, "first-install: STOPPED at the step: workspace.apps_dir in the configuration") || !strings.Contains(last, "Run the same command again") {
		t.Errorf("the last line is %q", last)
	}
	if read2(t, filepath.Join(f.dir, "workspaces.json")) == oldTpl {
		t.Fatal("the stop was too early to test the second run: the template did not change yet")
	}
	_ = os.Remove(filepath.Join(f.bin, "state.fail"))
	if code, out := f.run("y\n", "upgrade", "--image", newImage); code != 0 {
		t.Fatalf("the second run: exit %d\n%s", code, out)
	}
	if read2(t, filepath.Join(f.dir, "workspaces.json.before-upgrade")) != oldTpl || read2(t, filepath.Join(f.dir, ".env.before-upgrade")) != oldEnv {
		t.Error("the second run replaced the copies of the files as they were before the upgrade")
	}
	if !strings.Contains(read2(t, filepath.Join(f.dir, ".env")), "CIRAK_IMAGE="+newImage) {
		t.Error(".env did not follow")
	}
}
