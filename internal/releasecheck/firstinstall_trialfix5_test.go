package releasecheck

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// FIX-3092 (E's review #3087 of TRIAL-FIX-2 and 3): nothing that changes apt's answer may come between the last simulation and the installation; the installation refuses a removal and an upgrade itself;
// the pin is for extras that are to be installed; the set of Docker names is the same for new and replaced packages; a tool's whole path is looked at; the older hooks are behind the test switch too.

func (f *fi) simN(n int, lines string) {
	f.t.Helper()
	f.state("sim."+strconv.Itoa(n), lines)
}

func TestTheInstallationIsJudgedByTheLastSimulationJustBeforeIt(t *testing.T) {
	// without the source step: the first simulation (before the plan) is clean, the last (after the update and the parts) would remove docker-ce
	f := newFI(t)
	f.simN(1, "Inst slirp4netns (1.2.1)\n")
	f.simN(2, "Inst slirp4netns (1.2.1)\nRemv docker-ce [5:27.0.1]\n")
	code, out := f.run("y\n", args()...)
	last := lastLine(out)
	if code == 0 || !strings.Contains(out, "apt would REMOVE docker-ce") || strings.Contains(f.calls(), "apt-get install") || !strings.HasPrefix(last, "first-install: STOPPED at the step: apt's last simulation, just before the installation") {
		t.Errorf("no source step: exit %d, last line %q, calls:\n%s\n%s", code, last, f.calls(), out)
	}
	if !strings.Contains(f.calls(), "workspace apps build") || strings.Index(f.calls(), "apt-get update") < strings.Index(f.calls(), "workspace apps build") {
		t.Errorf("the test is not where it needs to be: the last simulation must come after the parts and the update:\n%s", f.calls())
	}
	// with the flag: the second simulation (after the parts) differs
	g := newFI(t)
	g.noCandidate("docker-ce-rootless-extras")
	g.simN(1, "Inst slirp4netns (1.2.1)\n")
	g.simN(2, "Remv docker-ce [5:27.0.1]\n")
	code, out = g.run("y\n", append(args(), addSrc)...)
	if code == 0 || !strings.Contains(out, "apt would REMOVE docker-ce") || strings.Contains(g.calls(), "apt-get install") {
		t.Errorf("with the flag: exit %d:\n%s\n%s", code, g.calls(), out)
	}
	// the last simulation names a package the plan did not: it stops, naming it; one fewer does not stop
	h := newFI(t)
	h.simN(1, "Inst slirp4netns (1.2.1)\n")
	h.simN(2, "Inst slirp4netns (1.2.1)\nInst libextra0 (2.0)\n")
	code, out = h.run("y\n", args()...)
	if code == 0 || !strings.Contains(out, "names packages the plan and the earlier simulation did not: libextra0") || strings.Contains(h.calls(), "apt-get install") {
		t.Errorf("a new package at the last simulation: exit %d:\n%s\n%s", code, h.calls(), out)
	}
	k := newFI(t)
	k.simN(1, "Inst slirp4netns (1.2.1)\nInst libgone0 (2.0)\n")
	k.simN(2, "Inst slirp4netns (1.2.1)\n")
	if code, out := k.run("y\n", args()...); code != 0 || !strings.Contains(k.calls(), "apt-get install -y -qq --no-remove --no-upgrade ") {
		t.Errorf("one package fewer at the last simulation: exit %d:\n%s", code, out)
	}
	// the version of the extras is looked at again after the last update
	v := newFI(t)
	v.dockerThere(dockerVer, dockerVer)
	v.state("versions.docker-ce-rootless-extras.after", "5:27.3.1-1~ubuntu.24.04~noble\n") // the lists changed with the update
	code, out = v.run("y\n", args()...)
	if code == 0 || !strings.Contains(out, "no docker-ce-rootless-extras in that version") || strings.Contains(v.calls(), "apt-get install") {
		t.Errorf("the version went away with the update: exit %d:\n%s\n%s", code, v.calls(), out)
	}
}

func TestTheInstallationRefusesARemovalAndAnUpgradeItself(t *testing.T) {
	f := newFI(t)
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if !strings.Contains(f.calls(), "\napt-get install -y -qq --no-remove --no-upgrade docker-ce-rootless-extras uidmap dbus-user-session slirp4netns acl\n") {
		t.Errorf("the installation does not carry the refusals:\n%s", f.calls())
	}
	looks, _ := os.ReadFile(filepath.Join(f.bin, "looks.log"))
	if strings.Count(string(looks), "apt-get -s install -y --no-remove --no-upgrade docker-ce-rootless-extras uidmap dbus-user-session slirp4netns acl") < 2 {
		t.Errorf("the simulations do not carry the same arguments as the installation (before the plan and the last one):\n%s", looks)
	}
}

func TestTheExtrasAreNotPinnedWhenTheyAreThereAlready(t *testing.T) {
	f := newFI(t)
	f.dockerThere(dockerVer, "5:27.3.1-1~ubuntu.24.04~noble") // the source lacks docker-ce's version
	f.state("dpkg.docker-ce-rootless-extras", "install ok installed\n")
	for _, p := range []string{"uidmap", "dbus-user-session", "slirp4netns"} {
		f.state("dpkg."+p, "install ok installed\n")
	}
	// acl is the one that is missing
	code, out := f.run("y\n", args()...)
	if code != 0 || strings.Contains(out, "no docker-ce-rootless-extras in that version") || strings.Contains(f.calls(), "docker-ce-rootless-extras=") || !strings.Contains(f.calls(), "--no-upgrade docker-ce-rootless-extras uidmap") {
		t.Errorf("extras that are there were pinned or stopped the script: exit %d:\n%s\n%s", code, out, f.calls())
	}
}

func TestANewPackageOfTheDockerFamiliesStopsLikeAReplacedOne(t *testing.T) {
	for _, pkg := range []string{"containerd", "docker.io", "docker-compose-plugin", "docker-buildx-plugin", "moby-cli", "runc", "containerd.io", "docker-ce"} {
		f := newFI(t)
		f.state("sim", "Inst "+pkg+" (1.0)\n")
		if code, out := f.run("y\n", args()...); code == 0 || !strings.Contains(out, "NEW Docker Engine package") || !strings.Contains(out, pkg) || !f.nothingRan() {
			t.Errorf("%s: exit %d:\n%s", pkg, code, out)
		}
	}
	f := newFI(t)
	f.state("sim", "Inst docker-ce-rootless-extras (5:27.0.1)\nInst libslirp0 (4.7)\n")
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Errorf("the extras' own name and an ordinary package stopped the script: exit %d:\n%s", code, out)
	}
}

func TestAToolsWholePathIsLookedAtAndTheCommandsPathHoldsTheDirectoryOfEach(t *testing.T) {
	// a directory above the tool that others can write
	f := newFI(t)
	f.noCandidate("docker-ce-rootless-extras")
	base := filepath.Join(t.TempDir(), "up")
	dir := filepath.Join(base, "sysbin")
	f.toolsIn(dir, 0o755)
	if err := os.Chmod(base, 0o775); err != nil {
		t.Fatal(err)
	}
	f.env = append(f.env, "CIRAK_FIRST_INSTALL_TOOLDIRS="+dir, "CIRAK_FIRST_INSTALL_TOOLROOT="+filepath.Dir(base))
	if code, out := f.run("y\n", args()...); code == 0 || strings.Contains(out, "is not needed") || !f.nothingRan() {
		t.Errorf("a tool below a directory others may write was taken: exit %d:\n%s", code, out)
	}
	// the three tools in three trusted directories: the PATH of the command holds each
	g := newFI(t)
	g.noCandidate("docker-ce-rootless-extras")
	root := t.TempDir()
	a, b, c := filepath.Join(root, "a"), filepath.Join(root, "b"), filepath.Join(root, "c")
	for dir, name := range map[string]string{a: "dockerd-rootless-setuptool.sh", b: "dockerd-rootless.sh", c: "rootlesskit"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	g.env = append(g.env, "CIRAK_FIRST_INSTALL_TOOLDIRS="+a+" "+b+" "+c)
	if code, out := g.run("y\n", args()...); code != 0 || !strings.Contains(g.calls(), "PATH="+a+":"+b+":"+c+":/usr/local/sbin") {
		t.Errorf("the command's PATH lacks a tool's directory: exit %d:\n%s\n%s", code, out, g.calls())
	}
}

func TestTheOlderHooksNeedTheTestSwitchToo(t *testing.T) {
	f := newFI(t)
	var env []string
	for _, e := range f.env {
		if !strings.HasPrefix(e, "CIRAK_FIRST_INSTALL_TEST=") && !strings.HasPrefix(e, "CIRAK_FIRST_INSTALL_OS=") {
			env = append(env, e)
		}
	}
	f.env = append(env, "CIRAK_FIRST_INSTALL_OS=fedora:40")
	_, out := f.run("", append(args(), "--dry-run")...)
	if strings.Contains(out, "fedora:40") {
		t.Errorf("the os hook was honoured without the test switch:\n%s", out)
	}
}
