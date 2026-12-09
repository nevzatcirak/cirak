package execution

import (
	"context"
	"fmt"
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
	pageErr   error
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
	if p.pageErr != nil {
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

// steps appends n assistant steps of one turn (each a native assistant message, finished with "tool-calls"), then the final one.
func steps(f *fake, mid string, n int, final string) {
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
		steps(f, f.mid, 130, "stop")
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
