package runner

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
)

// D97 item 2 (task #1585): a run that the Spawner sends into a container is not checked against host files it does not use. The host command check (the wrapper or the
// single-user command file) is replaced by the Spawner's own preflight of what the container gets; every other check stays; a host run is unchanged.

type containerSpawner struct {
	*fakeSpawner
	prefix string
	err    error
	calls  atomic.Int32
	// claude and state, when set, make it a ContainerMapper (WIRE-1e-2): the container view of its runs and the tree of the workspaces
	claude, state string
}

func (c *containerSpawner) ContainerView(dir string) (ContainerView, bool) {
	if c.claude == "" || dir != c.prefix && !strings.HasPrefix(dir, c.prefix+"/") {
		return ContainerView{}, false
	}
	return ContainerView{Dir: "/work" + strings.TrimPrefix(dir, c.prefix), ClaudeHost: c.claude}, true
}

func (c *containerSpawner) Inside(p string) bool {
	return c.state != "" && (p == c.state || strings.HasPrefix(p, c.state+"/"))
}

func (c *containerSpawner) ContainerPreflight(dir string) (func() error, bool) {
	if dir != c.prefix && !strings.HasPrefix(dir, c.prefix+"/") {
		return nil, false
	}
	return func() error { c.calls.Add(1); return c.err }, true
}

// containerHarness is a workspace's session (WIRE-1e-2: a container run resumes its own workspace's transcript) behind a Spawner that sends the work directory's runs into a
// container.
func containerHarness(t *testing.T, err error) (*dynHarness, *containerSpawner, string) {
	t.Helper()
	h, _, w := wsHarness(t, nil)
	sub, _ := w.wsSession(t, "sub", rootUUID)
	cs := &containerSpawner{fakeSpawner: h.sp, prefix: w.work, err: err, claude: w.claude, state: w.state}
	h.ex.cfg.Spawner = cs
	return h, cs, sub
}

func TestAContainerRunIsCheckedByItsOwnPreflightNotByTheHostCommandFile(t *testing.T) {
	h, cs, sub := containerHarness(t, nil)
	h.ex.cfg.FS.(*rootFS).breakIt() // the host command file is gone: a container run does not use it
	x, _, err := h.send(rootUUID, "hello", "key-ctr-00000001")
	if err != nil {
		t.Fatalf("a container run was refused on a host file it does not use: %v", err)
	}
	if n := cs.calls.Load(); n != 1 {
		t.Fatalf("the container preflight ran %d times, want 1", n)
	}
	finishWith(h, sub, initFor(rootUUID, "/work/sub"))
	h.wait(x.ID)
}

func TestARefusedContainerPreflightStartsNoChild(t *testing.T) {
	h, cs, _ := containerHarness(t, errors.New("docker: apps_volume"))
	_, _, err := h.send(rootUUID, "hello", "key-ctr-00000002")
	if err == nil || !strings.Contains(err.Error(), "FORBIDDEN") {
		t.Fatalf("a refused container preflight: %v", err)
	}
	if cs.calls.Load() != 1 {
		t.Fatalf("the container preflight ran %d times", cs.calls.Load())
	}
	h.sp.mu.Lock()
	n := len(h.sp.specs)
	h.sp.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d children were started", n)
	}
}

// A host run keeps the host command check: the Spawner answers "not mine" and the broken command file refuses the run, as before.
func TestAHostRunStillChecksTheHostCommandFile(t *testing.T) {
	h, cs, _ := containerHarness(t, nil)
	cs.prefix = "/nowhere"
	h.ex.cfg.FS.(*rootFS).breakIt()
	if _, _, err := h.send(rootUUID, "hello", "key-ctr-00000003"); err == nil {
		t.Fatal("a host run started with its command file gone")
	}
	if cs.calls.Load() != 0 {
		t.Fatal("the container preflight ran for a host run")
	}
}

// The config half of the command check stays for a container run: a single-user configuration whose child HOME is not the caller's still refuses.
func TestAContainerRunKeepsTheConfigurationChecks(t *testing.T) {
	h, cs, _ := containerHarness(t, nil)
	h.ex.cfg.Env.Home = "/somewhere/else"
	if _, _, err := h.send(rootUUID, "hello", "key-ctr-00000004"); err == nil {
		t.Fatal("a container run started with an inconsistent single-user configuration")
	}
	if cs.calls.Load() != 0 {
		t.Fatal("the container preflight ran before the configuration checks")
	}
}
