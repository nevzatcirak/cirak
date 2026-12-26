package docker

import (
	"errors"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WS-UPGRADE slice 1 (task #2009, ADR-038 A15): a work container made by ANOTHER release of Cirak is told apart from one that somebody changed. Both stay refused (nothing runs in either);
// only the closed word differs: workspace_work_old says "another release made this", workspace_work_body says "this is not the pinned body". A container counts as made by another release
// only when it is this Bridge's own, and the pinned body is exactly what is left once the known differences of earlier releases are undone: the parts folder (every release so far installed its
// parts in a new directory), the /tmp options before D127 item 2, and the git configuration mount before D133.
const reasonOld = "workspace_work_old"

// oldParts is the parts directory an earlier install made: a sibling of the configured one, named as the installation names them.
func oldParts(release string) string { return "/srv/apps-" + release }

func refusalOf(t *testing.T, r *execRig) string {
	t.Helper()
	_, err := r.p.ClaudeSpawner(wsA)
	var we *workspace.Error
	if !errors.As(err, &we) {
		t.Errorf("no refusal: %v", err)
		return "none"
	}
	if n := len(r.execBodies()); n != 0 {
		t.Errorf("%d execs after a refusal", n)
	}
	return we.Reason
}

func TestAContainerMadeByAnotherReleaseIsToldApartFromOneThatWasChanged(t *testing.T) {
	pinned := func(t *testing.T) *execRig { return newWorkRig(t, "work") }
	cases := []struct {
		name string
		mut  func(r *execRig)
		want string
	}{
		{"the parts folder of an earlier install", func(r *execRig) { setMountSource(r, AppsMount, oldParts("rc22")) }, reasonOld},
		{"the /tmp of before D127 (Docker's default options)", func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,noexec,nosuid,nodev,size=1g"}
		}, reasonOld},
		{"the /tmp of before D127 (only the size)", func(r *execRig) { hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "size=1g"} }, reasonOld},
		{"no git configuration mount (before D133)", func(r *execRig) { dropMount(r, GitConfigPath) }, reasonOld},
		{"all three of an old release at once", func(r *execRig) {
			setMountSource(r, AppsMount, oldParts("rc21"))
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "size=1g"}
			dropMount(r, GitConfigPath)
		}, reasonOld},
		// review #2015 P3-1: a parts source that is not an install's sibling is somebody's own mount; P3-2: a second tmpfs hides behind the old /tmp; P3-4: no parts mount at all
		{"a parts source elsewhere (not a sibling of the configured directory)", func(r *execRig) { setMountSource(r, AppsMount, "/home/x/bin") }, workspace.ReasonWorkBody},
		{"a parts source named as an install names it but in another directory", func(r *execRig) { setMountSource(r, AppsMount, "/opt/other/apps-rc22") }, workspace.ReasonWorkBody},
		{"a parts source named otherwise in the same directory", func(r *execRig) { setMountSource(r, AppsMount, "/srv/mybin") }, workspace.ReasonWorkBody},
		{"a parts source in a sibling's subdirectory", func(r *execRig) { setMountSource(r, AppsMount, "/srv/apps-rc22/bin") }, workspace.ReasonWorkBody},
		{"a parts source that is not a clean path", func(r *execRig) { setMountSource(r, AppsMount, "/srv/../srv/apps-rc22") }, workspace.ReasonWorkBody},
		{"the old /tmp AND a second tmpfs", func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "size=1g", "/dev/shm": "rw,size=64m"}
		}, workspace.ReasonWorkBody},
		{"no parts mount at all", func(r *execRig) { dropMount(r, AppsMount) }, workspace.ReasonWorkBody},
		// somebody else's change, or an old difference together with one: still the body word
		{"an old parts folder AND a capability added", func(r *execRig) {
			setMountSource(r, AppsMount, oldParts("rc22"))
			hostCfg(r.container())["CapAdd"] = []any{"SYS_ADMIN"}
		}, workspace.ReasonWorkBody},
		{"an old /tmp AND another workspace's work", func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "size=1g"}
			setMountSource(r, "/work", state+"/"+string(wsB)+"/work")
		}, workspace.ReasonWorkBody},
		{"the parts folder writable", func(r *execRig) {
			setMountSource(r, AppsMount, oldParts("rc22"))
			setMountRW(r, AppsMount, true)
		}, workspace.ReasonWorkBody},
		{"the parts folder as a volume", func(r *execRig) {
			setMountSource(r, AppsMount, oldParts("rc22"))
			setMountType(r, AppsMount, "volume")
		}, workspace.ReasonWorkBody},
		{"the git configuration of another workspace (not the absence)", func(r *execRig) {
			setMountSource(r, GitConfigPath, state+"/"+string(wsB)+"/claude/gitconfig")
		}, workspace.ReasonWorkBody},
		{"a /tmp that is neither the old nor the current one", func(r *execRig) {
			hostCfg(r.container())["Tmpfs"] = map[string]any{"/tmp": "rw,noexec,nosuid,nodev,size=9g"}
		}, workspace.ReasonWorkBody},
		{"an old difference in a container of another Bridge", func(r *execRig) {
			setMountSource(r, AppsMount, oldParts("rc22"))
			r.container().Labels["cirak.bridge"] = "someone-else"
		}, workspace.ReasonWorkBody},
		{"an old difference in a container of another workspace", func(r *execRig) {
			setMountSource(r, AppsMount, oldParts("rc22"))
			r.container().Labels["cirak.workspace"] = string(wsB)
		}, workspace.ReasonWorkBody},
	}
	for _, c := range cases {
		r := pinned(t)
		c.mut(r)
		if got := refusalOf(t, r); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// A container of the current body is not "old", and a read workspace is untouched by any of this.
func TestACurrentContainerIsNotOldAndCarriesItsBodyRevision(t *testing.T) {
	r := newWorkRig(t, "work")
	if _, err := r.p.ClaudeSpawner(wsA); err != nil {
		t.Fatalf("a current container is refused: %v", err)
	}
	if got := r.container().Labels["cirak.body"]; got != "2" {
		t.Errorf("the body revision label is %q, want 2", got)
	}
}

// The container names the parts it was made with: with a stable parts path (ADR-038 A15 section 5) the path would no longer say it, and a container must never run parts that the
// current pin did not verify.
func TestAContainerNamesThePartsItWasMadeWith(t *testing.T) {
	r := newWorkRig(t, "work")
	want := digestOf(t, goodTree())
	if got := r.container().Labels["cirak.parts"]; got != want {
		t.Errorf("the parts label is %q, want the template's pin %q", got, want)
	}
}
