package mcp

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"
)

// ADR-037 S2: the dashboard's ClaudeHolderSource answer is the Claude adapter's single-writer scan (ADR-035 section 4 S3) for a LISTED session's own directory,
// kept for a few seconds so that a page poll does not repeat a process scan, and "unknown" whenever the adapter cannot say.

type holderClaude struct {
	*fakeClaude
	mu    sync.Mutex
	word  string
	dirs  []string
	uuids []string
	pids  []int
	other string
}

func (h *holderClaude) HolderState(_ context.Context, uuid, dir string) (string, []int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dirs = append(h.dirs, dir)
	h.uuids = append(h.uuids, uuid)
	return h.word, h.pids
}

func first(w string, _ []int) string { return w }

func holderRig(t *testing.T, word string) (*dashSource, *holderClaude, func(time.Duration)) {
	t.Helper()
	s, _ := newDashServer(t, []string{claudeGlobal}, nil)
	hc := &holderClaude{fakeClaude: newFakeClaude(), word: word}
	s.Claude = hc
	d := s.DashboardSource(nil).(*dashSource)
	now := time.Unix(1_700_000_000, 0)
	d.now = func() time.Time { return now }
	return d, hc, func(by time.Duration) { now = now.Add(by) }
}

func TestClaudeHolderAsksTheScanForTheListedSessionsDirectory(t *testing.T) {
	for _, word := range []string{"none", "found", "unknown"} {
		d, hc, _ := holderRig(t, word)
		if got := first(d.ClaudeHolder(context.Background(), "claudecode", claudeUUID)); got != word {
			t.Errorf("harness says %q: %q", word, got)
		}
		if len(hc.dirs) != 1 || hc.dirs[0] != "/srv/proj" {
			t.Errorf("the scan was asked for %v, want the listed session's directory", hc.dirs)
		}
	}
}

func TestClaudeHolderNeverAnswersNoneForWhatItCannotCheck(t *testing.T) {
	d, hc, _ := holderRig(t, "none")
	ctx := context.Background()
	for name, c := range map[string][2]string{"an unlisted session": {"claudecode", "00000000-0000-4000-8000-000000000009"}, "an OpenCode session": {"opencode", claudeUUID}, "a bad id": {"claudecode", "../x"}, "an empty id": {"claudecode", ""}} {
		if got := first(d.ClaudeHolder(ctx, c[0], c[1])); got != "unknown" {
			t.Errorf("%s: %q, want unknown", name, got)
		}
	}
	if len(hc.dirs) != 0 {
		t.Errorf("the scan ran for something that is not a listed Claude session: %v", hc.dirs)
	}
	// an adapter without the capability, and one that answers with anything but the three words
	s, _ := newDashServer(t, []string{claudeGlobal}, nil)
	s.Claude = newFakeClaude()
	if got := first(s.DashboardSource(nil).(*dashSource).ClaudeHolder(ctx, "claudecode", claudeUUID)); got != "unknown" {
		t.Errorf("an adapter without the scan: %q, want unknown", got)
	}
	d2, _, _ := holderRig(t, "<script>")
	if got := first(d2.ClaudeHolder(ctx, "claudecode", claudeUUID)); got != "unknown" {
		t.Errorf("an adapter answering with text: %q, want unknown", got)
	}
}

func TestClaudeHolderIsKeptForAFewSecondsPerSession(t *testing.T) {
	d, hc, advance := holderRig(t, "none")
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		d.ClaudeHolder(ctx, "claudecode", claudeUUID)
	}
	if len(hc.dirs) != 1 {
		t.Fatalf("five polls inside the window ran %d scans, want 1", len(hc.dirs))
	}
	advance(claudeHolderTTL - time.Millisecond)
	d.ClaudeHolder(ctx, "claudecode", claudeUUID)
	if len(hc.dirs) != 1 {
		t.Fatalf("just inside the window: %d scans", len(hc.dirs))
	}
	advance(2 * time.Millisecond)
	hc.mu.Lock()
	hc.word = "found"
	hc.mu.Unlock()
	if got := first(d.ClaudeHolder(ctx, "claudecode", claudeUUID)); got != "found" || len(hc.dirs) != 2 {
		t.Fatalf("after the window: %q after %d scans, want found after 2", got, len(hc.dirs))
	}
}

// D74: the scan is asked with the listed session's id (the single_user session-id scan) and its directory; the holders' pids come back with "found" only.
func TestClaudeHolderPassesTheSessionIDAndKeepsPIDsOnlyWithFound(t *testing.T) {
	d, hc, advance := holderRig(t, "found")
	hc.pids = []int{4242, 4343}
	ctx := context.Background()
	w, pids := d.ClaudeHolder(ctx, "claudecode", claudeUUID)
	if w != "found" || !reflect.DeepEqual(pids, []int{4242, 4343}) {
		t.Fatalf("found: %q %v", w, pids)
	}
	if len(hc.uuids) != 1 || hc.uuids[0] != claudeUUID {
		t.Fatalf("the scan was asked for %v, want the session id", hc.uuids)
	}
	// cached with the pids
	if w, pids := d.ClaudeHolder(ctx, "claudecode", claudeUUID); w != "found" || len(pids) != 2 || len(hc.uuids) != 1 {
		t.Fatalf("cached: %q %v (%d scans)", w, pids, len(hc.uuids))
	}
	for _, word := range []string{"none", "unknown", "busy"} {
		advance(claudeHolderTTL + time.Millisecond)
		hc.mu.Lock()
		hc.word = word
		hc.mu.Unlock()
		if _, pids := d.ClaudeHolder(ctx, "claudecode", claudeUUID); pids != nil {
			t.Errorf("%q carried pids %v", word, pids)
		}
	}
}
