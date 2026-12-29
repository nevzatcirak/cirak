package waitmsg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// MSG-1 (task #2423, ADR-043): the engine against a fake host and a clock the test moves.

type sent struct{ session, text, key, from string }

type fakeHost struct {
	mu       sync.Mutex
	active   map[string]string // session -> running execution
	states   map[string]string // execution -> state
	unres    map[string]bool
	unknown  map[string]bool // execution the Bridge does not know
	sends    []sent
	code     string        // when set, Send refuses with this code
	raced    string        // when set, the next Send finds this execution already running on the session: it refuses SESSION_BUSY once
	sendIn   chan struct{} // when set, Send says it is inside, then waits for sendOut
	sendOut  chan struct{}
	stateIn  chan struct{} // the same for State
	stateOut chan struct{}
	next     int
}

func newHost() *fakeHost {
	return &fakeHost{active: map[string]string{}, states: map[string]string{}, unres: map[string]bool{}, unknown: map[string]bool{}}
}

func (h *fakeHost) Active(_ context.Context, s string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.active[s], nil
}

func (h *fakeHost) State(_ context.Context, x string) (string, bool, bool) {
	h.mu.Lock()
	in, out := h.stateIn, h.stateOut
	h.stateIn, h.stateOut = nil, nil // a gate holds one call
	h.mu.Unlock()
	if in != nil {
		in <- struct{}{}
		<-out
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.unknown[x] {
		return "", false, false
	}
	return h.states[x], h.unres[x], true
}

func (h *fakeHost) Send(_ context.Context, s, text, key, from string) (string, string, error) {
	h.mu.Lock()
	in, out := h.sendIn, h.sendOut
	h.mu.Unlock()
	if in != nil {
		in <- struct{}{}
		<-out
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.raced != "" {
		x := h.raced
		h.raced = ""
		h.active[s] = x
		h.states[x] = "running"
		return "", "SESSION_BUSY", errors.New("SESSION_BUSY")
	}
	if h.code != "" {
		return "", h.code, errors.New(h.code)
	}
	h.sends = append(h.sends, sent{s, text, key, from})
	h.next++
	x := fmt.Sprintf("exec-new-%d", h.next)
	h.active[s] = x
	h.states[x] = "running"
	return x, "", nil
}

func (h *fakeHost) run(session, exec string) {
	h.mu.Lock()
	h.active[session] = exec
	h.states[exec] = "running"
	h.mu.Unlock()
}

func (h *fakeHost) end(session, exec, state string) {
	h.mu.Lock()
	h.states[exec] = state
	if h.active[session] == exec {
		delete(h.active, session)
	}
	h.mu.Unlock()
}

func (h *fakeHost) count() int { h.mu.Lock(); defer h.mu.Unlock(); return len(h.sends) }

type rig struct {
	t      *testing.T
	dir    string
	host   *fakeHost
	e      *Engine
	now    time.Time
	events []Event
	mu     sync.Mutex
	n      int
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, dir: t.TempDir(), host: newHost(), now: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)}
	r.e = r.engine()
	return r
}

func (r *rig) engine() *Engine {
	return New(Config{Dir: r.dir, Host: r.host, Now: func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now },
		NewID: func() string { r.mu.Lock(); defer r.mu.Unlock(); r.n++; return fmt.Sprintf("msg_%016x", r.n) },
		Audit: func(ev Event) { r.mu.Lock(); r.events = append(r.events, ev); r.mu.Unlock() }})
}

func (r *rig) advance(d time.Duration) { r.mu.Lock(); r.now = r.now.Add(d); r.mu.Unlock() }

func (r *rig) file(project string) string {
	b, err := os.ReadFile(filepath.Join(r.dir, project, fileName))
	if err != nil {
		return ""
	}
	return string(b)
}

func (r *rig) submit(session, from, text, key string) (Result, error) {
	return r.e.Submit(context.Background(), Request{Project: "proj", Session: session, From: from, Text: text, Key: key})
}

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

const secretText = "please use the CANARYtext of the person"

func TestAMessageWaitsBehindARunningExecutionAndGoesOutOnlyWhenItIsCompletedOrFailed(t *testing.T) {
	for _, end := range []string{"completed", "failed"} {
		t.Run(end, func(t *testing.T) {
			r := newRig(t)
			r.host.run("s1", "x1")
			res, err := r.submit("s1", "chat", secretText, "key-00000001")
			if err != nil || res.State != StateWaiting || res.Behind != "x1" || res.MessageID == "" || res.ExecutionID != "" {
				t.Fatalf("submit: %+v %v", res, err)
			}
			if !strings.Contains(r.file("proj"), "CANARYtext") {
				t.Fatal("the text is not kept while the message waits")
			}
			r.e.Tick(context.Background())
			if r.host.count() != 0 {
				t.Fatal("sent while the execution is running")
			}
			r.host.end("s1", "x1", end)
			r.e.Tick(context.Background())
			if r.host.count() != 1 {
				t.Fatalf("sends %d, want 1", r.host.count())
			}
			s := r.host.sends[0]
			if s.session != "s1" || s.text != secretText || s.from != "chat" || len(s.key) < 8 || s.key != res.MessageID {
				t.Errorf("sent %+v", s)
			}
			r.host.end("s1", "exec-new-1", "completed")
			r.e.Tick(context.Background())
			r.e.Tick(context.Background())
			if r.host.count() != 1 {
				t.Errorf("sent again: %d", r.host.count())
			}
			if f := r.file("proj"); strings.Contains(f, "CANARYtext") || !strings.Contains(f, `"outcome":"sent"`) || !strings.Contains(f, "exec-new-1") {
				t.Errorf("the file after the send: %s", f)
			}
			if _, ok := r.e.Waiting("proj", "s1"); ok {
				t.Error("still waiting after the send")
			}
		})
	}
}

func TestAnInterruptedOrUnresolvedRunHoldsTheMessageAndNothingSendsItByItself(t *testing.T) {
	cases := map[string]func(h *fakeHost){
		"interrupted": func(h *fakeHost) { h.end("s1", "x1", "interrupted") },
		"unresolved":  func(h *fakeHost) { h.mu.Lock(); h.states["x1"] = "unknown"; h.unres["x1"] = true; h.mu.Unlock() },
		"forgotten":   func(h *fakeHost) { h.mu.Lock(); h.unknown["x1"] = true; h.mu.Unlock() },
	}
	for name, mod := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.host.run("s1", "x1")
			if _, err := r.submit("s1", "chat", secretText, "key-00000001"); err != nil {
				t.Fatal(err)
			}
			mod(r.host)
			for i := 0; i < 3; i++ {
				r.e.Tick(context.Background())
			}
			v, ok := r.e.Waiting("proj", "s1")
			if !ok || v.State != StateHeld {
				t.Fatalf("view %+v %v", v, ok)
			}
			if r.host.count() != 0 {
				t.Fatal("a held message was sent by itself")
			}
			// the run later reads completed (a released guard): still nothing goes out by itself
			r.host.end("s1", "x1", "completed")
			r.host.mu.Lock()
			delete(r.host.unknown, "x1")
			delete(r.host.unres, "x1")
			r.host.mu.Unlock()
			r.e.Tick(context.Background())
			if r.host.count() != 0 {
				t.Fatal("a held message went out when the execution later read completed")
			}
		})
	}
}

func TestAHeldMessageIsSentOrTakenBackOnlyByAnExplicitAct(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	res, _ := r.submit("s1", "chat", secretText, "key-00000001")
	if _, err := r.e.Resolve(context.Background(), "proj", "s1", res.MessageID, "send_now", "other"); code(err) != CodeNotHeld {
		t.Fatalf("send_now of a waiting message: %v", err)
	}
	r.host.end("s1", "x1", "interrupted")
	r.e.Tick(context.Background())
	got, err := r.e.Resolve(context.Background(), "proj", "s1", res.MessageID, "send_now", "other")
	if err != nil || got.State != "sent" || got.ExecutionID == "" || r.host.count() != 1 {
		t.Fatalf("send_now: %+v %v", got, err)
	}
	if strings.Contains(r.file("proj"), "CANARYtext") {
		t.Error("the text stays after send_now")
	}
	// take back: a waiting one, by another principal
	r.host.end("s1", got.ExecutionID, "completed")
	r.host.run("s2", "y1")
	res2, _ := r.submit("s2", "chat", secretText, "key-00000002")
	tb, err := r.e.Resolve(context.Background(), "proj", "s2", res2.MessageID, "take_back", "someone-else")
	if err != nil || tb.State != "taken_back" {
		t.Fatalf("take_back: %+v %v", tb, err)
	}
	if strings.Contains(r.file("proj"), "CANARYtext") {
		t.Error("the text stays after take_back")
	}
	if _, err := r.e.Resolve(context.Background(), "proj", "s2", res2.MessageID, "take_back", "x"); code(err) != CodeTakenBack {
		t.Errorf("a second take_back: %v", err)
	}
	if _, err := r.e.Resolve(context.Background(), "proj", "s2", "msg_nope", "take_back", "x"); code(err) != CodeNotFound {
		t.Errorf("an unknown id: %v", err)
	}
	// take back a held one
	r.host.end("s2", "y1", "interrupted")
	res3, _ := r.submit("s2", "chat", "another text", "key-00000003")
	if res3.State != "sent" { // the session is idle now: an ordinary prompt
		t.Fatalf("an idle session: %+v", res3)
	}
}

func TestOneMessageWaitsForASessionAndTheOneWhoLeftItMayReplaceIt(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	first, _ := r.submit("s1", "alice", "first text", "key-00000001")
	_, err := r.submit("s1", "bob", "second text", "key-00000002")
	if code(err) != CodeWaitingExists || !strings.Contains(err.Error(), "alice") {
		t.Fatalf("a second writer: %v", err)
	}
	rep, err := r.submit("s1", "alice", "replacement", "key-00000003")
	if err != nil || rep.MessageID == first.MessageID {
		t.Fatalf("replace: %+v %v", rep, err)
	}
	f := r.file("proj")
	if strings.Contains(f, "first text") || !strings.Contains(f, "replacement") || !strings.Contains(f, `"outcome":"replaced"`) {
		t.Errorf("file: %s", f)
	}
	if v, _ := r.e.Waiting("proj", "s1"); v.MessageID != rep.MessageID {
		t.Errorf("view %+v", v)
	}
}

func TestTheSameKeyIsTheSameMessageAndAnotherTextUnderItIsAConflict(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	a, _ := r.submit("s1", "alice", "text one", "key-00000001")
	b, err := r.submit("s1", "alice", "text one", "key-00000001")
	if err != nil || b.MessageID != a.MessageID || !b.Replay {
		t.Fatalf("replay: %+v %v", b, err)
	}
	if _, err := r.submit("s1", "alice", "text two", "key-00000001"); code(err) != CodeKeyConflict {
		t.Errorf("conflict: %v", err)
	}
	// after it was sent, the same key answers the same execution and sends nothing more
	r.host.end("s1", "x1", "completed")
	r.e.Tick(context.Background())
	c, err := r.submit("s1", "alice", "text one", "key-00000001")
	if err != nil || c.MessageID != a.MessageID || c.State != "sent" || c.ExecutionID == "" || r.host.count() != 1 {
		t.Errorf("after the send: %+v %v sends %d", c, err, r.host.count())
	}
}

func TestTheLimits(t *testing.T) {
	r := newRig(t)
	for i := 0; i < PerProjectWaiting; i++ {
		s := fmt.Sprintf("s%d", i)
		r.host.run(s, "x"+s)
		if _, err := r.submit(s, "chat", "text", fmt.Sprintf("key-0000000%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	r.host.run("s9", "xs9")
	if _, err := r.submit("s9", "chat", "text", "key-00000009"); code(err) != CodeLimit {
		t.Errorf("the sixth in a project: %v", err)
	}
	// six in an hour for one session
	r2 := newRig(t)
	for i := 0; i < PerSessionHour; i++ {
		r2.host.run("s1", "x1")
		res, err := r2.submit("s1", "chat", "text", fmt.Sprintf("key-1000000%d", i))
		if err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
		if _, err := r2.e.Resolve(context.Background(), "proj", "s1", res.MessageID, "take_back", "chat"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r2.submit("s1", "chat", "text", "key-10000099"); code(err) != CodeLimit {
		t.Errorf("the seventh in an hour: %v", err)
	}
	r2.advance(61 * time.Minute)
	if _, err := r2.submit("s1", "chat", "text", "key-10000100"); err != nil {
		t.Errorf("after the hour: %v", err)
	}
}

func TestAMessageExpiresAndItsTextIsGone(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	res, _ := r.submit("s1", "chat", secretText, "key-00000001")
	r.advance(DefaultTTL + time.Second)
	r.e.Tick(context.Background())
	if r.host.count() != 0 {
		t.Fatal("an expired message was sent")
	}
	if f := r.file("proj"); strings.Contains(f, "CANARYtext") || !strings.Contains(f, `"outcome":"expired"`) {
		t.Errorf("file: %s", f)
	}
	if _, err := r.e.Resolve(context.Background(), "proj", "s1", res.MessageID, "take_back", "x"); code(err) != CodeExpired {
		t.Errorf("resolve after expiry: %v", err)
	}
	// even a verdict that would send does not send an expired message
	r.host.run("s2", "y1")
	r.submit("s2", "chat", secretText, "key-00000002")
	r.host.end("s2", "y1", "completed")
	r.advance(DefaultTTL + time.Second)
	r.e.Tick(context.Background())
	if r.host.count() != 0 {
		t.Error("a message past its life went out with the verdict")
	}
}

func TestAMessageSurvivesARestartAndAnUnseenExecutionHoldsIt(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	r.submit("s1", "chat", secretText, "key-00000001")
	r.host.run("s2", "y1")
	r.submit("s2", "chat", "second text", "key-00000002")
	r.host.end("s2", "y1", "interrupted")
	r.e.Tick(context.Background())
	// the Bridge restarts: a new engine over the same directory and a host that knows no execution
	h2 := newHost()
	h2.unknown["x1"], h2.unknown["y1"] = true, true
	r.host = h2
	e2 := r.engine()
	if v, ok := e2.Waiting("proj", "s1"); !ok || v.State != StateWaiting {
		t.Fatalf("after the restart: %+v %v", v, ok)
	}
	e2.Tick(context.Background())
	e2.Tick(context.Background())
	if h2.count() != 0 {
		t.Fatal("a message was sent after a restart over an execution nobody knows")
	}
	if v, _ := e2.Waiting("proj", "s1"); v.State != StateHeld || v.Why != "unresolved" {
		t.Errorf("s1: %+v", v)
	}
	if v, _ := e2.Waiting("proj", "s2"); v.State != StateHeld {
		t.Errorf("s2: %+v", v)
	}
}

func TestASessionThatGotAnotherPromptFirstKeepsTheMessageWaitingBehindThatOne(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	r.submit("s1", "chat", "text", "key-00000001")
	r.host.end("s1", "x1", "completed")
	r.host.run("s1", "x2") // somebody sent a prompt in between
	r.host.code = "SESSION_BUSY"
	r.e.Tick(context.Background())
	v, ok := r.e.Waiting("proj", "s1")
	if !ok || v.State != StateWaiting || v.Behind != "x2" {
		t.Fatalf("view %+v %v", v, ok)
	}
	r.host.code = ""
	r.host.end("s1", "x2", "completed")
	r.e.Tick(context.Background())
	if r.host.count() != 1 {
		t.Errorf("sends %d", r.host.count())
	}
}

func TestARefusedSendEndsTheMessageWithTheWord(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	r.submit("s1", "chat", secretText, "key-00000001")
	r.host.end("s1", "x1", "completed")
	r.host.code = "FORBIDDEN"
	r.e.Tick(context.Background())
	if f := r.file("proj"); strings.Contains(f, "CANARYtext") || !strings.Contains(f, `"outcome":"refused:forbidden"`) {
		t.Errorf("file: %s", f)
	}
}

func TestAnIdleSessionGetsTheMessageAtOnceUnderTheCallersKey(t *testing.T) {
	r := newRig(t)
	res, err := r.submit("s1", "chat", "hello", "key-00000001")
	if err != nil || res.State != "sent" || res.ExecutionID == "" || r.host.count() != 1 || r.host.sends[0].key != "key-00000001" {
		t.Fatalf("%+v %v %+v", res, err, r.host.sends)
	}
	if strings.Contains(r.file("proj"), "hello") {
		t.Error("the text of a sent message is in the file")
	}
	again, err := r.submit("s1", "chat", "hello", "key-00000001")
	if err != nil || !again.Replay || again.ExecutionID != res.ExecutionID || r.host.count() != 1 {
		t.Errorf("retry: %+v %v sends %d", again, err, r.host.count())
	}
}

func TestTheTextIsPrintableAndBounded(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	for name, text := range map[string]string{"empty": "", "blank": " \n ", "control": "a\x00b", "escape": "a\x1bb", "bad utf8": "a\xffb"} {
		if _, err := r.submit("s1", "chat", text, "key-"+name+"-0001"); code(err) != CodeText {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := r.submit("s1", "chat", strings.Repeat("a", MaxBytes+1), "key-long-00001"); code(err) != CodeTooLong {
		t.Errorf("too long: %v", err)
	}
	if _, err := r.submit("s1", "chat", strings.Repeat("a", MaxBytes-1)+"\n", "key-ok-000001"); err != nil {
		t.Errorf("the longest: %v", err)
	}
}

func TestTheFileIsPrivateStrictAndAnUnknownFieldIsRefused(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	r.submit("s1", "chat", "text", "key-00000001")
	p := filepath.Join(r.dir, "proj", fileName)
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file %v %v", fi, err)
	}
	di, _ := os.Stat(filepath.Dir(p))
	if di.Mode().Perm() != 0o700 {
		t.Errorf("dir %v", di.Mode().Perm())
	}
	if err := os.WriteFile(p, []byte(`{"v":1,"waiting":[],"done":[],"extra":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.submit("s2", "chat", "text", "key-00000002"); code(err) != CodeUnavailable {
		t.Errorf("a file with an unknown field: %v", err)
	}
	if _, ok := r.e.Waiting("proj", "s1"); ok {
		t.Error("a message was read from a file that is not understood")
	}
}

func TestTheAuditNeverCarriesTheText(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	r.submit("s1", "chat", secretText, "key-00000001")
	r.host.end("s1", "x1", "completed")
	r.e.Tick(context.Background())
	if len(r.events) < 2 {
		t.Fatalf("events %+v", r.events)
	}
	for _, ev := range r.events {
		if strings.Contains(fmt.Sprintf("%+v", ev), "CANARYtext") || ev.Bytes != len(secretText) || ev.SHA8 == "" {
			t.Errorf("event %+v", ev)
		}
	}
}

func TestConcurrentSubmitsAndTicksAreSafe(t *testing.T) {
	r := newRig(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		s := fmt.Sprintf("s%d", i)
		r.host.run(s, "x"+s)
		wg.Add(2)
		go func() { defer wg.Done(); r.submit(s, "chat", "text", "key-conc-"+s) }()
		go func() {
			defer wg.Done()
			r.host.end(s, "x"+s, "completed")
			r.e.Tick(context.Background())
		}()
	}
	wg.Wait()
	for i := 0; i < 3; i++ {
		r.e.Tick(context.Background())
	}
	if n := r.host.count(); n > 8 {
		t.Errorf("sends %d for 8 messages", n)
	}
}

// FIX-2461 (task #2479, review #2473 P2-1): a message that loses the race on an idle session waits behind the execution that won it; it never records a retryable refusal under its key.
func TestAMessageThatLosesTheRaceOnAnIdleSessionWaitsBehindTheNewExecution(t *testing.T) {
	r := newRig(t)
	r.host.raced = "x-raced"
	res, err := r.submit("s1", "chat", secretText, "key-00000001")
	if err != nil || res.State != StateWaiting || res.Behind != "x-raced" {
		t.Fatalf("the lost race: %+v %v", res, err)
	}
	if f := r.file("proj"); strings.Contains(f, "refused") || strings.Contains(f, `"done":[{`) {
		t.Errorf("a refusal was recorded under the key: %s", f)
	}
	again, err := r.submit("s1", "chat", secretText, "key-00000001")
	if err != nil || again.MessageID != res.MessageID || !again.Replay || again.State != StateWaiting {
		t.Errorf("the retry: %+v %v", again, err)
	}
	r.host.end("s1", "x-raced", "completed")
	r.e.Tick(context.Background())
	if r.host.count() != 1 || r.host.sends[0].text != secretText {
		t.Errorf("after the winner ended: sends %v", r.host.sends)
	}
}

func TestABusyRefusalWithNothingRunningDoesNotBurnTheKey(t *testing.T) {
	r := newRig(t)
	r.host.code = "SESSION_BUSY" // busy for a moment that is already over: nothing is running when we look again
	if _, err := r.submit("s1", "chat", secretText, "key-00000001"); err == nil || !strings.Contains(err.Error(), "SESSION_BUSY") {
		t.Fatalf("the refusal: %v", err)
	}
	if f := r.file("proj"); strings.Contains(f, "refused") {
		t.Errorf("the retryable refusal is in the file: %s", f)
	}
	r.host.code = ""
	res, err := r.submit("s1", "chat", secretText, "key-00000001")
	if err != nil || res.State != "sent" || r.host.count() != 1 || res.Replay {
		t.Errorf("the retry: %+v %v sends %d", res, err, r.host.count())
	}
	// and the refusal did not count against the hourly limits
	for i := 0; i < PerSessionHour-1; i++ {
		r.host.run("s1", "y")
		res, err := r.submit("s1", "chat", "text", fmt.Sprintf("key-2000000%d", i))
		if err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
		r.e.Resolve(context.Background(), "proj", "s1", res.MessageID, "take_back", "chat")
	}
}

// FIX-2461 (review #2473 P3-3): the race guards behind "never twice" each have a test with a host that holds a call open.

func (r *rig) gateSend() (in, out chan struct{}) {
	in, out = make(chan struct{}), make(chan struct{})
	r.host.mu.Lock()
	r.host.sendIn, r.host.sendOut = in, out
	r.host.mu.Unlock()
	return
}

// a message ready to go: waiting behind x1 which is completed
func (r *rig) ready(session string) Result {
	r.host.run(session, "x-"+session)
	res, err := r.submit(session, "chat", secretText, "key-"+session+"-0001")
	if err != nil {
		r.t.Fatal(err)
	}
	r.host.end(session, "x-"+session, "completed")
	return res
}

func TestWhileASendIsOpenNothingElseSendsResolvesOrExpiresTheMessage(t *testing.T) {
	r := newRig(t)
	res := r.ready("s1")
	in, out := r.gateSend()
	done := make(chan struct{})
	go func() { r.e.Tick(context.Background()); close(done) }()
	<-in // the first tick is inside Send
	// a second tick decides to send the same message: it must not enter Send
	go r.e.Tick(context.Background())
	select {
	case <-in:
		t.Fatal("a second send of the same message started while the first was open")
	case <-time.After(150 * time.Millisecond):
	}
	// Chat cannot take it back or send it now while it is being sent
	if _, err := r.e.Resolve(context.Background(), "proj", "s1", res.MessageID, "take_back", "other"); code(err) != CodeUnavailable {
		t.Errorf("take_back during the send: %v", err)
	}
	// and the clock running out does not end it as expired: the send is the verdict
	r.advance(DefaultTTL + time.Minute)
	r.e.Tick(context.Background())
	out <- struct{}{}
	<-done
	if f := r.file("proj"); !strings.Contains(f, `"outcome":"sent"`) || strings.Contains(f, `"outcome":"expired"`) {
		t.Errorf("the message ended wrongly: %s", f)
	}
	if r.host.count() != 1 {
		t.Errorf("sends %d", r.host.count())
	}
}

func TestAMessageTakenBackWhileTheVerdictIsBeingReadIsNotSent(t *testing.T) {
	r := newRig(t)
	res := r.ready("s1")
	in, out := make(chan struct{}), make(chan struct{})
	r.host.mu.Lock()
	r.host.stateIn, r.host.stateOut = in, out
	r.host.mu.Unlock()
	done := make(chan struct{})
	go func() { r.e.Tick(context.Background()); close(done) }()
	<-in // the tick is reading the state of the execution
	if _, err := r.e.Resolve(context.Background(), "proj", "s1", res.MessageID, "take_back", "other"); err != nil {
		t.Fatal(err)
	}
	out <- struct{}{}
	<-done
	if r.host.count() != 0 {
		t.Errorf("a message that was taken back was sent: %v", r.host.sends)
	}
}

func TestAResolveNeedsTheSessionOfTheMessageAndAnExpiredMessageDoesNotShow(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	res, _ := r.submit("s1", "chat", secretText, "key-00000001")
	if _, err := r.e.Resolve(context.Background(), "proj", "s2", res.MessageID, "take_back", "other"); code(err) != CodeNotFound {
		t.Errorf("take_back through another session: %v", err)
	}
	if _, ok := r.e.Waiting("proj", "s1"); !ok {
		t.Fatal("the message does not show")
	}
	r.advance(DefaultTTL + time.Second) // no tick has run: the view itself must not show a message past its life
	if _, ok := r.e.Waiting("proj", "s1"); ok {
		t.Error("an expired message shows")
	}
}

func TestSendNowThatMeetsABusySessionLeavesTheMessageHeld(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	res, _ := r.submit("s1", "chat", secretText, "key-00000001")
	r.host.end("s1", "x1", "interrupted")
	r.e.Tick(context.Background())
	r.host.code = "SESSION_BUSY"
	if _, err := r.e.Resolve(context.Background(), "proj", "s1", res.MessageID, "send_now", "other"); err == nil {
		t.Fatal("send_now over a busy session did not fail")
	}
	if v, ok := r.e.Waiting("proj", "s1"); !ok || v.State != StateHeld {
		t.Errorf("the message after the busy refusal: %+v %v", v, ok)
	}
	r.host.code = ""
	if got, err := r.e.Resolve(context.Background(), "proj", "s1", res.MessageID, "send_now", "other"); err != nil || got.State != "sent" {
		t.Errorf("send_now afterwards: %+v %v", got, err)
	}
}

func TestTheStoreRefusesWhatIsNotAPlainFileAndKeepsTheDoneListBounded(t *testing.T) {
	r := newRig(t)
	st := store{dir: r.dir}
	var rec record
	for i := 0; i < maxDone+50; i++ {
		rec.Done = append(rec.Done, Done{ID: fmt.Sprintf("msg_%016x", i), Session: "s1"})
	}
	if err := st.save("proj", rec); err != nil {
		t.Fatal(err)
	}
	got, err := st.load("proj")
	if err != nil || len(got.Done) != maxDone || got.Done[len(got.Done)-1].ID != fmt.Sprintf("msg_%016x", maxDone+49) {
		t.Fatalf("the done list: %d %v", len(got.Done), err)
	}
	p := filepath.Join(r.dir, "proj", fileName)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0o700); err != nil { // a directory where the file belongs
		t.Fatal(err)
	}
	if _, err := st.load("proj"); err == nil {
		t.Error("a directory was read as the file")
	}
	os.Remove(p)
	valid := filepath.Join(r.dir, "valid.json") // a link to a perfectly good record is still a link
	if err := st.save("other", record{}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(r.dir, "other", fileName), valid); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(valid, p); err != nil {
		t.Fatal(err)
	}
	if _, err := st.load("proj"); err == nil {
		t.Error("a link was read as the file")
	}
}

func TestTheTextHasNoLineSeparatorOrNoBreakSpace(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	for name, text := range map[string]string{"line separator": "a b", "paragraph separator": "a b", "no-break space": "a b"} {
		if _, err := r.submit("s1", "chat", text, "key-"+name[:4]+"-0001"); code(err) != CodeText {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := r.submit("s1", "chat", "tab\tand\nline\r\nbreaks and spaces", "key-fine-00001"); err != nil {
		t.Errorf("ordinary text: %v", err)
	}
}

// A message that another tick has just held is not sent by a tick that read a stale "completed": the state is looked at again before the send.
func TestAMessageHeldWhileAnotherTickReadsACompletedVerdictIsNotSent(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	r.submit("s1", "chat", secretText, "key-00000001")
	in, out := make(chan struct{}), make(chan struct{})
	r.host.mu.Lock()
	r.host.stateIn, r.host.stateOut = in, out
	r.host.mu.Unlock()
	done := make(chan struct{})
	go func() { r.e.Tick(context.Background()); close(done) }()
	<-in // tick 1 is about to read the execution's state
	r.host.end("s1", "x1", "interrupted")
	r.e.Tick(context.Background()) // tick 2 sees the interrupt and holds the message
	if v, _ := r.e.Waiting("proj", "s1"); v.State != StateHeld {
		t.Fatalf("tick 2 did not hold it: %+v", v)
	}
	r.host.end("s1", "x1", "completed") // tick 1 now reads a verdict that is stale
	out <- struct{}{}
	<-done
	if r.host.count() != 0 {
		t.Errorf("a held message was sent by a stale verdict: %v", r.host.sends)
	}
}

// ADR-044 P1: a message carries its owner. The fixed owner's is not written (a file of today is byte-identical to one of before); a person's is written and read back; a file that names a
// second owner is refused whole (nothing is switched on), and the Done line keeps the owner too.
func TestAMessageCarriesItsOwnerAndTheFixedOwnerIsNeverWritten(t *testing.T) {
	r := newRig(t)
	r.host.run("s1", "x1")
	if _, err := r.submit("s1", "chat", secretText, "key-00000001"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.file("proj"), `"owner"`) {
		t.Errorf("the fixed owner was written: %s", r.file("proj"))
	}
	if v, ok := r.e.Waiting("proj", "s1"); !ok || v.Owner != "default" {
		t.Errorf("the view says owner %q (%v), want the fixed owner", v.Owner, ok)
	}
	// a person's message: the file says whose, the view says whose
	if _, err := r.e.Submit(context.Background(), Request{Project: "proj", Session: "s2", From: "chat", Text: "hello there", Key: "key-00000002", Owner: "elif"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.file("proj"), `"owner":"elif"`) {
		t.Errorf("the owner of a person's message is not in the file: %s", r.file("proj"))
	}
	// this Bridge refuses to load a file that names a second owner
	r2 := &rig{t: t, dir: r.dir, host: r.host, now: r.now}
	r2.e = r2.engine()
	if _, ok := r2.e.Waiting("proj", "s2"); ok {
		t.Error("a file with a second owner was read")
	}
	// the Done line names an owner too, and a second one is refused as well
	st := store{dir: t.TempDir()}
	if err := st.save("p3", record{V: fileVersion, Done: []Done{{ID: "msg_0000000000000001", Session: "s1", Outcome: "taken_back", Owner: "elif"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.load("p3"); err == nil {
		t.Error("a Done line with a second owner was read")
	}
}
