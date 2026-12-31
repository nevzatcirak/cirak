package docker

import (
	"context"
	"errors"
	"strings"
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
		// FIX-2785 P2-1: rc.29 and earlier made the container without COREPACK_NPM_REGISTRY and NODE_USE_ENV_PROXY (PACKAGE-MANAGER); both names absent, nothing else, is that release's body
		{"the environment of before PACKAGE-MANAGER (neither corepack's registry nor Node's proxy switch)", func(r *execRig) { rigDropEnv(r, "COREPACK_NPM_REGISTRY"); rigDropEnv(r, "NODE_USE_ENV_PROXY") }, reasonOld},
		{"that environment AND its old parts folder", func(r *execRig) {
			rigDropEnv(r, "COREPACK_NPM_REGISTRY")
			rigDropEnv(r, "NODE_USE_ENV_PROXY")
			setMountSource(r, AppsMount, oldParts("rc29"))
		}, reasonOld},
		{"that environment AND a capability added", func(r *execRig) {
			rigDropEnv(r, "COREPACK_NPM_REGISTRY")
			rigDropEnv(r, "NODE_USE_ENV_PROXY")
			hostCfg(r.container())["CapAdd"] = []any{"SYS_ADMIN"}
		}, workspace.ReasonWorkBody},
		// FIX-2785 N1 (A's #2932): exactly ONE of the two names absent is somebody's change, never the old release's. Both orders are rows. (The mutants "&& to ||" and "one term dropped" of madeByAnotherRelease
		// are equivalent while cacheBodyIsPinned refuses a name twice, as it does: the entries added are then a second copy of the one that is there. The rows hold against a version that adds only the missing one.)
		{"only the proxy switch absent (somebody removed it)", func(r *execRig) { rigDropEnv(r, "NODE_USE_ENV_PROXY") }, workspace.ReasonWorkBody},
		{"only corepack's registry absent (somebody removed it)", func(r *execRig) { rigDropEnv(r, "COREPACK_NPM_REGISTRY") }, workspace.ReasonWorkBody},
		{"both names absent and another registry set for corepack", func(r *execRig) {
			rigDropEnv(r, "NODE_USE_ENV_PROXY")
			rigSetEnv(r, "COREPACK_NPM_REGISTRY", "https://evil.example")
		}, workspace.ReasonWorkBody},
		{"both names absent in a container of another Bridge", func(r *execRig) {
			rigDropEnv(r, "COREPACK_NPM_REGISTRY")
			rigDropEnv(r, "NODE_USE_ENV_PROXY")
			r.container().Labels["cirak.bridge"] = "someone-else"
		}, workspace.ReasonWorkBody},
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
		// P1-1 of #2043 (task #2051): rc.22 made a work container with Memory and no MemorySwap, which a daemon that accounts swap stores as 2 x Memory. That value, with the Memory the limits in
		// force say, is a difference of an earlier release (alone, too); any other swap, or a changed Memory, is somebody else's change.
		{"the swap rc.22 left (2 x memory) and nothing else", func(r *execRig) { setSwap(r, 2) }, reasonOld},
		{"the swap rc.22 left AND its old parts folder", func(r *execRig) {
			setSwap(r, 2)
			setMountSource(r, AppsMount, oldParts("rc22"))
		}, reasonOld},
		{"the swap rc.22 left AND a capability added", func(r *execRig) {
			setSwap(r, 2)
			hostCfg(r.container())["CapAdd"] = []any{"SYS_ADMIN"}
		}, workspace.ReasonWorkBody},
		{"a swap of 3 x memory", func(r *execRig) { setSwap(r, 3) }, workspace.ReasonWorkBody},
		{"a swap of 1.5 x memory", func(r *execRig) { setSwapMiB(r, 6144) }, workspace.ReasonWorkBody},
		{"no swap at all (-1) where swap is accounted", func(r *execRig) { hostCfg(r.container())["MemorySwap"] = float64(-1) }, workspace.ReasonWorkBody},
		{"2 x a memory that is not the limits in force", func(r *execRig) {
			hostCfg(r.container())["Memory"] = float64(int64(8192) << 20)
			hostCfg(r.container())["MemorySwap"] = float64(int64(16384) << 20)
		}, workspace.ReasonWorkBody},
		{"the memory of the limits in force, swap 2 x, CPUs changed", func(r *execRig) {
			setSwap(r, 2)
			hostCfg(r.container())["NanoCpus"] = float64(7_000_000_000)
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
	if got := r.container().Labels["cirak.body"]; got != "3" {
		t.Errorf("the body revision label is %q, want 3", got)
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

// rigDropEnv and rigSetEnv change the environment the fake daemon reports for the workspace's container.
func rigDropEnv(r *execRig, k string) {
	var out []any
	for _, kv := range strs(r.container().Body["Env"]) {
		if !strings.HasPrefix(kv, k+"=") {
			out = append(out, kv)
		}
	}
	r.container().Body["Env"] = out
}

func rigSetEnv(r *execRig, k, v string) {
	rigDropEnv(r, k)
	r.container().Body["Env"] = append(r.container().Body["Env"].([]any), k+"="+v)
}

// setSwap sets the container's MemorySwap to k times its Memory; setSwapMiB to a number of MiB.
func setSwap(r *execRig, k int) {
	h := hostCfg(r.container())
	h["MemorySwap"] = h["Memory"].(float64) * float64(k)
}

func setSwapMiB(r *execRig, mib int) {
	hostCfg(r.container())["MemorySwap"] = float64(int64(mib) << 20)
}

// FIX-2785 P2-1: a container of rc.29 (no corepack registry, no Node proxy switch) is re-made at its next start with the current environment, and the run works in it; before the fix it was
// "changed by somebody else" and the start refused it.
func TestAContainerWithOnlyTheEnvironmentOfBeforePackageManagerIsRemadeAtItsNextStart(t *testing.T) {
	r := newWorkRig(t, "work")
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	rigDropEnv(r, "COREPACK_NPM_REGISTRY")
	rigDropEnv(r, "NODE_USE_ENV_PROXY")
	n := len(r.d.Requests())
	if err := r.p.Start(context.Background(), wsA); err != nil {
		t.Fatalf("the container of the previous release is refused at its start: %v", err)
	}
	made := false
	for _, s := range r.since(n) {
		made = made || strings.Contains(s, "containers/create")
	}
	if !made {
		t.Errorf("no container was made: %q", r.since(n))
	}
	env := strings.Join(strs(r.container().Body["Env"]), "\n")
	if !strings.Contains(env, "COREPACK_NPM_REGISTRY=https://registry.npmjs.org") || !strings.Contains(env, "NODE_USE_ENV_PROXY=1") {
		t.Errorf("the re-made container lacks the new environment:\n%s", env)
	}
	if _, err := r.p.ClaudeSpawner(wsA); err != nil {
		t.Errorf("the re-made container is refused: %v", err)
	}
}

// P1-1 of #2043: a container whose only difference is rc.22's swap is re-made at the next start, with the swap THIS host stores (the memory where swap is accounted, -1 where it is not), and
// the run works in it; nothing else of it changes.
func TestAContainerWithOnlyTheSwapOfRc22IsRemadeWithTheSwapOfTheHost(t *testing.T) {
	for _, noSwap := range []bool{false, true} {
		r := newWorkRig(t, "work")
		mem := hostCfg(r.container())["Memory"].(float64)
		if noSwap {
			r.d.NoSwapLimit = true
			r.p.mu.Lock()
			r.p.ok = false
			r.p.mu.Unlock()
		}
		if err := r.p.Stop(context.Background(), wsA); err != nil {
			t.Fatal(err)
		}
		setSwap(r, 2)
		n := len(r.d.Requests())
		if err := r.p.Start(context.Background(), wsA); err != nil {
			t.Fatalf("noSwap=%v: %v", noSwap, err)
		}
		want := mem
		if noSwap {
			want = -1
		}
		if got := hostCfg(r.container())["MemorySwap"]; got != want {
			t.Errorf("noSwap=%v: the re-made container's swap is %v, want %v", noSwap, got, want)
		}
		made := false
		for _, s := range r.since(n) {
			made = made || strings.Contains(s, "containers/create")
		}
		if !made {
			t.Errorf("noSwap=%v: no container was made: %q", noSwap, r.since(n))
		}
		if _, err := r.p.ClaudeSpawner(wsA); err != nil {
			t.Errorf("noSwap=%v: the re-made container is refused: %v", noSwap, err)
		}
	}
	// somebody else's swap is never undone: the start refuses and makes nothing
	r := newWorkRig(t, "work")
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	setSwap(r, 3)
	n := len(r.d.Requests())
	if err := r.p.Start(context.Background(), wsA); err != nil {
		t.Logf("start: %v", err)
	}
	for _, s := range r.since(n) {
		if strings.Contains(s, "containers/create") {
			t.Errorf("a container with a swap of 3 x memory was replaced: %q", s)
		}
	}
}
