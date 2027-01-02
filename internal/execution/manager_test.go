package execution

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"strings"
	"sync"
	"testing"
	"time"
)

type fake struct {
	mu                                      sync.Mutex
	messages                                []opencode.Message
	status                                  string
	missing, disconnected, fail, permission bool
	// permissionList, when non-nil, replaces the single ses_test request that
	// permission=true returns (ADR-024 S1 tests).
	permissionList   []opencode.Permission
	sends, aborts    int
	mid              string
	selModel         string
	selAgent         string
	entered, release chan struct{}
	nativeStatus     *opencode.Status // overrides status when set
	// quiesced is a message ID whose native turn ended without a terminal
	// reply (an OpenCode restart, F-6, or a rejected permission, F-7): the
	// session reads idle again although the prompt has no terminal reply.
	quiesced string
	// Native read counters (ADR-017 §3(a): liveness adds no native read).
	gets, statusReads, historyReads, permissionReads int
	// ADR-017 A2 S3: one injectable error per native read, for the failure
	// classification tests. Nil means the read behaves as before.
	readErrGet, readErrStatus, readErrHistory, readErrPermission error
	// ASK-STUCK (#3217): the native replies the run's stop sent (id, reply), the error the reply answers with, and the order of the calls.
	replied  [][2]string
	replyErr error
	calls    []string
}

// reads returns the native read counters.
func (f *fake) reads() [4]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return [4]int{f.gets, f.statusReads, f.historyReads, f.permissionReads}
}

func (f *fake) Get(ctx context.Context, id string) (opencode.Session, error) {
	f.mu.Lock()
	f.gets++
	err := f.readErrGet
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return opencode.Session{}, err
	}
	if err != nil {
		return opencode.Session{}, err
	}
	return opencode.Session{ID: id, Directory: "/"}, nil
}
func (f *fake) History(context.Context, string) ([]opencode.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.historyReads++
	if f.readErrHistory != nil {
		return nil, f.readErrHistory
	}
	if f.disconnected {
		return nil, errors.New("offline")
	}
	return append([]opencode.Message(nil), f.messages...), nil
}
func (f *fake) Status(context.Context) (map[string]opencode.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusReads++
	if f.readErrStatus != nil {
		return nil, f.readErrStatus
	}
	if f.disconnected {
		return nil, errors.New("offline")
	}
	if f.missing {
		return map[string]opencode.Status{}, nil
	}
	if f.nativeStatus != nil {
		return map[string]opencode.Status{"ses_test": *f.nativeStatus}, nil
	}
	// Like native OpenCode, an idle session is busy while the last submitted
	// prompt has no terminal reply. Without this an idle fake reads as "idle
	// without terminal proof", which is not reported as running (#86 finding 3).
	if f.status == "idle" && f.inTurn() {
		return map[string]opencode.Status{"ses_test": {Type: "busy"}}, nil
	}
	return map[string]opencode.Status{"ses_test": {Type: f.status}}, nil
}
func (f *fake) Permissions(context.Context) ([]opencode.Permission, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.permissionReads++
	if f.readErrPermission != nil {
		return nil, f.readErrPermission
	}
	if f.permission {
		if f.permissionList != nil {
			return append([]opencode.Permission(nil), f.permissionList...), nil
		}
		return []opencode.Permission{{SessionID: "ses_test"}}, nil
	}
	return nil, nil
}
func (f *fake) PromptRequest(ctx context.Context, req opencode.PromptRequest) error {
	f.mu.Lock()
	f.selModel, f.selAgent = req.Model, req.Agent
	f.mu.Unlock()
	return f.Prompt(ctx, req.Session, req.Prompt, req.MessageID)
}

func (f *fake) Prompt(ctx context.Context, session, _, mid string) error {
	f.mu.Lock()
	f.sends++
	f.mid = mid
	user := opencode.Message{}
	user.Info.ID = mid
	user.Info.Role = "user"
	user.Info.SessionID = session
	f.messages = append(f.messages, user)
	fail := f.fail
	f.mu.Unlock()
	if f.entered != nil {
		close(f.entered)
		select {
		case <-f.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if fail {
		return errors.New("lost reply")
	}
	return nil
}
func (f *fake) Abort(context.Context, string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "abort")
	f.aborts++
	return nil
}
func setup(t *testing.T, f *fake) *Manager {
	t.Helper()
	return setupWindow(t, f, time.Second)
}

// setupWindow is setup with another monitor window. The ordinary one is a second; a fixture that must hold a run in waiting_for_permission while the test does other things
// needs a window longer than the slowest runner (task #1214).
func setupWindow(t *testing.T, f *fake, window time.Duration) *Manager {
	t.Helper()
	m := NewWithTiming(f, window, 2*time.Millisecond)
	t.Cleanup(m.Close)
	return m
}
func waitState(t *testing.T, m *Manager, id, state string) Execution {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		x, e := m.Get(context.Background(), id)
		if e != nil {
			t.Fatal(e)
		}
		if x.State == state {
			return x
		}
		time.Sleep(time.Millisecond)
	}
	x, _ := m.Get(context.Background(), id)
	t.Fatalf("want %s got %+v", state, x)
	return x
}
func complete(f *fake, mid, finish, errorJSON string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	msg := opencode.Message{}
	msg.Info.ID = "msg_assistant" + mid
	msg.Info.Role = "assistant"
	msg.Info.SessionID = "ses_test"
	msg.Info.ParentID = mid
	msg.Info.Finish = finish
	msg.Info.Time.Completed = 1
	msg.Info.Error = []byte(errorJSON)
	f.messages = append(f.messages, msg)
}

// inTurn reports a submitted, delivered prompt without a terminal reply.
// Caller holds f.mu.
func (f *fake) inTurn() bool {
	if f.mid == "" || f.fail || f.mid == f.quiesced {
		return false
	}
	for _, msg := range f.messages {
		if msg.Info.Role == "assistant" && msg.Info.ParentID == f.mid && terminalState(msg) != "" {
			return false
		}
	}
	return true
}
func TestTwoTurnsCorrelationAndResults(t *testing.T) {
	f := &fake{status: "idle"}
	m := setup(t, f)
	ctx := context.Background()
	for _, key := range []string{"first-key", "second-key"} {
		x, e := m.Send(ctx, "ses_test", "test", key)
		if e != nil {
			t.Fatal(e)
		}
		complete(f, "msg_unrelated", "stop", "")
		complete(f, x.MessageID, "tool-calls", "")
		waitState(t, m, x.ID, "running")
		complete(f, x.MessageID, "stop", "")
		done := waitState(t, m, x.ID, "completed")
		if done.SessionID != "opencode:ses_test" || done.Ended == nil {
			t.Fatal(done)
		}
		_, msgs, e := m.Result(ctx, x.ID)
		if e != nil || len(msgs) != 3 {
			t.Fatalf("result: %d %v", len(msgs), e)
		}
		for _, v := range msgs {
			if v.Info.Role == "assistant" && v.Info.ParentID != x.MessageID {
				t.Fatal("unrelated result")
			}
		}
	}
}
func TestDuplicateConflictBusyConcurrent(t *testing.T) {
	f := &fake{status: "idle", entered: make(chan struct{}), release: make(chan struct{})}
	m := setup(t, f)
	x, e := m.Send(context.Background(), "ses_test", "test", "same-key")
	if e != nil {
		t.Fatal(e)
	}
	<-f.entered
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			y, e := m.Send(context.Background(), "ses_test", "test", "same-key")
			if e != nil || y.ID != x.ID {
				t.Error("duplicate", e)
			}
		}()
	}
	wg.Wait()
	if _, e = m.Send(context.Background(), "ses_test", "changed", "same-key"); e == nil {
		t.Fatal("conflict accepted")
	}
	if _, e = m.Send(context.Background(), "ses_test", "test", "other-key"); e == nil {
		t.Fatal("busy accepted")
	}
	close(f.release)
	waitState(t, m, x.ID, "running")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sends != 1 {
		t.Fatal(f.sends)
	}
}
func TestUnknownSubmissionNeverRetried(t *testing.T) {
	f := &fake{status: "idle", fail: true}
	m := setup(t, f)
	x, e := m.Send(context.Background(), "ses_test", "test", "same-key")
	if e != nil {
		t.Fatal(e)
	}
	waitState(t, m, x.ID, "unknown")
	_, _ = m.Send(context.Background(), "ses_test", "test", "same-key")
	if _, e = m.Send(context.Background(), "ses_test", "test", "new--key"); e == nil {
		t.Fatal("uncertain guard released")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sends != 1 {
		t.Fatal(f.sends)
	}
}
func TestDisconnectAndMissingStatusRecoverFromProof(t *testing.T) {
	for _, missing := range []bool{true, false} {
		t.Run(map[bool]string{true: "missing", false: "disconnect"}[missing], func(t *testing.T) {
			f := &fake{status: "idle"}
			m := setup(t, f)
			x, _ := m.Send(context.Background(), "ses_test", "test", "same-key")
			waitState(t, m, x.ID, "running")
			f.mu.Lock()
			f.missing = missing
			f.disconnected = !missing
			f.mu.Unlock()
			waitState(t, m, x.ID, "unknown")
			complete(f, x.MessageID, "stop", "")
			f.mu.Lock()
			f.disconnected = false
			f.mu.Unlock()
			waitState(t, m, x.ID, "completed")
		})
	}
}
func TestTimeoutAndShutdownRetainGuard(t *testing.T) {
	for _, shutdown := range []bool{true, false} {
		f := &fake{status: "idle"}
		m := NewWithTiming(f, 30*time.Millisecond, time.Millisecond)
		x, _ := m.Send(context.Background(), "ses_test", "test", "same-key")
		if shutdown {
			// This case exercises possibly-submitted shutdown, not the distinct
			// accepted-but-never-invoked local failure branch.
			waitState(t, m, x.ID, "running")
			m.Close()
		} else {
			waitState(t, m, x.ID, "unknown")
			m.Close()
		}
		x, _ = m.Get(context.Background(), x.ID)
		if x.State != "unknown" {
			t.Fatal(x)
		}
		m.mu.Lock()
		retained := m.busy["ses_test"] == x.ID
		m.mu.Unlock()
		if !retained {
			t.Fatal("possibly-submitted shutdown/timeout lost guard")
		}
	}
}
func TestCancellationBeforeAndAfterAcceptance(t *testing.T) {
	f := &fake{status: "idle"}
	m := setup(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := m.Send(ctx, "ses_test", "test", "same-key"); e == nil {
		t.Fatal("canceled request accepted")
	}
	ctx, cancel = context.WithCancel(context.Background())
	x, e := m.Send(ctx, "ses_test", "test", "same-key")
	if e != nil {
		t.Fatal(e)
	}
	cancel()
	complete(f, x.MessageID, "stop", "")
	waitState(t, m, x.ID, "completed")
}
func TestPermissionErrorAndExplicitInterrupt(t *testing.T) {
	f := &fake{status: "idle"}
	m := setup(t, f)
	x, _ := m.Send(context.Background(), "ses_test", "test", "same-key")
	waitState(t, m, x.ID, "running")
	f.mu.Lock()
	f.permission = true
	f.mu.Unlock()
	waitState(t, m, x.ID, "waiting_for_permission")
	if _, e := m.Interrupt(context.Background(), x.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := m.Send(context.Background(), "ses_test", "test", "other-key"); e == nil {
		t.Fatal("abort ack released guard")
	}
	f.mu.Lock()
	f.permission = false
	f.mu.Unlock()
	complete(f, x.MessageID, "", `{"name":"MessageAbortedError"}`)
	waitState(t, m, x.ID, "interrupted")
	y, e := m.Send(context.Background(), "ses_test", "test", "other-key")
	if e != nil {
		t.Fatal(e)
	}
	complete(f, y.MessageID, "", `{"name":"APIError"}`)
	waitState(t, m, y.ID, "failed")
}
func TestNativeBusyAndValidation(t *testing.T) {
	f := &fake{status: "busy"}
	m := setup(t, f)
	if _, e := m.Send(context.Background(), "ses_test", "test", "same-key"); e == nil {
		t.Fatal("busy accepted")
	}
	for _, id := range []string{"", "s", "ses_../x", "opencode:ses_test"} {
		if _, e := m.Send(context.Background(), id, "test", "same-key"); e == nil {
			t.Fatal(id)
		}
	}
	if _, e := m.Get(context.Background(), "missing"); e == nil {
		t.Fatal("missing accepted")
	}
}

func TestMessageIDChronological(t *testing.T) {
	previous := ""
	for i := 0; i < 100; i++ {
		id := messageID()
		if len(id) != 30 || id <= previous {
			t.Fatalf("invalid native ascending ID %q", id)
		}
		previous = id
	}
}

// Block native preflight to exercise duplicates before execution registration,
// rather than merely replaying an already accepted submission.
type blockedPreflight struct {
	*fake
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (f *blockedPreflight) Status(ctx context.Context) (map[string]opencode.Status, error) {
	f.once.Do(func() {
		close(f.entered)
		select {
		case <-f.release:
		case <-ctx.Done():
		}
	})
	return f.fake.Status(ctx)
}
func TestConcurrentPreflightIdempotency(t *testing.T) {
	f := &blockedPreflight{fake: &fake{status: "idle"}, entered: make(chan struct{}), release: make(chan struct{})}
	m := NewWithTiming(f, time.Second, time.Millisecond)
	defer m.Close()
	type result struct {
		x   Execution
		err error
	}
	results := make(chan result, 2)
	send := func() {
		x, err := m.Send(context.Background(), "ses_test", "same", "same-key")
		results <- result{x, err}
	}
	go send()
	<-f.entered
	go send()
	for _, v := range []struct{ prompt, key, code string }{{"changed", "same-key", "IDEMPOTENCY_CONFLICT"}, {"same", "other-key", "SESSION_BUSY"}} {
		_, err := m.Send(context.Background(), "ses_test", v.prompt, v.key)
		var typed *Error
		if !errors.As(err, &typed) || typed.Code != v.code {
			t.Fatalf("want %s: %v", v.code, err)
		}
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Send(canceled, "ses_test", "same", "same-key"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(f.release)
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.x.ID != b.x.ID || a.x.MessageID != b.x.MessageID {
		t.Fatalf("duplicate acceptance: %+v %+v", a, b)
	}
	waitState(t, m, a.x.ID, "running")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sends != 1 {
		t.Fatal(f.sends)
	}
}

func TestRestartLosesIdempotencyAndExecutionRecords(t *testing.T) {
	f := &fake{status: "idle", fail: true}
	first := NewWithTiming(f, time.Second, time.Millisecond)
	x, err := first.Send(context.Background(), "ses_test", "same", "same-key")
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, first, x.ID, "unknown")
	first.Close()
	second := setup(t, f)
	if _, err = second.Get(context.Background(), x.ID); err == nil {
		t.Fatal("restart unexpectedly retained execution")
	}
	// This deliberately demonstrates the limitation; never do this on a live
	// native server. Operator reconciliation is mandatory before writer restart.
	y, err := second.Send(context.Background(), "ses_test", "same", "same-key")
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, second, y.ID, "unknown")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sends != 2 {
		t.Fatal("restart limitation changed", f.sends)
	}
}

func TestNativePendingPermissionBlocksBeforeSubmission(t *testing.T) {
	f := &fake{status: "idle", permission: true}
	m := setup(t, f)
	_, err := m.Send(context.Background(), "ses_test", "same", "same-key")
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != "SESSION_BUSY" {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sends != 0 {
		t.Fatal("submitted during native permission wait")
	}
}

type timedOutSubmission struct{ *fake }

func (f timedOutSubmission) Prompt(ctx context.Context, session, prompt, mid string) error {
	if err := f.fake.Prompt(ctx, session, prompt, mid); err != nil {
		return err
	}
	return context.DeadlineExceeded
}
func TestSubmissionDeadlineRetainsCorrelationAndGuard(t *testing.T) {
	f := timedOutSubmission{&fake{status: "idle"}}
	m := NewWithTiming(f, time.Second, time.Millisecond)
	defer m.Close()
	x, err := m.Send(context.Background(), "ses_test", "same", "timeout-key")
	if err != nil {
		t.Fatal(err)
	}
	unknown := waitState(t, m, x.ID, "unknown")
	replay, err := m.Send(context.Background(), "ses_test", "same", "timeout-key")
	if err != nil || replay.ID != unknown.ID || replay.MessageID != unknown.MessageID || replay.State != "unknown" {
		t.Fatal(replay, err)
	}
	if _, err = m.Send(context.Background(), "ses_test", "same", "next-key"); err == nil {
		t.Fatal("timeout released busy guard")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sends != 1 {
		t.Fatal(f.sends)
	}
}

func TestRejectedPreflightCanBeRetriedWithoutLeakingKeys(t *testing.T) {
	f := &fake{status: "busy"}
	m := setup(t, f)
	if _, err := m.Send(context.Background(), "ses_test", "same", "retry-key"); err == nil {
		t.Fatal("busy accepted")
	}
	m.mu.Lock()
	leaked := len(m.pending) + len(m.fingerprints) + len(m.keys) + len(m.busy)
	m.mu.Unlock()
	if leaked != 0 {
		t.Fatal("rejected admission retained keys", leaked)
	}
	f.mu.Lock()
	f.status = "idle"
	f.mu.Unlock()
	x, err := m.Send(context.Background(), "ses_test", "same", "retry-key")
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, x.ID, "running")
}

// ADR-035 S3: stop_reason is the Bridge's own reason for ending a run; it is omitted when empty, so every OpenCode response stays byte-identical.
func TestStopReasonIsOmittedWhenEmpty(t *testing.T) {
	b, err := json.Marshal(Execution{ID: "e"})
	if err != nil || strings.Contains(string(b), "stop_reason") {
		t.Fatalf("an empty stop_reason is serialized: %s %v", b, err)
	}
	b, err = json.Marshal(Execution{ID: "e", StopReason: "concurrent_writer"})
	if err != nil || !strings.Contains(string(b), `"stop_reason":"concurrent_writer"`) {
		t.Fatalf("stop_reason missing: %s %v", b, err)
	}
}
