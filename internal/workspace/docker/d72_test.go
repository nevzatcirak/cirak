package docker

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Task #1202: D72 item 3, the four roll-up DESIGN-QUESTIONs of #1177 as the maintainer decided them (G1, G2, R1, N3).

// G1 (#1164): SecretInside refuses a secret path inside the container-writable work/ and claude/: a link planted there could make the daemon bind another file.
func TestSecretInsideRefusesAPathInTheContainerWritableDirectories(t *testing.T) {
	dir := state + "/" + string(wsA) + "/"
	for name, c := range map[string]struct {
		path string
		ok   bool
	}{
		"the password file":               {dir + "opencode.password", true},
		"a file in opencode/":             {dir + "opencode/x", true},
		"a name that starts with work":    {dir + "work.password", true},
		"a name that starts with claude":  {dir + "claude.password", true},
		"a longer directory name":         {dir + "workspace/x", true},
		"another longer directory name":   {dir + "claudecode/x", true},
		"a file in work/":                 {dir + "work/x", false},
		"a file deep in work/":            {dir + "work/a/b/c", false},
		"the pinned settings file":        {dir + "claude/settings.json", false},
		"a file in claude/":               {dir + "claude/x", false},
		"work itself":                     {dir + "work", false},
		"claude itself":                   {dir + "claude", false},
		"the password file of another id": {state + "/" + string(wsB) + "/opencode.password", false},
	} {
		if got := SecretInside(state, wsA, c.path); got != c.ok {
			t.Errorf("%s: SecretInside(%q) = %v, want %v", name, c.path, got, c.ok)
		}
	}
}

func TestACreateWhoseSecretIsInTheContainerWritableDirectoriesIsRefused(t *testing.T) {
	for _, sub := range []string{"work/x", "claude/x", "claude/settings.json", "work/a/b"} {
		src := state + "/" + string(wsA) + "/" + sub
		r := newRig(t, func(c *Config) { c.SecretPath = func(workspace.ID) (string, bool) { return src, true } })
		_, err := r.p.Create(context.Background(), spec)
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonOwnership)
		if r.d.Count("POST", "/containers/create") != 0 || r.d.Count("POST", "/networks/create") != 0 || len(r.st.recs) != 0 {
			t.Errorf("%s: something was made", sub)
		}
	}
}

// G2 (#1164): a nameless orphan is reported by its container's name, and that name can have the shape of a workspace ID. It is validated: a name that looks like an ID is
// never reported as one (List would show two entries with one ID, and a caller that trusts the shape would treat the orphan as the workspace).
func TestANamelessOrphanThatLooksLikeAWorkspaceIDIsNotReportedAsOne(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	look := string(wsA) // the real workspace's own ID, as a container's name
	r.d.Plant(look, "not-a-workspace-id", bridg, "running")
	other := "ws_zzzzzzzzzzzzzzzzzzzzzzzzzz" // an ID-shaped name that belongs to no record
	r.d.Plant(other, "", bridg, "exited")
	// an egress proxy with no record is reported by its name too (the other branch): its name can look like an ID as well
	third := "ws_yyyyyyyyyyyyyyyyyyyyyyyyyy"
	r.d.PlantProxy(third, "ws_xxxxxxxxxxxxxxxxxxxxxxxxxx", bridg, "running")
	got, err := r.p.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[workspace.ID]int{}
	orphans := 0
	for _, w := range got {
		seen[w.ID]++
		if w.Orphaned && strings.Contains(string(w.ID), "ws_") {
			orphans++
			if workspace.ValidID(string(w.ID)) {
				t.Errorf("a nameless orphan is reported with a valid workspace ID: %+v", w)
			}
			if !strings.Contains(string(w.ID), look[3:]) && !strings.Contains(string(w.ID), other[3:]) && !strings.Contains(string(w.ID), third[3:]) {
				t.Errorf("the orphan's name is lost: %+v", w)
			}
		}
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("the ID %q is listed %d times: %+v", id, n, got)
		}
	}
	if orphans != 3 {
		t.Errorf("all three look-alikes must be reported as orphans, got %d: %+v", orphans, got)
	}
	// the real workspace is still the one entry that has the ID
	if w, ok := byID(got)[wsA]; !ok || w.Orphaned {
		t.Errorf("the workspace itself: %+v", w)
	}
	// nothing was touched
	if r.d.Count("DELETE", "") != 0 || r.d.Count("POST", "/stop") != 0 {
		t.Fatal("an orphan was touched")
	}
}

func byID(l []workspace.Workspace) map[workspace.ID]workspace.Workspace {
	m := map[workspace.ID]workspace.Workspace{}
	for _, w := range l {
		m[w.ID] = w
	}
	return m
}

// R1 (#1172): between OpenCode's inspect and ensureForwarder a Stop can run; the late forwarder opens for a stopped workspace. Kept fail-closed (D72), and pinned: the call
// answers with an endpoint, the forwarder's dial fails (its upstream is the stopped workspace's), nothing passes, and the next Stop closes the stray forwarder.
func TestAForwarderOpenedAfterTheStopRaceIsFailClosedAndTheNextStopClosesIt(t *testing.T) {
	ctx := context.Background()
	var r *ocRig
	stopped := false
	r = newOCRig(t, func(_ *Config, oc *OpenCodeConfig) {
		oc.Upstream = func(context.Context, workspace.ID) (net.Conn, error) {
			if stopped {
				return nil, errors.New("the workspace is stopped") // a dial to a stopped container never connects
			}
			a, b := net.Pipe()
			_ = b.Close()
			return a, nil
		}
	})
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	// the inspect of OpenCode reads "running"; before it is answered the workspace is stopped (a whole Stop), so the answer is stale
	fired := false
	r.d.AfterInspect = func() {
		if fired {
			return
		}
		fired = true
		r.d.AfterInspect = nil
		if err := r.p.Stop(ctx, wsA); err != nil {
			t.Errorf("the interleaved Stop: %v", err)
		}
		stopped = true
	}
	ep, err := r.p.OpenCode(ctx, wsA)
	if !fired {
		t.Fatal("the race did not happen")
	}
	if err != nil || ep.URL == "" {
		t.Fatalf("the call that raced the Stop: %+v %v", ep, err)
	}
	r.mu.Lock()
	n, dial := len(r.fwds), r.dials_[len(r.dials_)-1]
	last := r.fwds[n-1]
	r.mu.Unlock()
	if last.isClosed() {
		t.Fatal("the late forwarder is closed by itself: the race did not open one")
	}
	// fail closed: the way in is open, but a connection through it reaches nothing
	if c, err := dial(ctx); err == nil || c != nil {
		t.Fatalf("a dial through the late forwarder of a stopped workspace connected: %v", err)
	}
	if got := r.p.RefusedCalls(); got != 0 {
		t.Errorf("the allowlist refused %d calls", got)
	}
	// the next Stop (the manager's, an operator's) closes the stray forwarder
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if !last.isClosed() {
		t.Fatal("the next Stop left the stray forwarder open")
	}
}

// N3 (#1174): Wait holds the child's lock while it asks the daemon and the witness, so Signal and GroupEmpty wait for them. D72: Wait releases the lock before the call.
func TestWaitDoesNotHoldTheChildsLockWhileItAsksTheWitness(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	r := newExecRig(t, func(c *Config) {
		c.ClaudeReapWitness = func(context.Context, workspace.ID) (bool, error) {
			once.Do(func() { close(entered) })
			<-release
			return true, nil
		}
	})
	c, err := r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.WriteStdin([]byte("hi"))
	_ = c.CloseStdin()
	waited := make(chan runner.Exit, 1)
	go func() {
		_, _ = io.Copy(io.Discard, c.Stdout())
		waited <- c.Wait()
	}()
	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the witness was never asked")
	}
	// a concurrent call is not blocked by a slow witness
	calls := map[string]func(){
		"GroupEmpty": func() {
			if empty, _ := c.GroupEmpty(); empty {
				t.Error("GroupEmpty is true before the proof ended")
			}
		},
		"Signal": func() { _ = c.Signal(runner.SigTerm) },
	}
	for name, f := range calls {
		done := make(chan struct{})
		go func() { f(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Errorf("%s is blocked while the witness is asked", name)
		}
	}
	// a second Wait is the same answer as the first, not a guess made meanwhile
	second := make(chan runner.Exit, 1)
	go func() { second <- c.Wait() }()
	select {
	case x := <-second:
		t.Errorf("a second Wait answered before the proof ended: %+v", x)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	x1, x2 := <-waited, <-second
	if x1.Unknown || x1 != x2 {
		t.Fatalf("the two Waits: %+v and %+v", x1, x2)
	}
	if empty, _ := c.GroupEmpty(); !empty {
		t.Fatal("the proof did not release the group")
	}
}
