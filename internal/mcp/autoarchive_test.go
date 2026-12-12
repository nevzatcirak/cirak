package mcp

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/overlay"
)

// ADR-036 S3 (section 7 and section 9 S3, D65 Q4): auto-archive of idle sessions. Fake clock, FAKE native, nothing live.
// The pass archives through archive_session's own path (authorization, preconditions, archive_per_hour, the audit line);
// it never deletes, and it never touches a session that is busy, waiting on a permission or mid-message.

const day = 24 * time.Hour

// autoEnv is the archive environment with auto-archive at `days` and every session's time.updated set to `idle` before
// the fake clock (sessions not named in `updated` keep no time).
func autoEnv(t *testing.T, days int, mod func(*lifecycle.Config)) *archEnv {
	t.Helper()
	return newArchEnv(t, func(c *lifecycle.Config) {
		c.AutoArchiveIdleDays = days
		if mod != nil {
			mod(c)
		}
	})
}

func (e *archEnv) idleFor(id string, d time.Duration) {
	e.nat.set(id, func(s *archSession) { s.updated = e.clock.Add(-d) })
}

func (e *archEnv) deletes() int {
	e.nat.mu.Lock()
	defer e.nat.mu.Unlock()
	n := 0
	for _, r := range e.nat.reqs {
		if r.method == http.MethodDelete {
			n++
		}
	}
	return n
}

func TestAutoArchiveIsOffUnlessConfigured(t *testing.T) {
	e := autoEnv(t, 0, nil)
	for _, id := range []string{"ses_arch1", "ses_arch2", "ses_arch3"} {
		e.idleFor(id, 400*day)
	}
	res := e.s.AutoArchiveIdle(context.Background(), e.clock)
	if res.Archived != 0 || res.Considered != 0 {
		t.Fatalf("auto-archive ran while off: %+v", res)
	}
	e.nat.mu.Lock()
	n := len(e.nat.reqs)
	e.nat.mu.Unlock()
	if n != 0 {
		t.Fatalf("an off auto-archive made %d native requests", n)
	}
	if lines := archLines(t, e.logs, "session_archive"); len(lines) != 0 {
		t.Fatalf("audit lines while off: %v", lines)
	}
}

// The threshold: archived once idle for the configured days, never before; a session without a native time is never
// taken as idle (fail-closed).
func TestAutoArchiveThreshold(t *testing.T) {
	for _, c := range []struct {
		name string
		idle time.Duration // < 0: no native time at all
		want bool
	}{
		{"well past", 30 * day, true},
		{"just past", 14*day + time.Minute, true},
		{"exactly at", 14 * day, true},
		{"just before", 14*day - time.Minute, false},
		{"a day before", 13 * day, false},
		{"fresh", time.Minute, false},
		{"in the future", -time.Hour, false},
		{"no native time", -1, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := autoEnv(t, 14, nil)
			switch {
			case c.idle == -1:
			case c.idle < 0:
				e.nat.set("ses_arch1", func(s *archSession) { s.updated = e.clock.Add(-c.idle) })
			default:
				e.idleFor("ses_arch1", c.idle)
			}
			_ = e.s.AutoArchiveIdle(context.Background(), e.clock)
			if got := e.archived("ses_arch1"); got != c.want {
				t.Fatalf("archived %v, want %v", got, c.want)
			}
			if e.deletes() != 0 || len(e.nat.writes()) != 0 {
				t.Fatalf("native writes: %v", e.nat.writes())
			}
		})
	}
}

// The clock moves: a session idle 10 days is left alone, and archived by the pass after it crosses 14.
func TestAutoArchiveFollowsTheClock(t *testing.T) {
	e := autoEnv(t, 14, nil)
	e.idleFor("ses_arch1", 10*day)
	if res := e.s.AutoArchiveIdle(context.Background(), e.clock); res.Archived != 0 || e.archived("ses_arch1") {
		t.Fatalf("archived at 10 days: %+v", res)
	}
	e.clock = e.clock.Add(4*day + time.Second)
	if res := e.s.AutoArchiveIdle(context.Background(), e.clock); res.Archived != 1 || !e.archived("ses_arch1") {
		t.Fatalf("not archived after crossing 14 days: %+v", res)
	}
	// a second pass finds nothing to do and writes no audit line for the archived session
	before := len(archLines(t, e.logs, "session_archive"))
	if res := e.s.AutoArchiveIdle(context.Background(), e.clock.Add(time.Hour)); res.Archived != 0 || res.Considered != 0 {
		t.Fatalf("an archived session was considered again: %+v", res)
	}
	if after := len(archLines(t, e.logs, "session_archive")); after != before {
		t.Fatalf("a no-op pass wrote %d audit lines", after-before)
	}
}

// Busy, waiting on a permission, mid-message or with a running child: never archived, however idle the native time reads.
func TestAutoArchiveNeverTakesABusyOrWaitingSession(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(e *archEnv)
	}{
		{"busy", func(e *archEnv) { e.nat.set("ses_arch1", func(s *archSession) { s.busy = true }) }},
		{"waiting on a permission", func(e *archEnv) { e.nat.mu.Lock(); e.nat.perm = []string{"ses_arch1"}; e.nat.mu.Unlock() }},
		{"unfinished native message", func(e *archEnv) { e.nat.set("ses_arch1", func(s *archSession) { s.unfinished = true }) }},
		{"running child", func(e *archEnv) { e.nat.set("ses_grand", func(s *archSession) { s.busy = true }) }},
		{"status unreadable", func(e *archEnv) { e.nat.mu.Lock(); e.nat.fail["/session/status"] = true; e.nat.mu.Unlock() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := autoEnv(t, 14, nil)
			e.idleFor("ses_arch1", 90*day)
			c.set(e)
			res := e.s.AutoArchiveIdle(context.Background(), e.clock)
			if e.archived("ses_arch1") || res.Archived != 0 || res.Refused != 1 {
				t.Fatalf("archived or not refused: %+v", res)
			}
			lines := archLines(t, e.logs, "session_archive")
			if len(lines) != 1 || lines[0]["outcome"] != "rejected" || lines[0]["accepted"] != false {
				t.Fatalf("audit: %v", lines)
			}
			if e.s.Runs.LifecycleGuard("ses_arch1") {
				t.Fatal("the reservation was not released")
			}
			if len(e.nat.writes()) != 0 {
				t.Fatalf("native writes: %v", e.nat.writes())
			}
		})
	}
}

// Only top-level sessions under an archive-mode root that the static ACL admits are candidates; a child is never taken
// on its own (it is archived with nobody: its parent's archive hides the tree in the catalog).
func TestAutoArchiveCandidates(t *testing.T) {
	e := autoEnv(t, 14, func(c *lifecycle.Config) { c.ArchivePerHour = 50 })
	for _, id := range []string{"ses_arch1", "ses_child", "ses_grand", "ses_nomode"} {
		e.idleFor(id, 60*day)
	}
	res := e.s.AutoArchiveIdle(context.Background(), e.clock)
	if !e.archived("ses_arch1") || res.Archived != 1 {
		t.Fatalf("the idle top-level session was not archived: %+v", res)
	}
	for _, id := range []string{"ses_child", "ses_grand", "ses_nomode"} {
		if e.archived(id) {
			t.Errorf("%s archived", id)
		}
	}
	for _, l := range archLines(t, e.logs, "session_archive") {
		if l["session_id"] != "opencode:ses_arch1" {
			t.Errorf("a non-candidate reached the archive path: %v", l)
		}
	}
}

// archive_per_hour is one budget for the manual tools and the timer: the pass stops at the cap, the oldest first.
func TestAutoArchiveIsCountedAgainstArchivePerHour(t *testing.T) {
	e := autoEnv(t, 14, func(c *lifecycle.Config) { c.ArchivePerHour = 2 })
	e.idleFor("ses_arch1", 20*day)
	e.idleFor("ses_arch2", 40*day)
	e.idleFor("ses_arch3", 30*day)
	res := e.s.AutoArchiveIdle(context.Background(), e.clock)
	if res.Archived != 2 || !res.Stopped || !e.archived("ses_arch2") || !e.archived("ses_arch3") || e.archived("ses_arch1") {
		t.Fatalf("cap or order: %+v arch1=%v arch2=%v arch3=%v", res, e.archived("ses_arch1"), e.archived("ses_arch2"), e.archived("ses_arch3"))
	}
	// the hour is shared: with the budget spent, a manual archive is refused too
	if _, err := e.archive("ses_arch1"); codeOf(err) != "SESSION_LIMIT" {
		t.Fatalf("manual archive after the timer spent the hour: %v", err)
	}
	// and a manual archive spends the timer's budget: an hour later, one manual call leaves one for the timer
	e.clock = e.clock.Add(time.Hour + time.Second)
	if _, err := e.call("unarchive_session", "opencode:ses_arch2"); err != nil {
		t.Fatal(err)
	}
	// arch2 was used again after the unarchive (its native time moved past the recorded one) and is idle again
	e.idleFor("ses_arch2", 15*day)
	res = e.s.AutoArchiveIdle(context.Background(), e.clock)
	if res.Archived != 1 || !res.Stopped {
		t.Fatalf("shared budget: %+v", res)
	}
}

// At the cap the pass ends: the next candidates are not even tried (no refused audit line, no native read for them).
func TestAutoArchiveStopsAtTheCapWithoutTryingTheRest(t *testing.T) {
	e := autoEnv(t, 14, func(c *lifecycle.Config) { c.ArchivePerHour = 1 })
	e.idleFor("ses_arch1", 20*day)
	e.idleFor("ses_arch2", 40*day)
	e.idleFor("ses_arch3", 30*day)
	res := e.s.AutoArchiveIdle(context.Background(), e.clock)
	if res.Considered != 3 || res.Archived != 1 || res.Refused != 1 || !res.Stopped || !e.archived("ses_arch2") {
		t.Fatalf("pass: %+v", res)
	}
	lines := archLines(t, e.logs, "session_archive")
	if len(lines) != 2 || lines[1]["error_code"] != "SESSION_LIMIT" {
		t.Fatalf("the pass went on after the cap: %v", lines)
	}
	for _, l := range lines {
		if l["session_id"] == "opencode:ses_arch1" {
			t.Fatalf("the least idle session was tried after the cap: %v", l)
		}
	}
}

// D65 Q4: never auto-delete. A counting fake sees zero DELETE requests (and zero native writes of any kind) over many
// passes, long after every archive-first window would have run out.
func TestAutoArchiveNeverDeletes(t *testing.T) {
	e := autoEnv(t, 1, func(c *lifecycle.Config) { c.ArchivePerHour = 50 })
	for _, id := range []string{"ses_arch1", "ses_arch2", "ses_arch3"} {
		e.idleFor(id, 3*day)
	}
	for i := 0; i < 48; i++ {
		_ = e.s.AutoArchiveIdle(context.Background(), e.clock)
		e.clock = e.clock.Add(24 * time.Hour)
	}
	if n := e.deletes(); n != 0 {
		t.Fatalf("%d DELETE requests", n)
	}
	if w := e.nat.writes(); len(w) != 0 {
		t.Fatalf("native writes: %v", w)
	}
	for _, id := range []string{"ses_arch1", "ses_arch2", "ses_arch3"} {
		if !e.archived(id) {
			t.Errorf("%s not archived", id)
		}
	}
	if lines := archLines(t, e.logs, "session_delete"); len(lines) != 0 {
		t.Fatalf("delete audit lines: %v", lines)
	}
}

// A TRIPWIRE, not a proof (review #1136 P3-2): this file names no delete path. A removal hidden in a helper elsewhere would pass
// it; TestAutoArchiveNeverDeletes (the counting fake) is the behavioural proof.
func TestAutoArchiveSourceHasNoDeletePath(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "autoarchive.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			if strings.Contains(strings.ToLower(x.Name), "delete") {
				t.Errorf("%s: identifier %s", fset.Position(x.Pos()), x.Name)
			}
		case *ast.BasicLit:
			if strings.Contains(strings.ToLower(x.Value), "delete") {
				t.Errorf("%s: literal %s", fset.Position(x.Pos()), x.Value)
			}
		}
		return true
	})
}

// Audited like a manual archive: the same session_archive line (event, tool, outcome, root_id, the counters), plus the
// trigger, and the principal is the Bridge's timer, never the remote caller.
func TestAutoArchiveIsAuditedLikeAManualArchive(t *testing.T) {
	e := autoEnv(t, 14, nil)
	e.idleFor("ses_arch1", 20*day)
	_ = e.s.AutoArchiveIdle(context.Background(), e.clock)
	lines := archLines(t, e.logs, "session_archive")
	if len(lines) != 1 {
		t.Fatalf("audit lines: %v", lines)
	}
	l := lines[0]
	for k, want := range map[string]any{"tool": "archive_session", "outcome": "archived", "accepted": true, "session_id": "opencode:ses_arch1",
		"root_id": float64(0), "trigger": "auto_archive_idle", "principal": "bridge:auto_archive", "archived_in_window": float64(1)} {
		if l[k] != want {
			t.Errorf("%s = %v, want %v", k, l[k], want)
		}
	}
	for _, k := range []string{"overlay_generation", "overlay_entries"} {
		if _, ok := l[k]; !ok {
			t.Errorf("no %s", k)
		}
	}
	// a manual archive carries no trigger
	e.idleFor("ses_arch2", time.Minute)
	if _, err := e.archive("ses_arch2"); err != nil {
		t.Fatal(err)
	}
	lines = archLines(t, e.logs, "session_archive")
	if _, ok := lines[len(lines)-1]["trigger"]; ok {
		t.Fatalf("a manual archive carries a trigger: %v", lines[len(lines)-1])
	}
}

// A read-only Bridge, or one without the archive tools, runs no pass.
func TestAutoArchiveRefusesOnAReadOnlyBridge(t *testing.T) {
	e := autoEnv(t, 14, nil)
	e.idleFor("ses_arch1", 30*day)
	e.s.ReadOnly = true
	if res := e.s.AutoArchiveIdle(context.Background(), e.clock); res.Archived != 0 || res.Considered != 0 || e.archived("ses_arch1") {
		t.Fatalf("read-only: %+v", res)
	}
	e.s.ReadOnly = false
	e.s.Archive = nil
	if res := e.s.AutoArchiveIdle(context.Background(), e.clock); res.Archived != 0 {
		t.Fatalf("no archive tools: %+v", res)
	}
}

// Review #1136 P2 (planner decision of task #1137): an operator's unarchive sticks. The unarchive records the session's native
// time.updated; the pass skips the session until that time moves past it, and then archives it again only after a new idle period.
func TestAutoArchiveRespectsAnOperatorsUnarchive(t *testing.T) {
	e := autoEnv(t, 14, nil)
	e.idleFor("ses_arch1", 20*day)
	if res := e.s.AutoArchiveIdle(context.Background(), e.clock); res.Archived != 1 || !e.archived("ses_arch1") {
		t.Fatalf("first pass: %+v", res)
	}
	e.clock = e.clock.Add(time.Hour + time.Second)
	if _, err := e.call("unarchive_session", "opencode:ses_arch1"); err != nil || e.archived("ses_arch1") {
		t.Fatalf("unarchive: %v", err)
	}
	// the next passes, still idle by the native time: the operator's decision stands
	for i := 0; i < 3; i++ {
		e.clock = e.clock.Add(time.Hour)
		if res := e.s.AutoArchiveIdle(context.Background(), e.clock); res.Archived != 0 || res.Considered != 0 || e.archived("ses_arch1") {
			t.Fatalf("pass %d re-archived an unarchived session: %+v", i, res)
		}
	}
	// the session is used again: its native time moves past the recorded one; it is not idle yet
	e.idleFor("ses_arch1", time.Minute)
	e.clock = e.clock.Add(time.Hour)
	if res := e.s.AutoArchiveIdle(context.Background(), e.clock); res.Archived != 0 || e.archived("ses_arch1") {
		t.Fatalf("archived a session in use: %+v", res)
	}
	// a new idle period of the threshold: archived again
	e.clock = e.clock.Add(14*day + time.Hour)
	if res := e.s.AutoArchiveIdle(context.Background(), e.clock); res.Archived != 1 || !e.archived("ses_arch1") {
		t.Fatalf("not archived after a new idle period: %+v", res)
	}
}

// The record is written BEFORE the overlay changes: a record that cannot be written refuses the unarchive and leaves the session
// archived (never an unarchive that the next pass silently undoes).
func TestUnarchiveRecordFailureRefusesTheUnarchive(t *testing.T) {
	// write 1 is the record, write 2 the overlay: whichever fails, the call is refused and the session stays archived. With the
	// record written second, a failure of write 2 would leave an unarchived session without a record.
	for _, failAt := range []int{1, 2} {
		t.Run(fmt.Sprintf("write %d fails", failAt), func(t *testing.T) {
			e := autoEnv(t, 14, nil)
			if _, err := e.archive("ses_arch1"); err != nil {
				t.Fatal(err)
			}
			opens := 0
			e.store.Hook = func(step string) error {
				if step == "open_tmp" {
					opens++
					if opens == failAt {
						return errors.New("disk full")
					}
				}
				return nil
			}
			if _, err := e.call("unarchive_session", "opencode:ses_arch1"); err == nil {
				t.Fatal("an unarchive whose write failed succeeded")
			}
			e.store.Hook = nil
			if !e.archived("ses_arch1") {
				t.Fatal("the overlay was unarchived although a write of the unarchive failed")
			}
		})
	}
}

// An unreadable unarchive record stops the pass (it could undo an operator's decision): nothing is archived.
func TestAutoArchiveStopsWhenTheUnarchiveRecordIsUnreadable(t *testing.T) {
	e := autoEnv(t, 14, nil)
	e.idleFor("ses_arch1", 30*day)
	if err := os.WriteFile(filepath.Join(e.dir, overlay.UnarchivedFileName), []byte(`{"version":9}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := e.s.AutoArchiveIdle(context.Background(), e.clock); res.Archived != 0 || res.Considered != 0 || e.archived("ses_arch1") {
		t.Fatalf("archived with an unreadable record: %+v", res)
	}
}

// Review #1136 P3-3: a root whose list is over the window is skipped for the pass (never a truncated candidate set).
func TestAutoArchiveSkipsARootWhoseListIsIncomplete(t *testing.T) {
	e := autoEnv(t, 14, nil)
	e.idleFor("ses_arch1", 30*day)
	e.nat.mu.Lock()
	e.nat.pad = createCountWindow + 1 - len(e.nat.sess)
	e.nat.mu.Unlock()
	if res := e.s.AutoArchiveIdle(context.Background(), e.clock); res.Considered != 0 || res.Archived != 0 || e.archived("ses_arch1") {
		t.Fatalf("a list one over the window was used: %+v", res)
	}
	// control: a complete list (below archive_session's own tree window, which refuses at the window itself) is used
	e.nat.mu.Lock()
	e.nat.pad -= 2
	e.nat.mu.Unlock()
	if res := e.s.AutoArchiveIdle(context.Background(), e.clock); res.Archived != 1 {
		t.Fatalf("a complete list was not used: %+v", res)
	}
}

// Review #1136 P3-4: a session the static ACL does not admit is not even a candidate (no refused call every hour).
func TestAutoArchiveDoesNotConsiderASessionOutsideTheACL(t *testing.T) {
	e := autoEnv(t, 14, nil)
	e.nat.mu.Lock()
	e.nat.sess["ses_notacl"] = &archSession{dir: e.root, updated: e.clock.Add(-30 * day)}
	e.nat.mu.Unlock()
	res := e.s.AutoArchiveIdle(context.Background(), e.clock)
	if res.Considered != 0 || res.Refused != 0 || e.archived("ses_notacl") {
		t.Fatalf("a non-admitted session was a candidate: %+v", res)
	}
}

// Review #1141 N1: the unarchive records the session's NATIVE time.updated, never the Bridge's clock. With a native clock an hour ahead of the Bridge's,
// the recorded time lies in the Bridge's future; a session nobody touched since is skipped for as long as it stays unused, however long that is. A
// record of the Bridge's clock instead would be older than the session's own time, and the first pass past the threshold would archive it again.
func TestUnarchiveRecordsTheNativeTimeNotTheBridgeClock(t *testing.T) {
	e := autoEnv(t, 14, nil)
	e.nat.set("ses_arch1", func(s *archSession) { s.updated = e.clock.Add(time.Hour) })
	if _, err := e.archive("ses_arch1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.call("unarchive_session", "opencode:ses_arch1"); err != nil || e.archived("ses_arch1") {
		t.Fatalf("unarchive: %v", err)
	}
	// nobody used it: fifteen days later it is idle for fourteen days and twenty-three hours by its own time, past the threshold
	e.clock = e.clock.Add(15 * day)
	if res := e.s.AutoArchiveIdle(context.Background(), e.clock); res.Archived != 0 || res.Considered != 0 || e.archived("ses_arch1") {
		t.Fatalf("an unarchived session nobody used was archived again: %+v", res)
	}
}
