package releasecheck

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TRIAL-FIX-2 (#3073). The trial's runner has Docker and not Docker's apt source: `apt-get install docker-ce-rootless-extras` answered "has no installation candidate" AFTER the parts were built and
// the system was changed. Everything that can be known is now asked first (apt-cache, apt-get -s, the tools by another way), before anything is changed; the one thing that cannot be had from the
// distribution, Docker's own apt source, is a step of its own behind its own flag.

const addSrc = "--add-docker-apt-source"

func (f *fi) noCandidate(pkgs ...string) {
	f.t.Helper()
	for _, p := range pkgs {
		f.state("nocand."+p, "1")
	}
}

func (f *fi) nothingRan() bool { return f.calls() == "" }

func TestWithoutACandidateForTheRootlessPackageTheScriptStopsBeforeAnyChangeAndSaysTheThreeWays(t *testing.T) {
	for _, extra := range [][]string{nil, {"--dry-run"}} {
		f := newFI(t)
		f.noCandidate("docker-ce-rootless-extras")
		code, out := f.run("y\n", append(args(), extra...)...)
		if code == 0 {
			t.Fatalf("%v: the script went on:\n%s", extra, out)
		}
		for _, want := range []string{"docker-ce-rootless-extras has no installation candidate", "1. run this script again with --add-docker-apt-source", "https://docs.docker.com/engine/install/ubuntu/",
			"3. use your distribution's own Docker", "dockerd-rootless-setuptool.sh, dockerd-rootless.sh and rootlesskit", "Nothing was changed."} {
			if !strings.Contains(out, want) {
				t.Errorf("%v: the message lacks %q:\n%s", extra, want, out)
			}
		}
		if !f.nothingRan() {
			t.Errorf("%v: something ran before the stop (no sudo, no image, no download before the plan is known):\n%s", extra, f.calls())
		}
		for _, n := range []string{".first-install-made", ".env", "workspaces.json"} {
			if f.exists(n) {
				t.Errorf("%v: %s was made", extra, n)
			}
		}
		if _, err := os.Stat(f.apps()); err == nil {
			t.Errorf("%v: the parts were built before this was known", extra)
		}
	}
}

func TestAnotherPackageWithoutACandidateStopsTheSameWayNamingIt(t *testing.T) {
	f := newFI(t)
	f.noCandidate("slirp4netns")
	code, out := f.run("y\n", append(args(), addSrc)...)
	if code == 0 || !strings.Contains(out, "no installation candidate for slirp4netns") || !strings.Contains(out, "apt-get update") || !strings.Contains(out, "Nothing was changed.") || !f.nothingRan() {
		t.Errorf("exit %d, calls %q:\n%s", code, f.calls(), out)
	}
}

func TestTheFlagMakesASourceStepWithItsOwnWordsAndADryRunChangesNothing(t *testing.T) {
	f := newFI(t)
	f.noCandidate("docker-ce-rootless-extras")
	code, out := f.run("", append(args(), addSrc, "--dry-run")...)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	key, src := filepath.Join(f.dir, "apt", "keyrings", "docker.asc"), filepath.Join(f.dir, "apt", "sources.list.d", "docker.sources")
	for _, want := range []string{"add Docker's official apt source, because apt has no package docker-ce-rootless-extras", "https://download.docker.com/linux/ubuntu/gpg", "into " + key,
		"ONE file, " + src, "Suites noble, Components stable, Architectures amd64, Signed-By " + key, "undo removes them", "apt's own simulation is read first"} {
		if !strings.Contains(out, want) {
			t.Errorf("the plan lacks %q:\n%s", want, out)
		}
	}
	if !f.nothingRan() || f.exists("apt") {
		t.Errorf("a dry run fetched or wrote something: %q", f.calls())
	}
}

func TestTheFlagAddsDockersSourceInOrderAndTheSimulationIsReadBeforeTheInstall(t *testing.T) {
	f := newFI(t)
	f.noCandidate("docker-ce-rootless-extras")
	code, out := f.run("y\n", append(args(), addSrc)...)
	if code != 0 || !strings.Contains(out, "Started.") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	key, src := filepath.Join(f.dir, "apt", "keyrings", "docker.asc"), filepath.Join(f.dir, "apt", "sources.list.d", "docker.sources")
	if got := read2(t, key); got != "DOCKER-KEY-DATA\n" {
		t.Errorf("the key file is %q", got)
	}
	want := "Types: deb\nURIs: https://download.docker.com/linux/ubuntu\nSuites: noble\nComponents: stable\nArchitectures: amd64\nSigned-By: " + key + "\n"
	if got := read2(t, src); got != want {
		t.Errorf("the source file is\n%q\nwant\n%q", got, want)
	}
	c := f.calls()
	iCurl, iUpd, iInst := strings.Index(c, "curl --proto =https --proto-redir =https --tlsv1.2 -fsSL https://download.docker.com/linux/ubuntu/gpg -o "), strings.Index(c, "apt-get update"), strings.Index(c, "apt-get install -y -qq --no-remove --no-upgrade docker-ce-rootless-extras uidmap dbus-user-session slirp4netns acl")
	if iCurl < 0 || iUpd < 0 || iInst < 0 || !(iCurl < iUpd && iUpd < iInst) {
		t.Errorf("the order of curl, update, install (%d %d %d):\n%s", iCurl, iUpd, iInst, c)
	}
	looks, _ := os.ReadFile(filepath.Join(f.bin, "looks.log"))
	if !strings.Contains(string(looks), "apt-get -s install -y --no-remove --no-upgrade docker-ce-rootless-extras uidmap dbus-user-session slirp4netns acl") {
		t.Errorf("apt's simulation was not read:\n%s", looks)
	}
	if strings.Count("\n"+c, "\napt-get update") != 1 { // the fake's own line, one per real run
		t.Errorf("apt-get update more than once:\n%s", c)
	}
	rec := read2(t, filepath.Join(f.dir, ".first-install-made"))
	if !strings.Contains(rec, "aptkey "+key+" ") || !strings.Contains(rec, "aptsource "+src+" ") {
		t.Errorf("the record does not name what the flag made:\n%s", rec)
	}
	// run again: the packages are there, nothing is fetched twice
	if code, out := f.run("y\n", append(args(), addSrc)...); code != 0 || strings.Count(f.calls(), "curl ") != 1 || !strings.Contains(out, "the packages: already there") {
		t.Errorf("second run: exit %d, curls %d:\n%s", code, strings.Count(f.calls(), "curl "), out)
	}
}

func TestTheFlagIsNotNeededWhereAptHasEveryPackage(t *testing.T) {
	f := newFI(t)
	code, out := f.run("y\n", append(args(), addSrc)...)
	if code != 0 || strings.Contains(f.calls(), "curl ") || f.exists("apt") || !strings.Contains(out, "is not needed here") {
		t.Errorf("exit %d, the source was added or the flag not answered:\n%s\n%s", code, out, f.calls())
	}
}

func TestUndoRemovesTheKeyAndTheSourceTheScriptMadeAndNotAKeyThatWasThere(t *testing.T) {
	for _, keyThere := range []bool{false, true} {
		f := newFI(t)
		f.noCandidate("docker-ce-rootless-extras")
		key, _ := filepath.Join(f.dir, "apt", "keyrings", "docker.asc"), filepath.Join(f.dir, "apt", "sources.list.d", "docker.sources")
		if keyThere {
			if err := os.MkdirAll(filepath.Dir(key), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(key, []byte("THE PERSON'S KEY\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if code, out := f.run("y\n", append(args(), addSrc)...); code != 0 {
			t.Fatalf("keyThere %v: exit %d\n%s", keyThere, code, out)
		}
		rec := read2(t, filepath.Join(f.dir, ".first-install-made"))
		if keyThere && (strings.Contains(rec, "aptkey") || read2(t, key) != "THE PERSON'S KEY\n") {
			t.Errorf("a key that was there was recorded or changed:\n%s", rec)
		}
		if code, out := f.run("y\n", "undo"); code != 0 {
			t.Fatalf("keyThere %v: undo: exit %d\n%s", keyThere, code, out)
		}
		if f.exists("apt/sources.list.d/docker.sources") {
			t.Errorf("keyThere %v: undo left the source file", keyThere)
		}
		if _, err := os.Stat(key); (err == nil) != keyThere {
			t.Errorf("keyThere %v: the key file is there = %v after undo", keyThere, err == nil)
		}
	}
	// a record that names another file as the key or the source is refused as a whole
	g := newFI(t)
	if err := os.WriteFile(filepath.Join(g.dir, ".first-install-made"), []byte("aptsource /etc/passwd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _ := g.run("y\n", "undo"); code == 0 || strings.Contains(g.calls(), "rm") {
		t.Errorf("a record naming /etc/passwd as the source was accepted (%d):\n%s", code, g.calls())
	}
}

func TestAnAptSimulationThatRemovesOrReplacesStopsTheScriptAndNamesThePackage(t *testing.T) {
	// apt has every package (no source step): the simulation is read before anything is changed
	f := newFI(t)
	f.state("sim", "Remv docker.io [24.0.7-0ubuntu4]\nInst docker-ce-rootless-extras (5:27.0 Docker)\n")
	code, out := f.run("y\n", args()...)
	if code == 0 || !strings.Contains(out, "apt would REMOVE docker.io") || !strings.Contains(out, "Nothing was changed.") || !f.nothingRan() {
		t.Errorf("a removal: exit %d, calls %q:\n%s", code, f.calls(), out)
	}
	g := newFI(t)
	g.state("sim", "Inst docker-ce [24.0.7] (5:27.0 Docker)\n")
	if code, out := g.run("y\n", args()...); code == 0 || !strings.Contains(out, "apt would REPLACE docker-ce") || !g.nothingRan() {
		t.Errorf("a replacement: exit %d, calls %q:\n%s", code, g.calls(), out)
	}
	// an upgrade of something else is said in the plan and does not stop it
	h := newFI(t)
	h.state("sim", "Inst acl [2.3.1] (2.3.2 Ubuntu)\n")
	if code, out := h.run("y\n", append(args(), "--dry-run")...); code != 0 || !strings.Contains(out, "apt would also bring newer versions of: acl") {
		t.Errorf("an upgrade of acl: exit %d:\n%s", code, out)
	}
	// with the source step the simulation can only be read after the source is there: it stops then, names the package, and the last line says what is made (undo removes it)
	k := newFI(t)
	k.noCandidate("docker-ce-rootless-extras")
	k.state("sim", "Remv docker.io [24.0.7-0ubuntu4]\n")
	code, out = k.run("y\n", append(args(), addSrc)...)
	last := lastLine(out)
	if code == 0 || !strings.Contains(out, "apt would REMOVE docker.io") || strings.Contains(k.calls(), "apt-get install") || !strings.HasPrefix(last, "first-install: STOPPED at the step: apt's own simulation") || !strings.Contains(last, "aptsource ") {
		t.Errorf("after the source: exit %d, last line %q:\n%s", code, last, out)
	}
}

func TestTheRootlessToolByAnotherWayMakesItsPackageUnnecessary(t *testing.T) {
	// on the PATH
	f := newFI(t)
	f.noCandidate("docker-ce-rootless-extras")
	for _, n := range []string{"dockerd-rootless.sh", "rootlesskit"} {
		if err := os.WriteFile(filepath.Join(f.bin, n), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	code, out := f.run("y\n", args()...)
	if code != 0 || !strings.Contains(out, "docker-ce-rootless-extras is not needed") || !strings.Contains(f.calls(), "apt-get install -y -qq --no-remove --no-upgrade uidmap dbus-user-session slirp4netns acl\n") || strings.Contains(f.calls(), "docker-ce-rootless-extras uidmap") {
		t.Errorf("on the PATH: exit %d:\n%s\n%s", code, out, f.calls())
	}
	// only in the distribution's directory: it is run by its full name with that directory first in the PATH
	g := newFI(t)
	g.noCandidate("docker-ce-rootless-extras")
	contrib := filepath.Join(t.TempDir(), "contrib")
	if err := os.MkdirAll(contrib, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"dockerd-rootless-setuptool.sh", "dockerd-rootless.sh", "rootlesskit"} {
		if err := os.WriteFile(filepath.Join(contrib, n), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	empty := t.TempDir()
	g.env = append(g.env, "CIRAK_FIRST_INSTALL_CONTRIB="+contrib, "CIRAK_FIRST_INSTALL_TOOLDIRS="+empty)
	code, out = g.run("y\n", args()...)
	if code != 0 || !strings.Contains(g.calls(), "PATH="+contrib+":") || !strings.Contains(g.calls(), contrib+"/dockerd-rootless-setuptool.sh install") {
		t.Errorf("in the distribution's directory: exit %d:\n%s\n%s", code, out, g.calls())
	}
	// two of the three tools are not enough: the package is needed and, without a candidate, the script stops
	h := newFI(t)
	h.noCandidate("docker-ce-rootless-extras")
	if err := os.WriteFile(filepath.Join(h.bin, "rootlesskit"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, out := h.run("y\n", args()...); code == 0 || !strings.Contains(out, "no installation candidate") {
		t.Errorf("two of three tools: exit %d:\n%s", code, out)
	}
}

// ---- the trial's text

func TestTheTrialsStageThreeUsesTheFlagAndARedStageIsToldRedAtTheStage(t *testing.T) {
	stage := stageRun(t, "Stage 3")
	if !strings.Contains(stage, "bash first-install.sh --yes") || !strings.Contains(stage, addSrc) {
		t.Error("stage 3 does not run the script with the flag that adds Docker's apt source")
	}
	blocked := regexp.MustCompile(`echo "[0-9] [a-z ]+: BLOCKED`)
	for i, l := range strings.Split(read(t, trialText), "\n") {
		loc := blocked.FindStringIndex(l)
		if loc == nil || strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		if rest := l[loc[0]:]; strings.Contains(rest, `>> "$TRIAL/stages"`) || !strings.Contains(rest, `| tee -a "$TRIAL/stages" >&2`) {
			t.Errorf("line %d writes a BLOCKED line to the stages file without saying it at the stage: %s", i+1, strings.TrimSpace(l))
		}
	}
	src := read(t, trialText)
	verdict := src[strings.Index(src, "- name: The count and the verdict"):]
	for _, want := range []string{`cat "$TRIAL/stages"`, `tee -a "$GITHUB_STEP_SUMMARY"`} {
		if !strings.Contains(verdict, want) {
			t.Errorf("the verdict does not print %s", want)
		}
	}
	// and what the stage says when it blocks is in its own output, not only in a file
	s := newStage(t, "#!/bin/bash\necho 'first-install: STOPPED at the step: the packages (apt-get) (status 100).' >&2\nexit 1\n")
	out, _ := s.run(stageRun(t, "Stage 3"))
	if !strings.Contains(out, "3 install: BLOCKED: the script stopped: first-install: STOPPED at the step: the packages") {
		t.Errorf("a blocked stage 3 says nothing in its own output:\n%s", out)
	}
	s4 := newStage(t, "#!/bin/bash\nexit 0\n")
	out4, _ := s4.run(stageRun(t, "Stage 4"))
	if !strings.Contains(out4, "4 sign-in: BLOCKED: it needs the install (stage 3)") {
		t.Errorf("a blocked stage 4 says nothing in its own output:\n%s", out4)
	}
}
