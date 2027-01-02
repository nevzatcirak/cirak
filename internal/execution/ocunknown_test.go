package execution

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// OC-UNKNOWN (#3214): a run that natively works is never called unknown because ONE look could not read the history. The live shape: a session with long turns, the prompt sent, OpenCode has
// not written the new user message yet, so the reconciliation walks the old turns page after page and answers "beyond the bounded window" (or fails on size or time); #3182 no longer ends
// the run for it, but the state jumped to unknown for minutes.

// lateUser is a pager that hides the turn's user message (OpenCode writes it a moment after it has accepted the prompt).
type lateUser struct {
	*pagedRunner
	hide atomic.Bool
}

func (l *lateUser) HistoryPage(ctx context.Context, id string, limit int, before string) ([]opencode.Message, string, error) {
	msgs, next, err := l.pagedRunner.HistoryPage(ctx, id, limit, before)
	if err != nil || !l.hide.Load() {
		return msgs, next, err
	}
	var out []opencode.Message
	for _, m := range msgs {
		if m.Info.ID == l.fake.mid && m.Info.Role == "user" {
			continue
		}
		out = append(out, m)
	}
	return out, next, nil
}

func oldTurns(n int) []opencode.Message {
	out := make([]opencode.Message, n)
	for i := range out {
		out[i].Info.ID, out[i].Info.Role, out[i].Info.SessionID = "msg_old"+strconv.Itoa(100000+i), "user", "ses_test"
	}
	return out
}

func longSession(t *testing.T, body func(l *lateUser, m *Manager, id string)) {
	t.Helper()
	longSessionWith(t, LivenessConfig{}, body)
}

func longSessionWith(t *testing.T, cfg LivenessConfig, body func(l *lateUser, m *Manager, id string)) {
	t.Helper()
	old := probeHistoryMaxPages
	probeHistoryMaxPages = 3 // the bound is the test's: a session of four pages is "long" here
	defer func() { probeHistoryMaxPages = old }()
	synctest.Test(t, func(t *testing.T) {
		f := &fake{status: "idle"}
		f.messages = oldTurns(4 * probeHistoryPage)
		l := &lateUser{pagedRunner: &pagedRunner{fake: f}}
		m := NewWithLiveness(l, cfg)
		defer m.Close()
		x, err := m.Send(context.Background(), "ses_test", "prompt", "ocunk-key-00001")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		body(l, m, x.ID)
	})
}

func TestABusyRunWhoseHistoryCannotBeReadKeepsItsStateAndSaysTheLookFailed(t *testing.T) {
	longSession(t, func(l *lateUser, m *Manager, id string) {
		busyNow(l.fake)
		l.hide.Store(true)
		time.Sleep(25 * time.Second)
		synctest.Wait()
		got := ocGet(t, m, id)
		if got.State == "unknown" || got.Unresolved != nil || got.Error != "" {
			t.Fatalf("a run that natively works was called unknown: %+v", got)
		}
		if got.Liveness == nil || got.Liveness.NativeStatus != "unavailable" || got.Liveness.LastLookFailed != "beyond_window" {
			t.Fatalf("the liveness does not say that the last look failed: %+v", got.Liveness)
		}
		if got.Liveness.StallSuspected {
			t.Errorf("an unreadable history is not a stall: %+v", got.Liveness)
		}
		// native says it works: a look that could not read is not a quiet look (it must not advance the no-progress bound)
		if x := m.find2(id); x == nil || !x.lastAlive || x.quietLooks != 0 {
			t.Errorf("an unreadable look of a busy run counted as quiet")
		}
		// the user message appears: the next look reads it and the mark is gone
		l.hide.Store(false)
		time.Sleep(10 * time.Second)
		synctest.Wait()
		got = ocGet(t, m, id)
		if got.State != "running" || got.Liveness == nil || got.Liveness.LastLookFailed != "" {
			t.Errorf("after a good look: %+v / %+v", got.State, got.Liveness)
		}
	})
}

func TestAnUnreadableHistoryStillMakesUnknownWhenNativeIsNotBusyOrWatchingHasEnded(t *testing.T) {
	longSession(t, func(l *lateUser, m *Manager, id string) { // native idle or absent: the harness gives no sign of work
		locked(l.fake, func() { l.fake.missing = true })
		l.hide.Store(true)
		time.Sleep(25 * time.Second)
		synctest.Wait()
		if got := ocGet(t, m, id); got.State != "unknown" {
			t.Fatalf("native absent and the history unreadable: %+v", got)
		}
	})
	longSessionWith(t, LivenessConfig{MonitorMaxS: 600}, func(l *lateUser, m *Manager, id string) { // the watching is over (the monitor window passed): as before
		busyNow(l.fake)
		l.hide.Store(true)
		time.Sleep(11 * time.Minute)
		synctest.Wait()
		got := ocGet(t, m, id)
		if got.MonitorEndedAt == nil {
			t.Fatalf("the fixture did not end the monitor: %+v", got)
		}
		if got.State != "unknown" {
			t.Fatalf("watching ended: %+v", got)
		}
	})
}

// a page that is too large is read again in smaller pieces (a long turn whose messages carry big outputs must not fall out of the window)
func TestAPageTooLargeIsReadAgainInSmallerPieces(t *testing.T) {
	f := &fake{status: "idle", mid: "msg_user"}
	user := opencode.Message{}
	user.Info.ID, user.Info.Role, user.Info.SessionID = "msg_user", "user", "ses_test"
	f.messages = append(f.messages, user)
	for i := 0; i < 120; i++ {
		a := opencode.Message{}
		a.Info.ID, a.Info.Role, a.Info.SessionID, a.Info.ParentID = "msg_a"+strconv.Itoa(100000+i), "assistant", "ses_test", "msg_user"
		f.messages = append(f.messages, a)
	}
	p := &bigPages{pagedRunner: &pagedRunner{fake: f}, maxLimit: 12}
	msgs, err := readTurnHistory(context.Background(), p, "ses_test", "msg_user")
	if err != nil || len(msgs) != 121 {
		t.Fatalf("%d messages, %v", len(msgs), err)
	}
	// a page that is too large even at the smallest size is unavailable, not looped on
	p = &bigPages{pagedRunner: &pagedRunner{fake: f}, maxLimit: 0}
	if _, err := readTurnHistory(context.Background(), p, "ses_test", "msg_user"); !errors.Is(err, opencode.ErrResponseTooLarge) {
		t.Fatalf("too large at every size: %v", err)
	}
}

type bigPages struct {
	*pagedRunner
	maxLimit int
}

func (b *bigPages) HistoryPage(ctx context.Context, id string, limit int, before string) ([]opencode.Message, string, error) {
	if limit > b.maxLimit {
		return nil, "", opencode.ErrResponseTooLarge
	}
	return b.pagedRunner.HistoryPage(ctx, id, limit, before)
}

func (m *Manager) find2(id string) *run {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runs[id]
}
