package execution

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ADR-034 S1 (D53): wait_execution. The monitor of a fake runner (2 ms interval) drives the run; the wait is a bounded long-poll over the
// in-memory record, woken by the single view-change funnel (setViewLocked).

type waitResult struct {
	x    Execution
	info WaitInfo
	err  error
	took time.Duration
}

// startWait runs WaitExecution in a goroutine and returns a function that collects the result (failing the test after limit).
func startWait(m *Manager, ctx context.Context, id, until string, timeout time.Duration) func(t *testing.T, limit time.Duration) waitResult {
	ch := make(chan waitResult, 1)
	go func() {
		start := time.Now()
		x, info, err := m.WaitExecution(ctx, id, until, timeout)
		ch <- waitResult{x, info, err, time.Since(start)}
	}()
	return func(t *testing.T, limit time.Duration) waitResult {
		t.Helper()
		select {
		case r := <-ch:
			return r
		case <-time.After(limit):
			t.Fatalf("WaitExecution did not return within %v", limit)
			return waitResult{}
		}
	}
}

// waitInFlight blocks until the Manager reports n waits in flight (the wait goroutine has started).
func waitInFlight(t *testing.T, m *Manager, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m.waitsInFlight() == n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("waits in flight = %d, want %d", m.waitsInFlight(), n)
}

func runningExecution(t *testing.T) (*Manager, *fake, Execution) {
	t.Helper()
	f := &fake{status: "idle"}
	m := setup(t, f)
	x, e := m.Send(context.Background(), "ses_test", "prompt", "wait-key-0001")
	if e != nil {
		t.Fatal(e)
	}
	return m, f, waitState(t, m, x.ID, "running")
}

// quietRunningExecution is a running execution whose monitor does not probe again (its interval is an hour), so a test that edits the view by hand
// is not overwritten by the next observation.
func quietRunningExecution(t *testing.T) (*Manager, *fake, Execution) {
	t.Helper()
	f := &fake{status: "idle"}
	m := NewWithTiming(f, time.Minute, time.Hour)
	t.Cleanup(m.Close)
	x, e := m.Send(context.Background(), "ses_test", "prompt", "quiet-key-0001")
	if e != nil {
		t.Fatal(e)
	}
	running := waitState(t, m, x.ID, "running")
	// the monitor probes once right after the running transition and then sleeps for an hour: let that one probe finish, so a hand-written view change
	// is never overwritten by it (the 5% race of the first version of these tests)
	deadline := time.Now().Add(3 * time.Second)
	for f.reads()[1] == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	return m, f, running
}

// endedMonitorExecution is an execution whose monitor has ENDED (its time bound expired): the run is unknown with the closed reason MONITOR_EXPIRED
// and nothing writes its view any more, so a test can read and edit it without racing a probe (as the release tests do).
func endedMonitorExecution(t *testing.T) (*Manager, *run, Execution) {
	t.Helper()
	f := &fake{status: "idle"}
	m := NewWithTiming(f, 80*time.Millisecond, time.Hour)
	t.Cleanup(m.Close)
	x, e := m.Send(context.Background(), "ses_test", "prompt", "ended-key-0001")
	if e != nil {
		t.Fatal(e)
	}
	r, err := m.find(x.ID)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		done := r.monitorDone
		r.mu.Unlock()
		if done {
			break
		}
		time.Sleep(time.Millisecond)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.monitorDone || r.view.State != "unknown" || r.view.Unresolved == nil || r.view.Unresolved.Reason != "MONITOR_EXPIRED" {
		t.Fatalf("the monitor did not end unknown: %+v done=%v", r.view, r.monitorDone)
	}
	return m, r, snapshot(r.view)
}

func asError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return nil
}

func TestWaitReturnsTerminalEarly(t *testing.T) {
	for _, until := range []string{WaitTerminal, WaitAttention} {
		t.Run(until, func(t *testing.T) {
			m, f, x := runningExecution(t)
			collect := startWait(m, context.Background(), x.ID, until, 10*time.Second)
			waitInFlight(t, m, 1)
			complete(f, x.MessageID, "stop", "")
			r := collect(t, 3*time.Second)
			if r.err != nil || r.info.Reason != WaitTerminal || r.x.State != "completed" || r.info.Attention != "" {
				t.Fatalf("got %+v", r)
			}
			if r.took > 2*time.Second {
				t.Fatalf("did not return early: %v", r.took)
			}
		})
	}
}

func TestWaitReturnsAttentionPermissionEarly(t *testing.T) {
	m, f, x := runningExecution(t)
	collect := startWait(m, context.Background(), x.ID, WaitAttention, 10*time.Second)
	waitInFlight(t, m, 1)
	f.mu.Lock()
	f.permission = true
	f.mu.Unlock()
	r := collect(t, 3*time.Second)
	if r.err != nil || r.info.Reason != WaitAttention || r.info.Attention != AttentionPermission || r.x.State != "waiting_for_permission" {
		t.Fatalf("got %+v", r)
	}
}

func TestWaitUntilTerminalIgnoresPermissionAttention(t *testing.T) {
	m, f, x := runningExecution(t)
	f.mu.Lock()
	f.permission = true
	f.mu.Unlock()
	waitState(t, m, x.ID, "waiting_for_permission")
	r := startWait(m, context.Background(), x.ID, WaitTerminal, 150*time.Millisecond)(t, 3*time.Second)
	if r.err != nil || r.info.Reason != WaitTimeout || r.x.State != "waiting_for_permission" {
		t.Fatalf("until=terminal must not return for attention: %+v", r)
	}
}

func TestWaitReturnsAttentionStallEarly(t *testing.T) {
	f := &fake{status: "idle"}
	start := time.Now()
	clock := &fakeClock{t: start}
	m := NewWithTiming(f, time.Minute, 2*time.Millisecond)
	m.clock = clock.Now
	t.Cleanup(m.Close)
	x, err := m.Send(context.Background(), "ses_test", "fixture", "stall-key-0001")
	if err != nil {
		t.Fatal(err)
	}
	busyNow(f)
	assistant(f, x.MessageID, ms(start), 0, "", "", textPart(start))
	waitLiveness(t, m, x.ID, func(e Execution) bool {
		l := e.Liveness
		return l != nil && !l.StallSuspected && l.NativeStatus != "absent" && l.LastNativeProgressAt != nil
	})
	collect := startWait(m, context.Background(), x.ID, WaitAttention, 10*time.Second)
	waitInFlight(t, m, 1)
	clock.Advance(m.stallThreshold + 2*time.Second)
	r := collect(t, 3*time.Second)
	if r.err != nil || r.info.Reason != WaitAttention || r.info.Attention != AttentionStall || r.x.State != "running" {
		t.Fatalf("got %+v", r)
	}
}

func TestWaitReportsUnresolvedAndUnknownAsAttention(t *testing.T) {
	m, run, x := endedMonitorExecution(t)
	r := startWait(m, context.Background(), x.ID, WaitAttention, time.Second)(t, 3*time.Second)
	if r.err != nil || r.info.Reason != WaitAttention || r.info.Attention != AttentionUnresolved || r.x.State != "unknown" {
		t.Fatalf("unresolved: %+v", r)
	}
	run.mu.Lock()
	run.setViewLocked(func(v *Execution) { v.Unresolved = nil })
	run.mu.Unlock()
	r = startWait(m, context.Background(), x.ID, WaitAttention, time.Second)(t, 3*time.Second)
	if r.err != nil || r.info.Reason != WaitAttention || r.info.Attention != AttentionUnknown {
		t.Fatalf("unknown: %+v", r)
	}
}

func TestWaitTimesOutWithTheCurrentSnapshot(t *testing.T) {
	m, _, x := runningExecution(t)
	r := startWait(m, context.Background(), x.ID, WaitAttention, 120*time.Millisecond)(t, 3*time.Second)
	if r.err != nil || r.info.Reason != WaitTimeout || r.x.State != "running" || r.info.Attention != "" {
		t.Fatalf("got %+v", r)
	}
	if r.took < 100*time.Millisecond || r.info.WaitedMS < 100 {
		t.Fatalf("returned before the bound: %v / %d ms", r.took, r.info.WaitedMS)
	}
}

func TestWaitWithZeroTimeoutReturnsTheSnapshotAtOnce(t *testing.T) {
	m, _, x := runningExecution(t)
	r := startWait(m, context.Background(), x.ID, WaitTerminal, 0)(t, time.Second)
	if r.err != nil || r.info.Reason != WaitTimeout || r.x.State != "running" {
		t.Fatalf("got %+v", r)
	}
}

func TestWaitRefusesUnknownExecutionAndBadUntil(t *testing.T) {
	m, _, x := runningExecution(t)
	if _, _, err := m.WaitExecution(context.Background(), "exe_nope", WaitAttention, time.Second); asError(err) == nil || asError(err).Code != "NOT_FOUND" {
		t.Fatalf("unknown id: %v", err)
	}
	if _, _, err := m.WaitExecution(context.Background(), x.ID, "forever", time.Second); asError(err) == nil || asError(err).Code != "INVALID_INPUT" {
		t.Fatalf("bad until: %v", err)
	}
}

func TestWaitSecondWaitOnOneExecutionIsBusyWait(t *testing.T) {
	m, f, x := runningExecution(t)
	first := startWait(m, context.Background(), x.ID, WaitTerminal, 10*time.Second)
	waitInFlight(t, m, 1)
	_, _, err := m.WaitExecution(context.Background(), x.ID, WaitTerminal, time.Second)
	e := asError(err)
	if e == nil || e.Code != "BUSY_WAIT" || !e.Retryable {
		t.Fatalf("second wait: %v", err)
	}
	if m.waitsInFlight() != 1 {
		t.Fatalf("a refused wait must take nothing: %d in flight", m.waitsInFlight())
	}
	complete(f, x.MessageID, "stop", "")
	if r := first(t, 3*time.Second); r.err != nil || r.info.Reason != WaitTerminal {
		t.Fatalf("the first wait was disturbed: %+v", r)
	}
	// the slot and the per-execution flag are free again
	if _, info, err := m.WaitExecution(context.Background(), x.ID, WaitTerminal, time.Second); err != nil || info.Reason != WaitTerminal {
		t.Fatalf("after release: %v %+v", err, info)
	}
}

func TestWaitCapIsFourPerManager(t *testing.T) {
	f := &fake{status: "idle"}
	m := setup(t, f)
	var ids []string
	for i, session := range []string{"ses_a", "ses_b", "ses_c", "ses_d", "ses_e"} {
		x, e := m.Send(context.Background(), session, "prompt", "cap-key-000"+string(rune('1'+i)))
		if e != nil {
			t.Fatal(e)
		}
		ids = append(ids, x.ID)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var collects []func(*testing.T, time.Duration) waitResult
	for _, id := range ids[:MaxWaits] {
		collects = append(collects, startWait(m, ctx, id, WaitTerminal, 20*time.Second))
	}
	waitInFlight(t, m, MaxWaits)
	_, _, err := m.WaitExecution(context.Background(), ids[MaxWaits], WaitTerminal, time.Second)
	if e := asError(err); e == nil || e.Code != "BUSY_WAIT" || !e.Retryable {
		t.Fatalf("fifth wait: %v", err)
	}
	if m.waitsInFlight() != MaxWaits {
		t.Fatalf("a refused wait must take nothing: %d", m.waitsInFlight())
	}
	cancel()
	for _, c := range collects {
		if r := c(t, 3*time.Second); !errors.Is(r.err, context.Canceled) {
			t.Fatalf("cancelled wait: %+v", r)
		}
	}
	waitInFlight(t, m, 0)
}

func TestWaitCancelledContextReturnsPromptlyAndFreesTheSlot(t *testing.T) {
	m, _, x := runningExecution(t)
	ctx, cancel := context.WithCancel(context.Background())
	collect := startWait(m, ctx, x.ID, WaitTerminal, 20*time.Second)
	waitInFlight(t, m, 1)
	cancel()
	r := collect(t, 2*time.Second)
	if !errors.Is(r.err, context.Canceled) || r.took > time.Second {
		t.Fatalf("got %+v", r)
	}
	waitInFlight(t, m, 0)
	if _, info, err := m.WaitExecution(context.Background(), x.ID, WaitTerminal, 50*time.Millisecond); err != nil || info.Reason != WaitTimeout {
		t.Fatalf("slot not freed: %v %+v", err, info)
	}
}

// attention is level-triggered: a standing permission returns at once, every time.
func TestWaitStandingPermissionReturnsImmediatelyEachTime(t *testing.T) {
	m, _, x := waitingExecution(t, nil, nil)
	for i := 0; i < 3; i++ {
		r := startWait(m, context.Background(), x.ID, WaitAttention, 10*time.Second)(t, 2*time.Second)
		if r.err != nil || r.info.Attention != AttentionPermission || r.took > time.Second {
			t.Fatalf("call %d: %+v", i, r)
		}
	}
}

// A wait holds no lock: Interrupt, Snapshot and the guard answer while it is in flight.
func TestWaitHoldsNoLockSendAndInterruptCompleteMeanwhile(t *testing.T) {
	m, f, x := runningExecution(t)
	collect := startWait(m, context.Background(), x.ID, WaitTerminal, 20*time.Second)
	waitInFlight(t, m, 1)
	done := make(chan error, 1)
	go func() {
		_, err := m.Interrupt(context.Background(), x.ID)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("interrupt: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Interrupt blocked behind a wait")
	}
	if _, err := m.Send(context.Background(), "ses_test", "another", "other-key-0001"); asError(err) == nil || asError(err).Code != "SESSION_BUSY" {
		t.Fatalf("send must still be refused by the guard, not blocked: %v", err)
	}
	if held, _ := m.SessionGuard("ses_test"); !held {
		t.Fatal("a wait must not release the guard")
	}
	f.mu.Lock()
	aborts := f.aborts
	f.mu.Unlock()
	if aborts != 1 {
		t.Fatalf("aborts = %d", aborts)
	}
	complete(f, x.MessageID, "stop", "")
	if r := collect(t, 3*time.Second); r.err != nil || r.info.Reason != WaitTerminal {
		t.Fatalf("got %+v", r)
	}
}

// The wait adds no native read: with the monitor's interval far away, its reads are fixed after the first probes.
func TestWaitAddsNoNativeRead(t *testing.T) {
	f := &fake{status: "idle"}
	m := NewWithTiming(f, time.Minute, time.Hour)
	t.Cleanup(m.Close)
	x, e := m.Send(context.Background(), "ses_test", "prompt", "reads-key-0001")
	if e != nil {
		t.Fatal(e)
	}
	waitState(t, m, x.ID, "running")
	time.Sleep(50 * time.Millisecond)
	before := f.reads()
	r := startWait(m, context.Background(), x.ID, WaitAttention, 150*time.Millisecond)(t, 3*time.Second)
	if r.err != nil || r.info.Reason != WaitTimeout {
		t.Fatalf("got %+v", r)
	}
	if after := f.reads(); after != before {
		t.Fatalf("the wait made native reads: %v -> %v", before, after)
	}
}

// No busy poll: with no view change, the wait takes a handful of snapshots, not one per millisecond.
func TestWaitIsNotABusyPoll(t *testing.T) {
	f := &fake{status: "idle"}
	m := NewWithTiming(f, time.Minute, time.Hour)
	t.Cleanup(m.Close)
	x, e := m.Send(context.Background(), "ses_test", "prompt", "poll-key-0001")
	if e != nil {
		t.Fatal(e)
	}
	waitState(t, m, x.ID, "running")
	time.Sleep(50 * time.Millisecond)
	before := m.waitLoops.Load()
	if r := startWait(m, context.Background(), x.ID, WaitTerminal, 250*time.Millisecond)(t, 3*time.Second); r.info.Reason != WaitTimeout {
		t.Fatalf("got %+v", r)
	}
	if n := m.waitLoops.Load() - before; n > 5 {
		t.Fatalf("%d snapshot iterations in 250 ms: the wait polls instead of sleeping on the wake channel", n)
	}
}

func TestWaitIsClampedToTwentyFiveSeconds(t *testing.T) {
	if MaxWait != 25*time.Second {
		t.Fatalf("MaxWait = %v, want 25 s (the HTTP WriteTimeout is 30 s)", MaxWait)
	}
	for in, want := range map[time.Duration]time.Duration{
		-time.Second: 0, 0: 0, time.Second: time.Second, 25 * time.Second: 25 * time.Second, 26 * time.Second: 25 * time.Second, time.Hour: 25 * time.Second,
	} {
		if got := clampWait(in); got != want {
			t.Errorf("clampWait(%v) = %v, want %v", in, got, want)
		}
	}
}

// The wait never returns the transcript: the response type carries the execution view only.
func TestWaitReturnsNoMessages(t *testing.T) {
	m, f, x := runningExecution(t)
	complete(f, x.MessageID, "stop", "")
	r := startWait(m, context.Background(), x.ID, WaitTerminal, 3*time.Second)(t, 4*time.Second)
	if r.err != nil {
		t.Fatal(r.err)
	}
	if got := keys(t, r.x); contains(got, "messages") || contains(got, "parts") {
		t.Fatalf("wait result carries message content: %v", got)
	}
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// Many waiters wake on one view change.
func TestWaitWakesOnEveryViewChangeThroughTheFunnel(t *testing.T) {
	m, _, x := quietRunningExecution(t)
	run, err := m.find(x.ID)
	if err != nil {
		t.Fatal(err)
	}
	collect := startWait(m, context.Background(), x.ID, WaitAttention, 10*time.Second)
	waitInFlight(t, m, 1)
	n := 1
	run.mu.Lock()
	run.setViewLocked(func(v *Execution) { v.State = "waiting_for_permission"; v.PendingPermissionCount = &n })
	run.mu.Unlock()
	if r := collect(t, 2*time.Second); r.err != nil || r.info.Attention != AttentionPermission {
		t.Fatalf("got %+v", r)
	}
}

// Static test: no site of the package assigns the run's view except through setViewLocked (a bypass would leave waiters asleep).
func TestNoSiteBypassesTheViewFunnel(t *testing.T) {
	fset := gotoken.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var offences []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			inFunnel := fn.Name.Name == "setViewLocked"
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				var targets []ast.Expr
				switch s := n.(type) {
				case *ast.AssignStmt:
					targets = s.Lhs
				case *ast.IncDecStmt:
					targets = []ast.Expr{s.X}
				case *ast.UnaryExpr:
					if s.Op == gotoken.AND {
						targets = []ast.Expr{s.X} // &x.view hands out a writable alias
					}
				}
				for _, t := range targets {
					if touchesRunView(t) && !inFunnel {
						offences = append(offences, fset.Position(n.Pos()).String())
					}
				}
				return true
			})
		}
	}
	if len(offences) > 0 {
		t.Fatalf("these sites write a run view without setViewLocked:\n%s", strings.Join(offences, "\n"))
	}
}

// touchesRunView reports whether the expression is, or selects into or indexes, a field named view of some value (x.view, x.view.State, x.view.Unresolved.LastCheckedAt).
func touchesRunView(e ast.Expr) bool {
	for {
		switch v := e.(type) {
		case *ast.SelectorExpr:
			if v.Sel.Name == "view" {
				return true
			}
			e = v.X
		case *ast.IndexExpr:
			e = v.X
		case *ast.StarExpr:
			e = v.X
		case *ast.ParenExpr:
			e = v.X
		default:
			return false
		}
	}
}

// B P3-1: a run whose monitor has ended and that is not terminal can never be woken by a writer, so even until=terminal returns at once with its attention
// reason instead of holding one of the four slots for the whole timeout.
func TestWaitUntilTerminalOnAnEndedMonitorReturnsAttentionAtOnce(t *testing.T) {
	m, run, x := endedMonitorExecution(t)
	r := startWait(m, context.Background(), x.ID, WaitTerminal, 20*time.Second)(t, 2*time.Second)
	if r.err != nil || r.info.Reason != WaitAttention || r.info.Attention != AttentionUnresolved || r.took > time.Second {
		t.Fatalf("unresolved: %+v", r)
	}
	run.mu.Lock()
	run.setViewLocked(func(v *Execution) { v.Unresolved = nil })
	run.mu.Unlock()
	r = startWait(m, context.Background(), x.ID, WaitTerminal, 20*time.Second)(t, 2*time.Second)
	if r.err != nil || r.info.Reason != WaitAttention || r.info.Attention != AttentionUnknown || r.took > time.Second {
		t.Fatalf("unknown: %+v", r)
	}
	if m.waitsInFlight() != 0 {
		t.Fatalf("a slot is still held: %d", m.waitsInFlight())
	}
}

// while the monitor is alive, until=terminal still waits for terminal only (the early return is for a monitor that has ended)
func TestWaitUntilTerminalOnALiveMonitorStillIgnoresAttention(t *testing.T) {
	m, f, x := runningExecution(t)
	f.mu.Lock()
	f.permission = true
	f.mu.Unlock()
	waitState(t, m, x.ID, "waiting_for_permission")
	r := startWait(m, context.Background(), x.ID, WaitTerminal, 150*time.Millisecond)(t, 3*time.Second)
	if r.err != nil || r.info.Reason != WaitTimeout {
		t.Fatalf("got %+v", r)
	}
}

// C P3-4a: a wait on a Manager that is closing is a read, not an uncertain mutation: a retryable upstream word, never UNKNOWN_OUTCOME
func TestWaitOnAClosedManagerIsRetryableAndNotUnknownOutcome(t *testing.T) {
	f := &fake{status: "idle"}
	m := NewWithTiming(f, time.Minute, 2*time.Millisecond)
	x, e := m.Send(context.Background(), "ses_test", "prompt", "closed-key-0001")
	if e != nil {
		t.Fatal(e)
	}
	waitState(t, m, x.ID, "running")
	collect := startWait(m, context.Background(), x.ID, WaitTerminal, 20*time.Second)
	waitInFlight(t, m, 1)
	m.Close()
	r := collect(t, 3*time.Second)
	e2 := asError(r.err)
	if e2 == nil || e2.Code == "UNKNOWN_OUTCOME" || !e2.Retryable {
		t.Fatalf("got %+v", r.err)
	}
}

// B N-P2: a Manager that is closed answers a wait with the retryable error even when the run's monitor has already ended (the ended-monitor attention rule
// must not win by chance over the shutdown). Deterministic: the monitor has ended before the wait starts.
func TestWaitOnAClosedManagerWithAnEndedMonitorIsRetryable(t *testing.T) {
	f := &fake{status: "idle"}
	m := NewWithTiming(f, time.Minute, 2*time.Millisecond)
	x, e := m.Send(context.Background(), "ses_test", "prompt", "closed-key-0002")
	if e != nil {
		t.Fatal(e)
	}
	waitState(t, m, x.ID, "running")
	r, err := m.find(x.ID)
	if err != nil {
		t.Fatal(err)
	}
	m.Close()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		done := r.monitorDone
		r.mu.Unlock()
		if done {
			break
		}
		time.Sleep(time.Millisecond)
	}
	for _, until := range []string{WaitTerminal, WaitAttention} {
		_, _, werr := m.WaitExecution(context.Background(), x.ID, until, time.Second)
		e2 := asError(werr)
		if e2 == nil || e2.Code != "UPSTREAM_FAILURE" || !e2.Retryable {
			t.Fatalf("until=%s: got %v", until, werr)
		}
	}
}

// #2776 (D224 (4) item 1): wait_execution{until: attention} does not wake for a tool that runs ("working"), says "tool_long" ONCE when that tool has run past
// tool_long_s, and does not say it again for the same tool; a stall (nothing running) still wakes it.
func TestWaitToolRunningIsNotAttentionAndTheLongRemarkIsSaidOnce(t *testing.T) {
	f := &fake{status: "idle"}
	start := time.Now()
	clock := &fakeClock{t: start}
	m := NewWithTiming(f, time.Minute, 2*time.Millisecond)
	m.clock = clock.Now
	m.stallThreshold = time.Minute
	m.toolLongThreshold = 5 * time.Minute
	t.Cleanup(m.Close)
	x, err := m.Send(context.Background(), "ses_test", "fixture", "wait-tool-key-1")
	if err != nil {
		t.Fatal(err)
	}
	busyNow(f)
	assistant(f, x.MessageID, ms(start), 0, "", "", a2RunningTool(start))
	waitLiveness(t, m, x.ID, func(e Execution) bool { return e.Liveness != nil && e.Liveness.Tool != nil })

	// 4 minutes of a running tool: more than the stall threshold, less than tool_long: the wait times out.
	clock.Advance(4 * time.Minute)
	waitLiveness(t, m, x.ID, func(e Execution) bool {
		return e.Liveness != nil && !e.Liveness.ObservedAt.Before(clock.Now())
	})
	r := startWait(m, context.Background(), x.ID, WaitAttention, 150*time.Millisecond)(t, 3*time.Second)
	if r.err != nil || r.info.Reason != WaitTimeout || r.x.Liveness == nil || r.x.Liveness.StallSuspected || r.x.Liveness.Note != "working: bash, 4 min" {
		t.Fatalf("a running tool woke the wait or was marked: %+v", r)
	}

	// A waiter in flight wakes at tool_long_s with the remark.
	collect := startWait(m, context.Background(), x.ID, WaitAttention, 10*time.Second)
	waitInFlight(t, m, 1)
	clock.Advance(61 * time.Second)
	r = collect(t, 3*time.Second)
	if r.err != nil || r.info.Reason != WaitAttention || r.info.Attention != AttentionToolLong || r.x.Liveness.StallSuspected || r.x.Liveness.Note != "a command has been running for 5 min" {
		t.Fatalf("the long remark: %+v", r)
	}
	// Said once: the next waits time out.
	for i := 0; i < 2; i++ {
		r = startWait(m, context.Background(), x.ID, WaitAttention, 100*time.Millisecond)(t, 3*time.Second)
		if r.err != nil || r.info.Reason != WaitTimeout {
			t.Fatalf("the same long tool woke the wait again (%d): %+v", i, r)
		}
	}
}

// D231: past three times tool_long_s of silence the live tool is no longer believed: the waiter in flight wakes with a stall (the note says both facts), and a later event of the run
// clears it, so the next wait times out.
func TestWaitWakesForAToolThatCannotBeBelievedAnyMoreAndAnEventClearsIt(t *testing.T) {
	f := &fake{status: "idle"}
	start := time.Now()
	clock := &fakeClock{t: start}
	m := NewWithTiming(f, time.Minute, 2*time.Millisecond)
	m.clock = clock.Now
	m.stallThreshold = time.Minute
	m.toolLongThreshold = 5 * time.Minute
	t.Cleanup(m.Close)
	x, err := m.Send(context.Background(), "ses_test", "fixture", "wait-tool-key-2")
	if err != nil {
		t.Fatal(err)
	}
	busyNow(f)
	assistant(f, x.MessageID, ms(start), 0, "", "", a2RunningTool(start))
	waitLiveness(t, m, x.ID, func(e Execution) bool { return e.Liveness != nil && e.Liveness.Tool != nil })
	// the remark at tool_long_s (5 min) is said and spent
	collect := startWait(m, context.Background(), x.ID, WaitAttention, 10*time.Second)
	waitInFlight(t, m, 1)
	clock.Advance(5*time.Minute + time.Second)
	if r := collect(t, 3*time.Second); r.info.Attention != AttentionToolLong {
		t.Fatalf("the remark: %+v", r)
	}
	// 10 more minutes with no event: 15 min and 1 s, more than 3 x 5 min
	collect = startWait(m, context.Background(), x.ID, WaitAttention, 10*time.Second)
	waitInFlight(t, m, 1)
	clock.Advance(10 * time.Minute)
	r := collect(t, 3*time.Second)
	if r.err != nil || r.info.Reason != WaitAttention || r.info.Attention != AttentionStall || r.x.Liveness == nil || !r.x.Liveness.StallSuspected || !strings.HasSuffix(r.x.Liveness.Note, " and nothing came since") {
		t.Fatalf("a tool that cannot be believed did not wake the wait: %+v", r)
	}
	// a later event of the run (a new assistant message) clears it
	assistant(f, x.MessageID, ms(clock.Now()), 0, "", "", `{"type":"text","text":"x","time":{"start":`+strconv.FormatInt(ms(clock.Now()), 10)+`}}`)
	waitLiveness(t, m, x.ID, func(e Execution) bool {
		return e.Liveness != nil && !e.Liveness.StallSuspected && !e.Liveness.ObservedAt.Before(clock.Now())
	})
	if r := startWait(m, context.Background(), x.ID, WaitAttention, 100*time.Millisecond)(t, 3*time.Second); r.err != nil || r.info.Reason != WaitTimeout {
		t.Fatalf("an event did not clear it: %+v", r)
	}
}
