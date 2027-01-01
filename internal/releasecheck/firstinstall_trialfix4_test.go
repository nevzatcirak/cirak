package releasecheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FIX-3080 (TRIAL-FIX-3): the desk's trial ran on a host with an OLDER docker-ce than the newest in Docker's source; the newest extras bring the newest Docker with them, and apt's simulation stopped the script
// ("would REPLACE docker-ce"), after the parts (400 MB) were built. Where docker-ce is installed the extras are asked for in exactly its version; where the source lacks that version the script stops before the
// install saying what to do; the source and the simulation come before the parts.

const dockerVer = "5:27.0.1-1~ubuntu.24.04~noble"

func (f *fi) dockerThere(ver string, aptHas ...string) {
	f.t.Helper()
	f.state("dpkg.docker-ce", "install ok installed\n")
	f.state("dver.docker-ce", ver+"\n")
	f.state("versions.docker-ce-rootless-extras", strings.Join(aptHas, "\n")+"\n")
}

func TestTheExtrasAreAskedForInExactlyTheVersionOfTheDockerThatIsThere(t *testing.T) {
	// same version there (apt has an older and a newer one too): pinned in the plan, the simulation and the installation
	f := newFI(t)
	f.dockerThere(dockerVer, "5:27.3.1-1~ubuntu.24.04~noble", dockerVer, "5:26.1.4-1~ubuntu.24.04~noble")
	code, out := f.run("y\n", args()...)
	if code != 0 {
		t.Fatalf("same version there: exit %d\n%s", code, out)
	}
	pin := "docker-ce-rootless-extras=" + dockerVer
	looks, _ := os.ReadFile(filepath.Join(f.bin, "looks.log"))
	if !strings.Contains(string(looks), "apt-get -s install -y --no-remove --no-upgrade "+pin+" uidmap") || !strings.Contains(f.calls(), "apt-get install -y -qq --no-remove --no-upgrade "+pin+" uidmap dbus-user-session slirp4netns acl") {
		t.Errorf("the version is not in the simulation and the installation:\n%s\n%s", looks, f.calls())
	}
	if !strings.Contains(out, "install the packages "+pin) || !strings.Contains(out, "docker-ce "+dockerVer+" is installed here: the rootless extras are asked for in exactly that version") {
		t.Errorf("the plan does not say the version:\n%s", out)
	}
	// the version is not there: stop before any change, with the sentence what to do
	g := newFI(t)
	g.dockerThere(dockerVer, "5:27.3.1-1~ubuntu.24.04~noble", "5:26.1.4-1~ubuntu.24.04~noble")
	code, out = g.run("y\n", args()...)
	if code == 0 || !strings.Contains(out, "no docker-ce-rootless-extras in that version") || !strings.Contains(out, "Bring Docker up to date by hand") || !strings.Contains(out, "run this again") || !strings.Contains(out, "Nothing was changed.") || !g.nothingRan() {
		t.Errorf("version not there: exit %d, calls %q:\n%s", code, g.calls(), out)
	}
	// no docker-ce at all: nothing is pinned, the text is what it was
	h := newFI(t)
	code, out = h.run("", append(args(), "--dry-run")...)
	if code != 0 || strings.Contains(out, "docker-ce-rootless-extras=") || strings.Contains(out, "is installed here") || !strings.Contains(out, "install the packages docker-ce-rootless-extras uidmap dbus-user-session slirp4netns acl (apt-get)") {
		t.Errorf("no docker-ce: exit %d:\n%s", code, out)
	}
	// docker-ce only known, not installed: not a version to match
	k := newFI(t)
	k.state("dpkg.docker-ce", "deinstall ok config-files\n")
	k.state("dver.docker-ce", dockerVer+"\n")
	if code, out := k.run("", append(args(), "--dry-run")...); code != 0 || strings.Contains(out, "docker-ce-rootless-extras=") {
		t.Errorf("docker-ce not installed: exit %d:\n%s", code, out)
	}
}

func TestTheSimulationStaysTheJudgeWithTheVersion(t *testing.T) {
	f := newFI(t)
	f.dockerThere(dockerVer, dockerVer)
	f.state("sim", "Inst docker-ce [5:27.0.1-1~ubuntu.24.04~noble] (5:27.3.1 Docker)\n")
	code, out := f.run("y\n", args()...)
	if code == 0 || !strings.Contains(out, "apt would REPLACE docker-ce") || !f.nothingRan() {
		t.Errorf("a replacement in spite of the version: exit %d, calls %q:\n%s", code, f.calls(), out)
	}
}

func TestTheSourceAndTheSimulationComeBeforeThePartsAndAStopThereLeavesNoParts(t *testing.T) {
	// the flag, the source lacks the version: the script stops after the source and before the parts
	f := newFI(t)
	f.noCandidate("docker-ce-rootless-extras")
	f.dockerThere(dockerVer, "5:27.3.1-1~ubuntu.24.04~noble")
	code, out := f.run("y\n", append(args(), addSrc)...)
	last := lastLine(out)
	if code == 0 || !strings.Contains(out, "no docker-ce-rootless-extras in that version") || !strings.HasPrefix(last, "first-install: STOPPED at the step: the version of the rootless extras in Docker's source") || !strings.Contains(last, "aptsource ") {
		t.Fatalf("exit %d, last line %q:\n%s", code, last, out)
	}
	if strings.Contains(f.calls(), "apps build") || strings.Contains(f.calls(), "apt-get install") {
		t.Errorf("the parts were built, or the install ran, before the version was known:\n%s", f.calls())
	}
	if _, err := os.Stat(f.apps()); err == nil {
		t.Error("a parts directory exists after the stop")
	}
	// the version is in the source: the order is curl, update, simulation, parts, install
	g := newFI(t)
	g.noCandidate("docker-ce-rootless-extras")
	g.dockerThere(dockerVer, "5:27.3.1-1~ubuntu.24.04~noble", dockerVer)
	if code, out := g.run("y\n", append(args(), addSrc)...); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	c := g.calls()
	iCurl, iBuild, iInst := strings.Index(c, "curl "), strings.Index(c, "workspace apps build"), strings.Index(c, "apt-get install -y -qq")
	if iCurl < 0 || iBuild < 0 || iInst < 0 || !(iCurl < iBuild && iBuild < iInst) {
		t.Errorf("the order of the source, the parts and the install (%d %d %d):\n%s", iCurl, iBuild, iInst, c)
	}
	looks, _ := os.ReadFile(filepath.Join(g.bin, "looks.log"))
	if !strings.Contains(string(looks), "apt-get -s install -y --no-remove --no-upgrade docker-ce-rootless-extras="+dockerVer) || !strings.Contains(c, "apt-get install -y -qq --no-remove --no-upgrade docker-ce-rootless-extras="+dockerVer) {
		t.Errorf("the pin is not in the simulation or the installation:\n%s\n%s", looks, c)
	}
	// without the source step the parts are still first (a release that cannot be fetched stops with the host as it was)
	h := newFI(t)
	if code, _ := h.run("y\n", args()...); code != 0 || !(strings.Index(h.calls(), "workspace apps build") < strings.Index(h.calls(), "apt-get install")) {
		t.Errorf("without the source step: exit %d:\n%s", code, h.calls())
	}
}
