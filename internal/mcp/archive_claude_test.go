package mcp

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-025 A1 (D77): archive_session / unarchive_session for a Claude Code session, against fakes. The same mode, root and ACL guards as an OpenCode
// session, plus the Bridge's idle (the lifecycle reservation of the Claude executor) and the single-writer scan: "found" is SESSION_BUSY
// interactive_holder (no pid), anything but "none" is FORBIDDEN holder_scan_unknown. The overlay entry is claudecode:<uuid>.

type archClaude struct {
	*fakeClaude
	mu       sync.Mutex
	word     string
	pids     []int
	scans    [][2]string // (uuid, dir) of every scan
	busy     bool        // a Bridge run holds the session's guard
	reserved map[string]int
	held     map[string]bool
}

func (a *archClaude) HolderState(_ context.Context, uuid, dir string) (string, []int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.scans = append(a.scans, [2]string{uuid, dir})
	return a.word, a.pids
}

func (a *archClaude) ReserveLifecycle(session string) (func(), error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy || a.held[session] {
		return nil, execution.Fail("SESSION_BUSY", "session has an active or uncertain execution or a lifecycle change in flight")
	}
	a.reserved[session]++
	a.held[session] = true
	return func() { a.mu.Lock(); delete(a.held, session); a.mu.Unlock() }, nil
}

func (a *archClaude) set(f func(*archClaude)) { a.mu.Lock(); f(a); a.mu.Unlock() }

func newClaudeArchEnv(t *testing.T) (*archEnv, *archClaude) {
	t.Helper()
	e := newArchEnv(t, nil)
	fc := newFakeClaude()
	fc.sess[0].Root = e.root
	ac := &archClaude{fakeClaude: fc, word: "none", reserved: map[string]int{}, held: map[string]bool{}}
	policy, err := security.New([]string{e.root}, []string{"ses_arch1", claudeGlobal})
	if err != nil {
		t.Fatal(err)
	}
	e.s.Claude, e.s.Policy = ac, policy
	return e, ac
}

func (e *archEnv) claudeRefusal(ac *archClaude, tool, id, code, reason string) error {
	e.t.Helper()
	gen, entries := e.store.Generation(), e.store.Entries()
	_, err := e.call(tool, id)
	if codeOf(err) != code || (reason != "" && reasonOf(err) != reason) {
		e.t.Fatalf("%s %s: %v (reason %q), want %s %s", tool, id, err, reasonOf(err), code, reason)
	}
	if e.store.Generation() != gen || e.store.Entries() != entries {
		e.t.Fatalf("%s %s: a refused call changed the overlay", tool, id)
	}
	ac.mu.Lock()
	defer ac.mu.Unlock()
	if len(ac.held) != 0 {
		e.t.Fatalf("%s %s: the reservation was not released", tool, id)
	}
	return err
}

func TestClaudeArchiveAndUnarchiveWriteAClaudeEntry(t *testing.T) {
	e, ac := newClaudeArchEnv(t)
	out, err := e.call("archive_session", claudeGlobal)
	if err != nil || !out.Archived || !out.Changed || out.ArchivedAt == "" || out.SessionID != claudeGlobal {
		t.Fatalf("archive: %+v %v", out, err)
	}
	if ok, err := e.store.Archived(context.Background(), claudeGlobal); !ok || err != nil {
		t.Fatalf("the overlay has no claudecode: entry: %v %v", ok, err)
	}
	if ac.reserved[claudeGlobal] != 1 || len(ac.held) != 0 {
		t.Fatalf("the Claude lifecycle reservation: taken %d, still held %v", ac.reserved[claudeGlobal], ac.held)
	}
	// the scan ran before and again right before the write, for the session's uuid and its own directory
	if len(ac.scans) != 2 || ac.scans[0] != [2]string{claudeUUID, e.root} || ac.scans[1] != ac.scans[0] {
		t.Fatalf("scans %v", ac.scans)
	}
	if again, err := e.call("archive_session", claudeGlobal); err != nil || again.Changed || !again.Archived {
		t.Fatalf("archive again: %+v %v", again, err)
	}
	un, err := e.call("unarchive_session", claudeGlobal)
	if err != nil || !un.Changed {
		t.Fatalf("unarchive: %+v %v", un, err)
	}
	if ok, _ := e.store.Archived(context.Background(), claudeGlobal); ok {
		t.Fatal("still archived after unarchive")
	}
	if w := e.nat.writes(); len(w) != 0 {
		t.Fatalf("native writes: %v", w)
	}
}

func TestClaudeArchiveRefusesASessionAHumanHolds(t *testing.T) {
	e, ac := newClaudeArchEnv(t)
	ac.set(func(a *archClaude) { a.word, a.pids = "found", []int{424242} })
	for _, tool := range []string{"archive_session", "unarchive_session"} {
		err := e.claudeRefusal(ac, tool, claudeGlobal, "SESSION_BUSY", "interactive_holder")
		if strings.Contains(err.Error(), "424242") {
			t.Fatalf("%s: the refusal names the holder's pid: %v", tool, err)
		}
	}
}

func TestClaudeArchiveRefusesWhenTheScanCannotSayNone(t *testing.T) {
	e, ac := newClaudeArchEnv(t)
	for _, word := range []string{"unknown", "", "busy", "None"} {
		ac.set(func(a *archClaude) { a.word = word })
		e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "holder_scan_unknown")
	}
}

func TestClaudeArchiveRechecksTheHolderBeforeTheWrite(t *testing.T) {
	e, ac := newClaudeArchEnv(t)
	archiveHook = func() { ac.set(func(a *archClaude) { a.word = "found" }) } // a human resumes the session between the checks
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "SESSION_BUSY", "interactive_holder")
}

func TestClaudeArchiveRefusesWhileABridgeRunHoldsTheSession(t *testing.T) {
	e, ac := newClaudeArchEnv(t)
	ac.set(func(a *archClaude) { a.busy = true })
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "SESSION_BUSY", "")
	if len(ac.scans) != 0 {
		t.Fatalf("the scan ran without the reservation: %v", ac.scans)
	}
}

func TestClaudeArchiveKeepsTheModeRootAndACLGuards(t *testing.T) {
	e, ac := newClaudeArchEnv(t)
	e.claudeRefusal(ac, "archive_session", claudeOther, "NOT_FOUND", "") // not on the ACL
	ac.sess[0].Root = "/srv/elsewhere"                                   // outside every lifecycle root
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "")
	ac.sess[0].Root = e.root
	e.s.ReadOnly = true
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "")
	e.s.ReadOnly = false
	// close_session stays an OpenCode tool
	e.claudeRefusal(ac, "close_session", claudeGlobal, "INVALID_INPUT", "")
	if len(ac.scans) != 0 || ac.reserved[claudeGlobal] != 0 {
		t.Fatalf("a refused call scanned or reserved: %v %v", ac.scans, ac.reserved)
	}
}

func TestClaudeArchiveRefusesAnAdapterWithoutTheGuards(t *testing.T) {
	e, ac := newClaudeArchEnv(t)
	e.s.Claude = ac.fakeClaude // no scan, no lifecycle reservation
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "")
	e.s.Claude = &holderClaude{fakeClaude: ac.fakeClaude, word: "none"} // a scan but no reservation
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "")
}

func TestClaudeArchiveRefusesWhenTheDirectoryMovesDuringTheCall(t *testing.T) {
	e, ac := newClaudeArchEnv(t)
	archiveHook = func() { ac.set(func(a *archClaude) { a.sess[0].Root = e.root + "/moved" }) } // still under the lifecycle root
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "SESSION_BUSY", "")
}
