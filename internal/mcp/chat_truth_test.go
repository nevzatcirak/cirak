package mcp

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/security"
)

// CHAT-TRUTH (task #2750, D219 (2) (3)).

// waitClaude is a fakeClaude that can say when a run has ended: Wait blocks on the run's own end channel, never on a read of its state.
type waitClaude struct {
	*fakeClaude
	mu      sync.Mutex
	ends    map[string]chan struct{}
	waiting chan struct{} // receives once for every Wait that has started
}

func newWaitClaude() *waitClaude {
	return &waitClaude{fakeClaude: newFakeClaude(), ends: map[string]chan struct{}{}, waiting: make(chan struct{}, 16)}
}

func (w *waitClaude) end(id string) chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ends[id] == nil {
		w.ends[id] = make(chan struct{})
	}
	return w.ends[id]
}

func (w *waitClaude) Wait(ctx context.Context, id string) (execution.Execution, error) {
	ch := w.end(id)
	w.waiting <- struct{}{}
	select {
	case <-ch:
		return w.fakeClaude.Get(id)
	case <-ctx.Done():
		x, _ := w.fakeClaude.Get(id)
		return x, ctx.Err()
	}
}

// finish ends the run: its state first, then the end channel (the order the executor keeps: the view is final when done closes).
func (w *waitClaude) finish(id, state string) {
	w.fakeClaude.endExec(id, state)
	close(w.end(id))
}

func waitEnv(t *testing.T) (*Server, *waitClaude, string) {
	t.Helper()
	pol, err := security.New([]string{t.TempDir()}, []string{"ses_none"})
	if err != nil {
		t.Fatal(err)
	}
	pol.Sessions[claudeGlobal] = true
	w := newWaitClaude()
	s := &Server{Claude: w, Policy: pol}
	x, _, err := w.Send(context.Background(), claudeGlobal, "p", "key-wait-1", "local", "")
	if err != nil {
		t.Fatal(err)
	}
	return s, w, x.ID
}

func TestWaitExecutionWakesAtTheEndOfAClaudeRun(t *testing.T) {
	s, w, id := waitEnv(t)
	type res struct {
		out any
		err error
	}
	done := make(chan res, 1)
	go func() {
		o, e := s.call(context.Background(), "wait_execution", args{ExecutionID: id, TimeoutS: 20})
		done <- res{o, e}
	}()
	<-w.waiting
	select {
	case r := <-done:
		t.Fatalf("the wait returned before the run ended: %+v", r)
	case <-time.After(150 * time.Millisecond):
	}
	started := time.Now()
	w.finish(id, "completed")
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	o := r.out.(WaitOutput)
	if o.Wait.Reason != execution.WaitTerminal || o.Execution.State != "completed" {
		t.Fatalf("got %+v", o)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatal("the wait did not wake at the run's end")
	}
}

func TestWaitExecutionOfAClaudeRunTimesOutWithItsState(t *testing.T) {
	s, _, id := waitEnv(t)
	o, e := s.call(context.Background(), "wait_execution", args{ExecutionID: id, TimeoutS: 1})
	if e != nil {
		t.Fatal(e)
	}
	got := o.(WaitOutput)
	if got.Wait.Reason != execution.WaitTimeout || got.Execution.State != "running" {
		t.Fatalf("a timeout is not completion: %+v", got)
	}
	if got.Wait.WaitedMS < 900 || got.Wait.WaitedMS > 3000 {
		t.Fatalf("waited %d ms for a 1 s budget", got.Wait.WaitedMS)
	}
}

func TestWaitExecutionOfAClaudeRunIsLevelTriggeredAndBusyWaitsAreRefused(t *testing.T) {
	s, w, id := waitEnv(t)
	// a run that already ended answers at once, as often as it is asked
	first := make(chan error, 1)
	go func() {
		_, e := s.call(context.Background(), "wait_execution", args{ExecutionID: id, TimeoutS: 20})
		first <- e
	}()
	<-w.waiting
	// one wait per execution: the second is BUSY_WAIT, retryable, and holds nothing
	_, e := s.call(context.Background(), "wait_execution", args{ExecutionID: id, TimeoutS: 20})
	if ee, ok := e.(*execution.Error); !ok || ee.Code != "BUSY_WAIT" || !ee.Retryable {
		t.Fatalf("a second wait on one run: %v", e)
	}
	w.finish(id, "failed")
	if e := <-first; e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 2; i++ {
		o, e := s.call(context.Background(), "wait_execution", args{ExecutionID: id, TimeoutS: 20, Until: "terminal"})
		if e != nil || o.(WaitOutput).Wait.Reason != execution.WaitTerminal || o.(WaitOutput).Execution.State != "failed" {
			t.Fatalf("ask %d: %+v %v", i, o, e)
		}
	}
	if len(s.claudeWaits) != 0 {
		t.Fatalf("slots still held: %v", s.claudeWaits)
	}
}

func TestWaitExecutionOfAClaudeRunHoldsAtMostMaxWaitsAtOnce(t *testing.T) {
	s, w, _ := waitEnv(t)
	for i := 0; i < execution.MaxWaits; i++ {
		if e := s.claudeWaitSlot("exec_" + string(rune('a'+i))); e != nil {
			t.Fatalf("slot %d: %v", i, e)
		}
	}
	if ee, ok := s.claudeWaitSlot("exec_z").(*execution.Error); !ok || ee.Code != "BUSY_WAIT" || !ee.Retryable {
		t.Fatalf("the fifth wait: %v", ee)
	}
	s.claudeWaitFree("exec_a")
	if e := s.claudeWaitSlot("exec_z"); e != nil {
		t.Fatalf("after one returned: %v", e)
	}
	_ = w
}

func TestWaitExecutionOfAClaudeRunAnswersTheSameWhenItIsAskedWrongly(t *testing.T) {
	s, _, id := waitEnv(t)
	if _, e := s.call(context.Background(), "wait_execution", args{ExecutionID: id, Until: "forever"}); e == nil || !strings.Contains(e.Error(), "until") {
		t.Fatalf("a bad until: %v", e)
	}
	// an unauthorized session is refused BEFORE any wait
	delete(s.Policy.Sessions, claudeGlobal)
	started := time.Now()
	if _, e := s.call(context.Background(), "wait_execution", args{ExecutionID: id, TimeoutS: 20}); e == nil {
		t.Fatal("an execution of a session that is not allowed was waited on")
	}
	if time.Since(started) > time.Second {
		t.Fatal("the refusal waited")
	}
}

func TestACreatedSessionSaysItsOwnToolsAndProfile(t *testing.T) {
	for _, c := range []struct{ rights, profile, tools string }{
		{"", "read_only", "Read,Glob,Grep"},
		{"read", "read_only", "Read,Glob,Grep"},
		{"work", "worker", "Read,Glob,Grep,Edit,Write,Bash"},
	} {
		e, f := newClaudeCreateEnv(t, nil)
		f.res = claudecode.CreateResult{SessionID: "claudecode:" + createdUUID, Started: true, Outcome: "completed", Admitted: true, Rights: c.rights}
		out, err := e.s.call(context.Background(), "create_session", args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-truth-" + c.rights + "1"})
		if err != nil {
			t.Fatal(err)
		}
		o := out.(CreateOutput)
		if o.Rights != c.rights || o.Profile != c.profile || o.Tools != c.tools {
			t.Errorf("rights %q: %+v, want profile %s tools %s", c.rights, o, c.profile, c.tools)
		}
	}
}

func TestTheCapabilitiesOfASessionSayItsOwnAndEveryCaseByItsCondition(t *testing.T) {
	read := []string{"Read", "Glob", "Grep"}
	work := []string{"Read", "Glob", "Grep", "Edit", "Write", "Bash"}
	for _, c := range []struct {
		rights   string
		tools    []string
		readOnly bool
	}{{"", read, true}, {"read", read, true}, {"work", work, false}} {
		e, f := newClaudeCreateEnv(t, nil)
		e.s.Claude = rightsClaude{f, map[string]string{"/srv/proj": c.rights}}
		pol, err := security.New([]string{t.TempDir()}, []string{"ses_none"})
		if err != nil {
			t.Fatal(err)
		}
		pol.Sessions[claudeGlobal] = true
		e.s.Policy = pol
		v, err := e.s.call(context.Background(), "get_harness_capabilities", args{SessionID: claudeGlobal})
		if err != nil {
			t.Fatal(err)
		}
		cc := v.(Capabilities).ClaudeCode
		if !reflect.DeepEqual(cc.Capabilities, c.tools) || cc.ReadOnlyTools != c.readOnly || cc.Rights != c.rights {
			t.Errorf("rights %q: %+v", c.rights, cc)
		}
		if len(cc.ByCondition) != 3 || !strings.Contains(cc.ByCondition[2].When, "rights cannot be told") || !reflect.DeepEqual(cc.ByCondition[2].Capabilities, read) || !reflect.DeepEqual(cc.ByCondition[0].Capabilities, read) || !reflect.DeepEqual(cc.ByCondition[1].Capabilities, work) ||
			!strings.Contains(cc.ByCondition[1].When, "rights work") {
			t.Errorf("rights %q: the conditions %+v", c.rights, cc.ByCondition)
		}
		if g := v.(Capabilities).Guidance; strings.Contains(g, "with a read-only tool profile") || !strings.Contains(g, "rights work") {
			t.Errorf("the guidance still says one truth for every session: %q", g)
		}
	}
}

// FIX-2767 P3-3: a run that ends between the call's Get and its Wait is answered at once with the final snapshot (the Wait of a run that has ended returns, it does not wait out the budget).
type endsAfterGet struct {
	*waitClaude
	once sync.Once
}

func (e *endsAfterGet) Get(id string) (execution.Execution, error) {
	x, err := e.waitClaude.Get(id)
	e.once.Do(func() { e.waitClaude.finish(id, "completed") }) // the run ends right after the call read it as running
	return x, err
}

func TestAClaudeRunThatEndsBetweenTheGetAndTheWaitIsAnsweredAtOnceWithItsFinalState(t *testing.T) {
	s, w, id := waitEnv(t)
	s.Claude = &endsAfterGet{waitClaude: w}
	started := time.Now()
	o, e := s.call(context.Background(), "wait_execution", args{ExecutionID: id, TimeoutS: 20, Until: "terminal"})
	if e != nil {
		t.Fatal(e)
	}
	got := o.(WaitOutput)
	if got.Wait.Reason != execution.WaitTerminal || got.Execution.State != "completed" {
		t.Fatalf("the final snapshot: %+v", got)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatalf("the wait took %v for a run that had ended", time.Since(started))
	}
	if len(s.claudeWaits) != 0 {
		t.Fatalf("a slot is still held: %v", s.claudeWaits)
	}
}

// FIX-2767 P3-1: the cap of 4 is per harness, and the description says so (the OpenCode count is the manager's, the Claude count the server's).
func TestTheWaitDescriptionSaysThatTheCapIsPerHarness(t *testing.T) {
	d := waitExecutionDescription
	if !strings.Contains(d, "at most 4 waits run at once for each harness") || strings.Contains(d, "at most 4 waits run at once and") {
		t.Fatalf("the description: %s", d)
	}
}

// FIX-2767 P2: "unknown" is a word of its own: never read-only, only what every session has.
func TestASessionWhoseRightsAreUnknownIsNotToldReadOnly(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	pol, err := security.New([]string{t.TempDir()}, []string{"ses_none"})
	if err != nil {
		t.Fatal(err)
	}
	pol.Sessions[claudeGlobal] = true
	e.s.Policy = pol
	for rights, want := range map[string]bool{"read": true, "work": false, RightsUnknown: false, "": true} {
		e.s.Claude = rightsClaude{f, map[string]string{"/srv/proj": rights}}
		v, err := e.s.call(context.Background(), "get_harness_capabilities", args{SessionID: claudeGlobal})
		if err != nil {
			t.Fatal(err)
		}
		cc := v.(Capabilities).ClaudeCode
		if cc.ReadOnlyTools != want || cc.Rights != rights {
			t.Errorf("rights %q: read_only_tools %v rights %q", rights, cc.ReadOnlyTools, cc.Rights)
		}
		if rights == RightsUnknown && !reflect.DeepEqual(cc.Capabilities, claudeToolsOf("")) {
			t.Errorf("unknown tells %v", cc.Capabilities)
		}
	}
	if rightsWord(RightsUnknown) != RightsUnknown {
		t.Fatal("rightsWord drops unknown")
	}
	e.s.Claude = rightsClaude{f, map[string]string{"/srv/proj": RightsUnknown}}
	if v, err := e.s.call(context.Background(), "get_session", args{SessionID: claudeGlobal}); err != nil || v.(Session).Rights != RightsUnknown {
		t.Fatalf("get_session: %+v %v", v, err)
	}
}
