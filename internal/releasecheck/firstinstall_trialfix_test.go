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
		{"one held back by the person (installed)", map[string]string{"docker-ce-rootless-extras": "hold ok installed\n", "uidmap": ok, "dbus-user-session": ok, "slirp4netns": ok, "acl": ok}, true},
		{"two architectures, the second only unpacked", map[string]string{"docker-ce-rootless-extras": ok, "uidmap": ok, "dbus-user-session": ok, "slirp4netns": ok, "acl": ok + "install ok unpacked\n"}, false},
		{"two architectures, the first only unpacked", map[string]string{"docker-ce-rootless-extras": ok, "uidmap": ok, "dbus-user-session": ok, "slirp4netns": ok, "acl": "install ok unpacked\n" + ok}, false},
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
			if !strings.Contains(line, "Status") && !strings.Contains(line, "Version") && !strings.Contains(line, "command -v") && !strings.Contains(line, "for s in") {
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
		st.step = strings.ReplaceAll(st.step, "/run/cirak-ws-sock", filepath.Join(f.dir, "sockdir")) // the test's own directory (TRIAL-FIX-9)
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
	k := strings.Index(c, "cirak-first-install-delegate.conf") // TRIAL-FIX-7: the delegation's own file is made before, with the same install
	i, j := strings.Index(c, "apparmor_parser -r"), strings.Index(c[k+1:], "install -m 0644")+k+1
	if i < 0 || j < 0 || i > j {
		t.Errorf("the profile is not loaded before its file is made:\n%s", c)
	}
	if strings.Contains(c, "apparmor_parser -r /etc/apparmor.d/") {
		t.Errorf("the profile is loaded from its file, which has to be there first:\n%s", c)
	}
}

// ---- FIX-3046 (E's review #3048 of #3046): what a second run takes for DONE must be done

func (f *fi) exists(rel string) bool { _, err := os.Stat(filepath.Join(f.dir, rel)); return err == nil }

// P2-1: the upgrade writes .env BEFORE the configuration and the stack follow (the init container runs the NEW image, which .env names). A stop at either of those two steps used to leave .env on the
// new image, and the second run said "Already on this image: nothing to do." and exited 0 with the configuration and the stack not done. Now the second run finishes them: what it DID is asserted.
func TestAnUpgradeStoppedAfterEnvIsFinishedByRunningItAgain(t *testing.T) {
	for _, c := range []struct{ step, fails string }{
		{"workspace.apps_dir in the configuration", "--set-apps-dir"},
		{"starting the stack", " up -d"},
	} {
		f := firstInstalled(t)
		oldTpl := read2(t, filepath.Join(f.dir, "workspaces.json"))
		oldEnv := read2(t, filepath.Join(f.dir, ".env"))
		f.state("imageversion", "cirak v0.9.1\n")
		f.state("fail", c.fails)
		code, out := f.run("y\n", "upgrade", "--image", newImage)
		if code == 0 || !strings.HasPrefix(lastLine(out), "first-install: STOPPED at the step: "+c.step) {
			t.Fatalf("%s: exit %d, last line %q", c.step, code, lastLine(out))
		}
		stoppedEnv := read2(t, filepath.Join(f.dir, ".env"))
		if !strings.Contains(stoppedEnv, "CIRAK_IMAGE="+newImage) || !f.exists(".first-install-upgrading") {
			t.Fatalf("%s: the stop is not where the test needs it (.env on the new image, the marker there):\n%s", c.step, stoppedEnv)
		}
		_ = os.Remove(filepath.Join(f.bin, "state.fail"))
		_ = os.Remove(f.log)
		code, out = f.run("y\n", "upgrade", "--image", newImage)
		if code != 0 || strings.Contains(out, "Already on this image") || strings.Contains(out, "STOPPED") {
			t.Fatalf("%s: the second run: exit %d\n%s", c.step, code, out)
		}
		next := filepath.Join(filepath.Dir(f.apps()), "apps-v0.9.1")
		calls := f.calls()
		set, up := strings.Index(calls, "--set-apps-dir "+next), strings.Index(calls, " up -d")
		if set < 0 || up < 0 || set > up {
			t.Errorf("%s: the second run did not set the configuration and then start the stack:\n%s", c.step, calls)
		}
		if strings.Contains(calls, "apps build") {
			t.Errorf("%s: the second run built the parts again:\n%s", c.step, calls)
		}
		if f.exists(".first-install-upgrading") {
			t.Errorf("%s: the marker is still there after the upgrade finished", c.step)
		}
		if read2(t, filepath.Join(f.dir, ".env")) != stoppedEnv {
			t.Errorf("%s: the second run changed .env", c.step)
		}
		if read2(t, filepath.Join(f.dir, ".env.before-upgrade")) != oldEnv || read2(t, filepath.Join(f.dir, "workspaces.json.before-upgrade")) != oldTpl {
			t.Errorf("%s: the copies of the files as they were before the upgrade are not those", c.step)
		}
		// and a finished upgrade is finished: the same command again does nothing
		if code, out := f.run("y\n", "upgrade", "--image", newImage); code != 0 || !strings.Contains(out, "Already on this image: nothing to do.") {
			t.Errorf("%s: after the finished upgrade: exit %d\n%s", c.step, code, out)
		}
	}
}

// a marker is a file in a directory, trusted for nothing: another image, another parts directory or an extra field is refused, and nothing is run
func TestTheUpgradeMarkerIsReadStrictly(t *testing.T) {
	for name, content := range map[string]string{
		"another image":                 "image ghcr.io/example/cirak@sha256:" + strings.Repeat("9", 64) + "\napps /x/apps-v0.9.1\n",
		"another parts":                 "image " + newImage + "\napps /somewhere/else\n",
		"another image, the same parts": "image ghcr.io/example/cirak@sha256:" + strings.Repeat("8", 64) + "\napps {NEXT}\n",
		"an extra field":                "image " + newImage + " more\napps /x\n",
		"nothing":                       "",
	} {
		f := firstInstalled(t)
		f.state("imageversion", "cirak v0.9.1\n")
		f.state("fail", " up -d")
		if code, _ := f.run("y\n", "upgrade", "--image", newImage); code == 0 {
			t.Fatalf("%s: the stop did not happen", name)
		}
		_ = os.Remove(filepath.Join(f.bin, "state.fail"))
		next := filepath.Join(filepath.Dir(f.apps()), "apps-v0.9.1")
		if err := os.WriteFile(filepath.Join(f.dir, ".first-install-upgrading"), []byte(strings.ReplaceAll(content, "{NEXT}", next)), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(f.log)
		if code, out := f.run("y\n", "upgrade", "--image", newImage); code == 0 || strings.Contains(f.calls(), "--set-apps-dir") || !strings.Contains(out, "first-install-upgrading") {
			t.Errorf("%s: a marker that is not this upgrade's was taken (exit %d):\n%s\n%s", name, code, out, f.calls())
		}
	}
}

// T8 of E's review: a stop after workspaces.json changed and before .env: the second run starts from the beginning and must keep the copy the FIRST run made of workspaces.json
func TestAnUpgradeStoppedBeforeEnvKeepsTheFirstCopyOfTheTemplate(t *testing.T) {
	f := firstInstalled(t)
	oldTpl := read2(t, filepath.Join(f.dir, "workspaces.json"))
	oldEnv := read2(t, filepath.Join(f.dir, ".env"))
	f.state("imageversion", "cirak v0.9.1\n")
	f.state("fail", ".env.part")
	code, out := f.run("y\n", "upgrade", "--image", newImage)
	if code == 0 || !strings.Contains(lastLine(out), "STOPPED at the step: CIRAK_IMAGE and CIRAK_APPS in") {
		t.Fatalf("exit %d, last line %q", code, lastLine(out))
	}
	if read2(t, filepath.Join(f.dir, "workspaces.json")) == oldTpl {
		t.Fatal("the stop was too early: the template did not change yet")
	}
	if read2(t, filepath.Join(f.dir, ".env")) != oldEnv || f.exists(".env.part") {
		t.Error("a stop at .env left .env changed or a half file beside it")
	}
	_ = os.Remove(filepath.Join(f.bin, "state.fail"))
	if code, out := f.run("y\n", "upgrade", "--image", newImage); code != 0 || strings.Contains(out, "Already on this image") {
		t.Fatalf("the second run: exit %d\n%s", code, out)
	}
	if read2(t, filepath.Join(f.dir, "workspaces.json.before-upgrade")) != oldTpl || read2(t, filepath.Join(f.dir, ".env.before-upgrade")) != oldEnv {
		t.Error("the second run replaced the copies of the first")
	}
	if !strings.Contains(read2(t, filepath.Join(f.dir, ".env")), "CIRAK_IMAGE="+newImage) || f.exists(".first-install-upgrading") {
		t.Error("the upgrade did not finish")
	}
}

// P2-2 and P3-3: .env is put in place whole. A failing awk (the shell opened its output first) or a stop at the move left an empty or half .env that the second run kept as "already there".
func TestAStopWhileWritingEnvLeavesNoHalfFileForTheSecondRunToKeep(t *testing.T) {
	for name, set := range map[string]func(f *fi){
		"awk fails":      func(f *fi) { f.state("awkfails", "1") },
		"the move fails": func(f *fi) { f.state("fail", ".env.part") },
	} {
		f := newFI(t)
		set(f)
		code, out := f.run("y\n", args()...)
		if code == 0 || !strings.Contains(lastLine(out), "STOPPED at the step: the file "+filepath.Join(f.dir, ".env")) {
			t.Fatalf("%s: exit %d, last line %q", name, code, lastLine(out))
		}
		if f.exists(".env") || f.exists(".env.part") {
			b, _ := os.ReadFile(filepath.Join(f.dir, ".env"))
			t.Errorf("%s: a file was left (.env %v, .env.part %v): %q", name, f.exists(".env"), f.exists(".env.part"), b)
		}
		_ = os.Remove(filepath.Join(f.bin, "state.awkfails"))
		_ = os.Remove(filepath.Join(f.bin, "state.fail"))
		if code, out := f.run("y\n", args()...); code != 0 {
			t.Fatalf("%s: the second run: exit %d\n%s", name, code, out)
		}
		env := read2(t, filepath.Join(f.dir, ".env"))
		if !strings.Contains(env, "\nCIRAK_IMAGE=ghcr.io/example/cirak@sha256:") || !strings.Contains(env, "\nCIRAK_PRINCIPAL=") {
			t.Errorf("%s: the second run's .env is not whole:\n%s", name, env)
		}
	}
}

// P2-3: a stop in the middle of putting the parts in place leaves nothing under the parts' name, and the second run (first install and upgrade) makes them whole; a directory that is there and not
// complete is not taken for done, and not changed either.
func TestAStopInTheMiddleOfThePartsLeavesNoDirectoryThatPassesForBuilt(t *testing.T) {
	f := newFI(t)
	f.state("fail", "cirak-ws-agent")
	code, out := f.run("y\n", args()...)
	if code == 0 || !strings.Contains(lastLine(out), "STOPPED at the step: Cirak's parts for the agents") {
		t.Fatalf("first install: exit %d, last line %q", code, lastLine(out))
	}
	if _, err := os.Stat(f.apps()); err == nil {
		t.Fatal("first install: a directory under the parts' name after a stop in the middle")
	}
	_ = os.Remove(filepath.Join(f.bin, "state.fail"))
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Fatalf("first install, second run: exit %d\n%s", code, out)
	}
	for _, n := range []string{"cirak-ws-run", "cirak-ws-agent"} {
		if _, err := os.Stat(filepath.Join(f.apps(), "bin", n)); err != nil {
			t.Errorf("first install, second run: %s is not there: the parts are not whole", n)
		}
	}
	if _, err := os.Stat(f.apps() + ".part"); err == nil {
		t.Error("first install: the leftover beside the name is still there")
	}
	// the upgrade
	g := firstInstalled(t)
	g.state("imageversion", "cirak v0.9.1\n")
	g.state("fail", "cirak-ws-agent")
	code, out = g.run("y\n", "upgrade", "--image", newImage)
	next := filepath.Join(filepath.Dir(g.apps()), "apps-v0.9.1")
	if code == 0 || !strings.Contains(lastLine(out), "STOPPED at the step: the parts of v0.9.1") {
		t.Fatalf("upgrade: exit %d, last line %q", code, lastLine(out))
	}
	if _, err := os.Stat(next); err == nil {
		t.Fatal("upgrade: a directory under the new parts' name after a stop in the middle")
	}
	_ = os.Remove(filepath.Join(g.bin, "state.fail"))
	if code, out := g.run("y\n", "upgrade", "--image", newImage); code != 0 {
		t.Fatalf("upgrade, second run: exit %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(next, "bin", "cirak-ws-agent")); err != nil {
		t.Error("upgrade, second run: the new parts are not whole")
	}
	// a directory that is there with one program only (an older stop, or a hand): refused, and left as it is
	h := newFI(t)
	if err := os.MkdirAll(filepath.Join(h.apps(), "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.apps(), "bin", "cirak-ws-run"), []byte("x\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, out := h.run("y\n", args()...); code == 0 || !strings.Contains(out, "is not complete") || strings.Contains(h.calls(), "workspace apps build") {
		t.Errorf("an incomplete directory was taken or built over (exit %d):\n%s\n%s", code, out, h.calls())
	}
	if ents, _ := os.ReadDir(filepath.Join(h.apps(), "bin")); len(ents) != 1 {
		t.Errorf("the incomplete directory was changed: %v", ents)
	}
}
