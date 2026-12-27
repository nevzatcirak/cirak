package runner

import (
	"context"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// START-23-2 (task #2109, review #2104 P2-1): a message to a stopped workspace answers with the execution at once; the start of the workspace goes on in the background, the execution
// says "submitting" meanwhile, an interrupt gives the start up, and a refusal of the start is the execution's own closed word and sentence.

// slowStart is a container Spawner whose Start (the autostart of a stopped workspace) takes as long as the test lets it, and gives up when the run's Ctx ends.
type slowStart struct {
	*containerSpawner
	entered chan struct{}
	release chan struct{}
	mu      sync.Mutex
	ctxSeen context.Context
	gaveUp  bool
}

func (s *slowStart) Start(sp Spec) (Child, error) {
	s.mu.Lock()
	s.ctxSeen = sp.Ctx
	s.mu.Unlock()
	close(s.entered)
	var done <-chan struct{}
	if sp.Ctx != nil {
		done = sp.Ctx.Done()
	}
	select {
	case <-s.release:
		return s.containerSpawner.Start(sp)
	case <-done:
		s.mu.Lock()
		s.gaveUp = true
		s.mu.Unlock()
		return nil, sp.Ctx.Err()
	}
}

func slowHarness(t *testing.T) (*dynHarness, *slowStart, string) {
	t.Helper()
	h, cs, sub := containerHarness(t, nil)
	ss := &slowStart{containerSpawner: cs, entered: make(chan struct{}), release: make(chan struct{})}
	h.ex.cfg.Spawner = ss
	return h, ss, sub
}

func TestASendAnswersAtOnceWhileTheWorkspaceIsStillStarting(t *testing.T) {
	h, ss, sub := slowHarness(t)
	x, _, err := h.send(rootUUID, "hello", "key-start-0000001")
	if err != nil {
		t.Fatalf("the send was refused: %v", err)
	}
	if x.State != "submitting" {
		t.Errorf("the execution says %q while the workspace starts, want submitting", x.State)
	}
	select {
	case <-ss.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the start never began")
	}
	if got, _ := h.ex.Get(x.ID); got.State != "submitting" || got.Ended != nil {
		t.Errorf("during the start the status is %q (ended %v)", got.State, got.Ended)
	}
	close(ss.release)
	finishWith(h, sub, initFor(rootUUID, "/work/sub"))
	if done := h.wait(x.ID); done.State == "submitting" {
		t.Errorf("after the start the run did not go on: %q", done.State)
	}
}

func TestAnInterruptDuringTheStartGivesTheStartUp(t *testing.T) {
	h, ss, _ := slowHarness(t)
	x, _, err := h.send(rootUUID, "hello", "key-start-0000002")
	if err != nil {
		t.Fatal(err)
	}
	<-ss.entered
	ss.mu.Lock()
	ctx := ss.ctxSeen
	ss.mu.Unlock()
	if ctx == nil {
		t.Fatal("the Spawner was given no context to give the start up with")
	}
	if ctx.Err() != nil {
		t.Fatal("the start's context was over before any interrupt")
	}
	if _, err := h.ex.Interrupt(x.ID); err != nil {
		t.Fatal(err)
	}
	done := h.wait(x.ID)
	ss.mu.Lock()
	gaveUp := ss.gaveUp
	ss.mu.Unlock()
	if !gaveUp {
		t.Error("the interrupt did not reach the start")
	}
	// nothing was sent and no child existed: the definite "failed before submission", never a run that is left submitting or an unknown outcome
	if done.State != "failed" {
		t.Errorf("the interrupted run is %q", done.State)
	}
	if ss.containerSpawner.fakeSpawner.count() != 0 {
		t.Error("a child was started after the interrupt")
	}
}

func TestAClosedExecutorGivesTheStartUpToo(t *testing.T) {
	h, ss, _ := slowHarness(t)
	x, _, err := h.send(rootUUID, "hello", "key-start-0000003")
	if err != nil {
		t.Fatal(err)
	}
	<-ss.entered
	go h.ex.Close()
	h.wait(x.ID)
	ss.mu.Lock()
	gaveUp := ss.gaveUp
	ss.mu.Unlock()
	if !gaveUp {
		t.Error("closing the Bridge did not reach the start")
	}
}

func TestARefusalOfTheStartIsTheExecutionsClosedWordAndSentence(t *testing.T) {
	h, cs, _ := containerHarness(t, nil)
	cs.fakeSpawner.failure = refusedStart{"workspace_work_old"}
	x, _, err := h.send(rootUUID, "hello", "key-start-0000004")
	if err != nil {
		t.Fatalf("the send was refused before the start: %v", err)
	}
	done := h.wait(x.ID)
	if done.State != "failed" || done.Error == "" {
		t.Fatalf("%q %q", done.State, done.Error)
	}
	if want := StartRefusalText("workspace_work_old"); done.Error != want && !contains(done.Error, want) {
		t.Errorf("the execution says %q, want the word and sentence %q", done.Error, want)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// ---- START-23-2 item 1 (review #2103 P3-1): the container's own preflight, which may start a stopped workspace, is the LAST refusal of a run

func TestARunRefusedForAnotherReasonNeverReachesTheContainersPreflight(t *testing.T) {
	cases := []struct {
		name string
		mod  func(h *dynHarness, cs *containerSpawner)
	}{
		{"the directory overlaps the deny list", func(h *dynHarness, cs *containerSpawner) {
			h.ex.cfg.SingleUser.Deny = []string{cs.prefix}
		}},
		{"the transcript is not in the workspaces claude directory", func(h *dynHarness, cs *containerSpawner) {
			cs.claude = filepath.Join(filepath.Dir(cs.claude), "elsewhere") // the admitted transcript is not under the workspace's claude directory
		}},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, cs, _ := containerHarness(t, nil)
			c.mod(h, cs)
			_, _, err := h.send(rootUUID, "hello", fmt.Sprintf("key-last-%08d", i))
			if errCode(err) != "FORBIDDEN" {
				t.Fatalf("the run was not refused: %v", err)
			}
			if n := cs.calls.Load(); n != 0 {
				t.Errorf("the container's preflight ran %d times for a run that is refused anyway", n)
			}
		})
	}
}

func TestACreateRefusedForAnotherReasonNeverReachesTheContainersPreflight(t *testing.T) {
	h := newCreateHarness(t, newUUID1)
	dir := filepath.Join(h.w.root, "secret", "w1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	h.ex.cfg.SingleUser.Deny = []string{filepath.Join(h.w.root, "secret")} // the directory overlaps a protected path
	cs := &containerSpawner{fakeSpawner: h.sp, prefix: h.w.root, claude: filepath.Join(h.w.root, ".claude-ctr"), state: h.w.root}
	h.ex.cfg.Spawner = cs
	o := await(t, h.start(dir))
	if errCode(o.err) != "FORBIDDEN" || !contains(o.err.Error(), "protected") {
		t.Fatalf("the create was not refused for the deny list: %v", o.err)
	}
	if n := cs.calls.Load(); n != 0 {
		t.Errorf("the container's preflight ran %d times for a create that is refused anyway", n)
	}
}

// a container the Spawner cannot map is refused with the reason the Spawner gives (its check starts nothing and waits for nothing), never the generic sentence
func TestARunOrCreateThatCannotBeMappedIsToldTheSpawnersClosedWord(t *testing.T) {
	h, cs, _ := containerHarness(t, refusedStart{"workspace_work_old"})
	cs.claude = "" // no view
	_, _, err := h.send(rootUUID, "hello", "key-unmap-0000001")
	if errCode(err) != "FORBIDDEN" || err == nil || !contains(err.Error(), StartRefusalText("workspace_work_old")) {
		t.Errorf("the run: %v", err)
	}
	c := newCreateHarness(t, newUUID1)
	dir := filepath.Join(c.w.root, "w1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	c.ex.cfg.Spawner = &containerSpawner{fakeSpawner: c.sp, prefix: c.w.root, err: refusedStart{"workspace_work_old"}}
	o := await(t, c.start(dir))
	if errCode(o.err) != "FORBIDDEN" || o.err == nil || !contains(o.err.Error(), StartRefusalText("workspace_work_old")) {
		t.Errorf("the create: %v", o.err)
	}
	// without a word the refusal stays the mapping one
	h2, cs2, _ := containerHarness(t, nil)
	cs2.claude = ""
	if _, _, err := h2.send(rootUUID, "hello", "key-unmap-0000002"); err == nil || !contains(err.Error(), "could not be mapped") {
		t.Errorf("a container that cannot be mapped and has no word: %v", err)
	}
}

func TestARunThatPassesEveryOtherCheckStillMeetsTheContainersPreflightOnce(t *testing.T) {
	h, cs, sub := containerHarness(t, nil)
	x, _, err := h.send(rootUUID, "hello", "key-last-1000000")
	if err != nil {
		t.Fatal(err)
	}
	finishWith(h, sub, initFor(rootUUID, "/work/sub"))
	h.wait(x.ID)
	if n := cs.calls.Load(); n != 1 {
		t.Errorf("the container's preflight ran %d times, want 1", n)
	}
}

func TestTheStartContextIsOverForARunInterruptedOrClosedBeforeItsStartAndEndsWithTheRun(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(r *run)
	}{{"interrupted", func(r *run) { r.pendingInt = true }}, {"closed", func(r *run) { r.shut = true }}} {
		r := &run{}
		c.set(r)
		if r.startContext().Err() == nil {
			t.Errorf("a run %s before its start has a live start context", c.name)
		}
	}
	live := &run{}
	if live.startContext().Err() != nil {
		t.Error("a run nobody interrupted has a start context that is over")
	}
	h, ss, sub := slowHarness(t)
	x, _, err := h.send(rootUUID, "hello", "key-start-0000009")
	if err != nil {
		t.Fatal(err)
	}
	<-ss.entered
	close(ss.release)
	finishWith(h, sub, initFor(rootUUID, "/work/sub"))
	h.wait(x.ID)
	ss.mu.Lock()
	ctx := ss.ctxSeen
	ss.mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for ctx.Err() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if ctx.Err() == nil {
		t.Error("the start context outlives its run")
	}
}

// ---- START-23-2: a STOPPED workspace's view is Pending (its rights are known once it runs); the run's own background start completes it

// pendingSpawner is a container Spawner whose workspace is stopped: its view is Pending, and StartContainer (its start) takes as long as the test lets it.
type pendingSpawner struct {
	*containerSpawner
	entered chan struct{}
	release chan struct{}
	rights  string
	err     error
	mu      sync.Mutex
	ctx     context.Context
}

func (p *pendingSpawner) ContainerView(dir string) (ContainerView, bool) {
	v, ok := p.containerSpawner.ContainerView(dir)
	v.Pending = ok
	return v, ok
}

func (p *pendingSpawner) StartContainer(ctx context.Context, dir string) (ContainerView, error) {
	p.mu.Lock()
	p.ctx = ctx
	p.mu.Unlock()
	close(p.entered)
	select {
	case <-p.release:
	case <-ctx.Done():
		return ContainerView{}, ctx.Err()
	}
	if p.err != nil {
		return ContainerView{}, p.err
	}
	v, _ := p.containerSpawner.ContainerView(dir)
	v.Rights = p.rights
	return v, nil
}

func pendingHarness(t *testing.T, rights string, err error) (*dynHarness, *pendingSpawner, string) {
	t.Helper()
	h, cs, sub := containerHarness(t, nil)
	ps := &pendingSpawner{containerSpawner: cs, entered: make(chan struct{}), release: make(chan struct{}), rights: rights, err: err}
	h.ex.cfg.Spawner = ps
	return h, ps, sub
}

func TestARunInAStoppedWorkspaceIsAnsweredAtOnceAndIsBuiltFromTheWholeViewAfterTheStart(t *testing.T) {
	h, ps, sub := pendingHarness(t, RightsWork, nil)
	x, _, err := h.send(rootUUID, "hello", "key-pend-00000001")
	if err != nil {
		t.Fatalf("the send was refused: %v", err)
	}
	if x.State != "submitting" {
		t.Errorf("the execution says %q while the workspace starts", x.State)
	}
	<-ps.entered
	if n := ps.fakeSpawner.count(); n != 0 {
		t.Fatalf("a child was started before the workspace was (%d)", n)
	}
	close(ps.release)
	deadline := time.Now().Add(3 * time.Second)
	for ps.fakeSpawner.count() == 0 && time.Now().Before(deadline) { // the child exists once the start is over
		time.Sleep(2 * time.Millisecond)
	}
	ps.fakeSpawner.mu.Lock()
	argv := ps.fakeSpawner.specs[0].Argv
	ps.fakeSpawner.mu.Unlock()
	if !claudecode.IsWorkArgv(argv) {
		t.Errorf("the work rights of the started workspace did not reach the argv: %v", argv)
	}
	// and the machine that checks the init event is the work machine (work tools, bypassPermissions (D153)), not the read-only one the run was built with before its workspace ran
	c := ps.fakeSpawner.child(t, sub)
	c.emit(workInit(rootUUID, "/work/sub", "bypassPermissions"))
	c.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":2,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
	c.finish(Exit{Code: 0})
	if y := h.wait(x.ID); y.State != "completed" {
		t.Errorf("the run of a started work workspace ended %q %q", y.State, y.Error)
	}
}

func TestAnInterruptDuringTheStartOfAStoppedWorkspaceGivesItUpAndStartsNoChild(t *testing.T) {
	h, ps, _ := pendingHarness(t, RightsRead, nil)
	x, _, err := h.send(rootUUID, "hello", "key-pend-00000002")
	if err != nil {
		t.Fatal(err)
	}
	<-ps.entered
	if _, err := h.ex.Interrupt(x.ID); err != nil {
		t.Fatal(err)
	}
	done := h.wait(x.ID)
	if done.State != "failed" {
		t.Errorf("the interrupted run is %q", done.State)
	}
	if n := ps.fakeSpawner.count(); n != 0 {
		t.Errorf("%d children were started after the interrupt", n)
	}
}

func TestARefusalOfTheStartOfAStoppedWorkspaceIsTheRunsClosedWordAndSentence(t *testing.T) {
	h, ps, _ := pendingHarness(t, RightsRead, refusedStart{"workspace_work_old"})
	x, _, err := h.send(rootUUID, "hello", "key-pend-00000003")
	if err != nil {
		t.Fatal(err)
	}
	close(ps.release)
	done := h.wait(x.ID)
	if want := StartRefusalText("workspace_work_old"); done.State != "failed" || !contains(done.Error, want) {
		t.Errorf("the run is %q %q, want the word and sentence %q", done.State, done.Error, want)
	}
	if n := ps.fakeSpawner.count(); n != 0 {
		t.Errorf("%d children were started", n)
	}
}

func TestACreateInAStoppedWorkspaceTellsTheRightsOfTheStartedWorkspace(t *testing.T) {
	h := newCreateHarness(t, newUUID1)
	dir := filepath.Join(h.w.root, "w1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cs := &containerSpawner{fakeSpawner: h.sp, prefix: h.w.root, claude: filepath.Join(h.w.root, ".claude-ctr"), state: h.w.root}
	ps := &pendingSpawner{containerSpawner: cs, entered: make(chan struct{}), release: make(chan struct{}), rights: RightsWork}
	close(ps.release)
	h.ex.cfg.Spawner = ps
	ch := h.start(dir)
	c := h.sp.child(t, dir)
	c.emit(bootstrapInit(newUUID1, "/work/w1"))
	c.finish(Exit{Code: 0})
	o := await(t, ch)
	if o.res.Rights != RightsWork {
		t.Errorf("the create in a started work workspace says rights %q (err %v)", o.res.Rights, o.err)
	}
}
