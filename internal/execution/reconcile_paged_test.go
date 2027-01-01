package execution

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// BUG-UNKNOWN-BUSY (#993): the live shape. The native turn finished (the session is idle, the last assistant message of the turn is
// final) but the reconciler could not read the native history, so the execution stayed UNKNOWN and the session stayed busy for ever,
// while the paged read (read_session_history) of the same session worked. The unpaged GET /session/<id>/message is the read that
// fails on a long session (the 8 MiB response cap, or the 5 s probe window), so the fake refuses it above tooLarge messages and
// serves HistoryPage the way the installed API does: the newest `limit` messages before the cursor, chronological inside the page,
// X-Next-Cursor naming the oldest message of the page when older ones remain.
type pagedRunner struct {
	*fake
	tooLarge  int
	pageCalls atomic.Int64
	pageErr   error // returned by HistoryPage once armed: observeTurn arms it after Send, so admission is not affected
	armed     atomic.Bool
}

func (p *pagedRunner) History(ctx context.Context, id string) ([]opencode.Message, error) {
	p.fake.mu.Lock()
	n := len(p.fake.messages)
	p.fake.mu.Unlock()
	if n > p.tooLarge {
		return nil, opencode.ErrResponseTooLarge
	}
	return p.fake.History(ctx, id)
}

func (p *pagedRunner) HistoryPage(_ context.Context, _ string, limit int, before string) ([]opencode.Message, string, error) {
	p.pageCalls.Add(1)
	if p.pageErr != nil && p.armed.Load() {
		return nil, "", p.pageErr
	}
	p.fake.mu.Lock()
	defer p.fake.mu.Unlock()
	end := len(p.fake.messages)
	if before != "" {
		end = -1
		for i, m := range p.fake.messages {
			if m.Info.ID == before {
				end = i
			}
		}
		if end < 0 {
			return nil, "", fmt.Errorf("unknown cursor")
		}
	}
	start := max(end-limit, 0)
	next := ""
	if start > 0 {
		next = p.fake.messages[start].Info.ID
	}
	return append([]opencode.Message(nil), p.fake.messages[start:end]...), next, nil
}

// turnSteps appends n assistant steps of one turn (each a native assistant message, finished with "tool-calls"), then the final one.
func turnSteps(f *fake, mid string, n int, final string) {
	for i := 0; i < n; i++ {
		assistant(f, mid, int64(10+i), int64(11+i), "tool-calls", "")
	}
	assistant(f, mid, int64(10+n), int64(11+n), final, "")
}

func TestANativelyFinishedLongTurnLeavesUnknownThroughPagedHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{status: "idle"}
		p := &pagedRunner{fake: f, tooLarge: 40}
		m := NewWithTiming(p, 2*time.Second, 500*time.Millisecond)
		defer m.Close()
		x, err := m.Send(context.Background(), "ses_test", "prompt", "paged-key-0001")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		// a long agentic turn: far more messages than one page, and more than the unpaged read can carry
		turnSteps(f, f.mid, 130, "stop")
		time.Sleep(3 * time.Second) // past the monitor window: MONITOR_EXPIRED
		synctest.Wait()
		got, err := m.Get(context.Background(), x.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != "completed" || got.Unresolved != nil || got.Ended == nil {
			t.Fatalf("a natively finished turn stayed unresolved: state %q error %q unresolved %+v", got.State, got.Error, got.Unresolved)
		}
		if held, _ := m.SessionGuard("ses_test"); held {
			t.Fatal("the session guard was not released")
		}
	})
}

// observe runs one turn over a pagedRunner and returns the execution after the monitor window.
func observeTurn(t *testing.T, p *pagedRunner, turn func(f *fake, mid string)) (Execution, *Manager) {
	t.Helper()
	var got Execution
	var m *Manager
	synctest.Test(t, func(t *testing.T) {
		m = NewWithTiming(p, 2*time.Second, 500*time.Millisecond)
		defer m.Close()
		x, err := m.Send(context.Background(), "ses_test", "prompt", "paged-key-"+strconv.Itoa(int(time.Now().UnixNano()%100000)))
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		p.armed.Store(true)
		turn(p.fake, p.fake.mid)
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if got, err = m.Get(context.Background(), x.ID); err != nil {
			t.Fatal(err)
		}
	})
	return got, m
}

// The read stops at the page that holds the turn's user message: a short turn costs one page, a turn of three pages costs three.
func TestTheReadStopsAtThePageOfTheUserMessage(t *testing.T) {
	f := &fake{status: "idle", mid: "msg_user"}
	user := opencode.Message{}
	user.Info.ID, user.Info.Role, user.Info.SessionID = "msg_user", "user", "ses_test"
	f.messages = append(f.messages, user)
	turnSteps(f, "msg_user", 3, "stop")
	old := make([]opencode.Message, 500) // older turns the reconciliation must never download
	for i := range old {
		old[i].Info.ID, old[i].Info.Role, old[i].Info.SessionID = fmt.Sprintf("msg_old%04d", i), "user", "ses_test"
	}
	f.messages = append(old, f.messages...)
	p := &pagedRunner{fake: f}
	if _, err := readTurnHistory(context.Background(), p, "ses_test", "msg_user"); err != nil || p.pageCalls.Load() != 1 {
		t.Fatalf("%d page reads, %v", p.pageCalls.Load(), err)
	}
	p.pageCalls.Store(0)
	turnSteps(f, "msg_user", 2*probeHistoryPage, "stop")
	if _, err := readTurnHistory(context.Background(), p, "ses_test", "msg_user"); err != nil || p.pageCalls.Load() != 3 {
		t.Fatalf("%d page reads for a turn of 2.x pages, %v", p.pageCalls.Load(), err)
	}
}

// A turn that spans several pages is assembled chronologically and its user message found.
func TestATurnSpanningManyPagesIsFoundAndCompleted(t *testing.T) {
	p := &pagedRunner{fake: &fake{status: "idle"}, tooLarge: 0}
	got, _ := observeTurn(t, p, func(f *fake, mid string) { turnSteps(f, mid, 4*probeHistoryPage+7, "stop") })
	if got.State != "completed" {
		t.Fatalf("state %q (%s)", got.State, got.Error)
	}
}

// Idle is not proof. A long turn whose newest message is not final stays unknown, and the guard stays held.
func TestAPagedReadStillNeedsTheFinalMessage(t *testing.T) {
	p := &pagedRunner{fake: &fake{status: "idle"}, tooLarge: 0}
	got, m := observeTurn(t, p, func(f *fake, mid string) { turnSteps(f, mid, 130, "length") })
	if got.State != "unknown" || got.Ended != nil {
		t.Fatalf("a turn without a final message was promoted: %+v", got)
	}
	if held, _ := m.SessionGuard("ses_test"); !held {
		t.Fatal("the guard of an unknown execution was released")
	}
}

// A turn whose user message is beyond the bounded window is unavailable, never decided from the newest pages alone.
func TestAUserMessageBeyondTheWindowIsUnavailableNotGuessed(t *testing.T) {
	old := probeHistoryMaxPages
	probeHistoryMaxPages = 2
	defer func() { probeHistoryMaxPages = old }()
	p := &pagedRunner{fake: &fake{status: "idle"}, tooLarge: 0}
	got, m := observeTurn(t, p, func(f *fake, mid string) { turnSteps(f, mid, 3*probeHistoryPage, "stop") })
	if got.State != "unknown" || got.Error != "UNKNOWN_OUTCOME: native history unavailable" {
		t.Fatalf("state %q error %q", got.State, got.Error)
	}
	if held, _ := m.SessionGuard("ses_test"); !held {
		t.Fatal("the guard was released without evidence")
	}
	if n := p.pageCalls.Load(); n > 2*8 {
		t.Fatalf("%d page reads: the walk is not bounded", n)
	}
}

// A page read that fails keeps the execution unknown and holds the guard; a runner that cannot page keeps the unpaged read.
func TestAFailedPageReadIsUnavailable(t *testing.T) {
	p := &pagedRunner{fake: &fake{status: "idle"}, tooLarge: 0, pageErr: opencode.ErrTransport}
	got, m := observeTurn(t, p, func(f *fake, mid string) { turnSteps(f, mid, 3, "stop") })
	if got.State != "unknown" || got.Ended != nil {
		t.Fatalf("state %q", got.State)
	}
	if held, _ := m.SessionGuard("ses_test"); !held {
		t.Fatal("the guard was released")
	}
}

func TestReadTurnHistoryAssemblesChronologically(t *testing.T) {
	f := &fake{status: "idle"}
	f.mid = "msg_user"
	user := opencode.Message{}
	user.Info.ID, user.Info.Role, user.Info.SessionID = "msg_user", "user", "ses_test"
	f.messages = append(f.messages, user)
	turnSteps(f, "msg_user", 120, "stop")
	p := &pagedRunner{fake: f, tooLarge: 0}
	got, err := readTurnHistory(context.Background(), p, "ses_test", "msg_user")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(f.messages) {
		t.Fatalf("%d of %d messages", len(got), len(f.messages))
	}
	for i := range got {
		if got[i].Info.ID != f.messages[i].Info.ID {
			t.Fatalf("message %d is %s, want %s", i, got[i].Info.ID, f.messages[i].Info.ID)
		}
	}
	// no pager: the unpaged read is used unchanged
	if all, err := readTurnHistory(context.Background(), f, "ses_test", "msg_user"); err != nil || len(all) != len(f.messages) {
		t.Fatalf("unpaged: %d messages, %v", len(all), err)
	}
}

func TestHistoryFailureClassesAreClosedWords(t *testing.T) {
	for err, want := range map[error]string{
		opencode.ErrResponseTooLarge:         "response_too_large",
		errHistoryDepth:                      "beyond_window",
		context.DeadlineExceeded:             "timeout",
		&opencode.HTTPError{Status: 503}:     "http_status_5xx",
		&opencode.HTTPError{Status: 404}:     "http_status_4xx",
		opencode.ErrTransport:                "transport",
		opencode.ErrInvalidResponse:          "invalid_response",
		fmt.Errorf("secret /home/x/y token"): "other",
	} {
		if got := historyFailureClass(err); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}

// A probe repeats every interval: the failure class is logged once per run, in a closed word, with no content.
func TestAHistoryReadFailureIsLoggedOncePerClass(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	p := &pagedRunner{fake: &fake{status: "idle"}, pageErr: opencode.ErrResponseTooLarge}
	observeTurn(t, p, func(f *fake, mid string) { turnSteps(f, mid, 3, "stop") })
	got := buf.String()
	if n := strings.Count(got, "event=history_read_failed"); n != 1 || !strings.Contains(got, "class=response_too_large") {
		t.Fatalf("log lines %d:\n%s", n, got)
	}
	if strings.Contains(got, "msg_") || strings.Contains(got, "ses_") {
		t.Fatalf("a native identifier reached the log:\n%s", got)
	}
}

// Only the user message of this session ends the walk: an assistant message or another session's message with the same ID does not.
func TestOnlyThisSessionsUserMessageEndsTheWalk(t *testing.T) {
	mk := func(session, role string) []opencode.Message {
		m := opencode.Message{}
		m.Info.ID, m.Info.Role, m.Info.SessionID = "msg_user", role, session
		return []opencode.Message{m}
	}
	if !holdsUserMessage(mk("ses_test", "user"), "ses_test", "msg_user") {
		t.Fatal("the user message of this session was not recognised")
	}
	for name, page := range map[string][]opencode.Message{"assistant": mk("ses_test", "assistant"), "other session": mk("ses_other", "user")} {
		if holdsUserMessage(page, "ses_test", "msg_user") {
			t.Errorf("%s message ended the walk", name)
		}
	}
}
