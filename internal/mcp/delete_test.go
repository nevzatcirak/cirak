package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/audit"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/overlay"
)

// ADR-036 S1 RED tests (section 9), one per listed item, against the fake of delete_fake_test.go.

func TestDeleteHappyPathMakesExactlyOneDeleteAfterTheIntentLine(t *testing.T) {
	e := newDelEnv(t, nil)
	e.ready("ses_d1")
	out, err := e.del("ses_d1", 3)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Deleted || out.SessionID != "opencode:ses_d1" || out.TreeSize != 3 || out.Root != e.root || out.HumanVerified ||
		strings.Join(out.NotRemoved, ",") != "snapshots,logs,remote_share_unverified" || out.Replay {
		t.Fatalf("output: %+v", out)
	}
	ev := e.log.events()
	intent, del, result := -1, -1, -1
	deletes := 0
	for i, s := range ev {
		switch {
		case s == "audit:attempt:":
			intent = i
		case strings.HasPrefix(s, "native:DELETE "):
			del, deletes = i, deletes+1
			if s != "native:DELETE /session/ses_d1" {
				t.Fatalf("DELETE target: %s", s)
			}
		case s == "audit:result:deleted":
			result = i
		}
	}
	if deletes != 1 || !(intent >= 0 && intent < del && del < result) {
		t.Fatalf("order intent %d delete %d result %d (%d deletes): %v", intent, del, result, deletes, ev)
	}
	for _, id := range []string{"ses_d1", "ses_d1c", "ses_d1g"} {
		if !e.store.Tombstoned("opencode:" + id) {
			t.Fatalf("%s has no tombstone", id)
		}
	}
	// The directory query of the one write is the canonical directory of the admitted session.
	if got := e.nat.lastDeleteDirectory(); got != e.root {
		t.Fatalf("DELETE directory %q, want %q", got, e.root)
	}
	// The catalog no longer lists the session, even from a stale native list (the tombstone hides it).
	e.nat.set(func(n *delNative) { n.stale["ses_d1"] = e.root })
	v, err := e.s.call(context.Background(), "list_catalog", args{IncludeArchived: true})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), "ses_d1") {
		t.Fatalf("the catalog still lists a deleted session: %s", b)
	}
	// overlay.json stays version 1 (a rollback reads it).
	data, err := os.ReadFile(filepath.Join(e.ovDir, overlay.FileName))
	if err != nil || !strings.Contains(string(data), `{"v":1,`) {
		t.Fatalf("overlay.json: %s %v", data, err)
	}
	if e.dc.unitsUsed() != 3 {
		t.Fatalf("units: %d, want 3 (the tree size)", e.dc.unitsUsed())
	}
}

func TestDeleteRefusesWithoutTheDeleteMode(t *testing.T) {
	e := newDelEnv(t, nil)
	e.ready("ses_nodel")
	_, err := e.del("ses_nodel", 1)
	e.wantNoDelete(err, "FORBIDDEN", "", "ses_nodel")
}

func TestDeleteRefusesAStaticACLSessionEvenUnderADeleteRoot(t *testing.T) {
	e := newDelEnv(t, nil)
	e.ready("ses_d2")
	e.policy.Sessions["ses_d2"] = true // the operator's list also names it
	_, err := e.del("ses_d2", 1)
	e.wantNoDelete(err, "FORBIDDEN", "static_acl_session", "ses_d2")
	if len(e.log.events()) == 0 || strings.HasPrefix(e.log.events()[0], "native:") {
		t.Fatalf("a static-ACL refusal made a native read first: %v", e.log.events())
	}
}

func TestDeleteArchiveFirst(t *testing.T) {
	t.Run("not archived", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.ready()
		_, err := e.del("ses_d2", 1)
		e.wantNoDelete(err, "FORBIDDEN", "archive_first", "ses_d2")
	})
	t.Run("archived 23 h ago", func(t *testing.T) {
		e := newDelEnv(t, nil)
		if err := e.dc.Enable(context.Background()); err != nil {
			t.Fatal(err)
		}
		e.archiveAt("ses_d2")
		e.advance(23 * time.Hour)
		_, err := e.del("ses_d2", 1)
		e.wantNoDelete(err, "FORBIDDEN", "archive_first", "ses_d2")
		if !strings.Contains(envelope(err).Message, "2026-12-11T08:00:00Z") {
			t.Fatalf("the eligible time is not in the message: %q", envelope(err).Message)
		}
		e.advance(time.Hour)
		if _, err := e.del("ses_d2", 1); err != nil {
			t.Fatalf("at 24 h: %v", err)
		}
	})
}

// Q6 (a): a session archived before delete was enabled waits 24 h from delete_enabled_at.
func TestDeleteExistingArchivesWaitFromDeleteEnabledAt(t *testing.T) {
	e := newDelEnv(t, nil)
	e.archiveAt("ses_d2")
	e.advance(100 * time.Hour)
	if err := e.dc.Enable(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.advance(time.Hour)
	_, err := e.del("ses_d2", 1)
	e.wantNoDelete(err, "FORBIDDEN", "archive_first", "ses_d2")
	e.advance(23 * time.Hour)
	if _, err := e.del("ses_d2", 1); err != nil {
		t.Fatalf("24 h after delete_enabled_at: %v", err)
	}
}

// A missing delete_enabled_at is never "long ago".
func TestDeleteWithoutDeleteEnabledAtRefuses(t *testing.T) {
	e := newDelEnv(t, nil)
	e.archiveAt("ses_d2")
	e.advance(1000 * time.Hour)
	_, err := e.del("ses_d2", 1)
	e.wantNoDelete(err, "UPSTREAM_FAILURE", "delete_state_unavailable", "ses_d2")
}

func TestDeleteConfirmationMismatch(t *testing.T) {
	e := newDelEnv(t, nil)
	e.ready("ses_d1", "ses_d2")
	_, err := e.delArgs(args{SessionID: "opencode:ses_d2", ConfirmSessionID: "opencode:ses_d3", ConfirmTreeSize: 1, IdempotencyKey: e.key()})
	e.wantNoDelete(err, "INVALID_INPUT", "", "ses_d2")
	_, err = e.del("ses_d1", 1) // the tree holds 3
	e.wantNoDelete(err, "INVALID_INPUT", "", "ses_d1")
	// A child added between the caller's look (3) and the call.
	e.nat.set(func(n *delNative) { n.sess["ses_d1new"] = &delSess{dir: e.root, parent: "ses_d1"} })
	_, err = e.del("ses_d1", 3)
	e.wantNoDelete(err, "INVALID_INPUT", "", "ses_d1")
}

func TestDeleteRefusesABusyTree(t *testing.T) {
	cases := map[string]func(e *delEnv){
		"native status busy":       func(e *delEnv) { e.nat.set(func(n *delNative) { n.sess["ses_d1"].busy = true }) },
		"pending permission":       func(e *delEnv) { e.nat.set(func(n *delNative) { n.perm = []string{"ses_d1"} }) },
		"child pending permission": func(e *delEnv) { e.nat.set(func(n *delNative) { n.perm = []string{"ses_d1g"} }) },
		// The live shape of PR #1005: an interrupted run left an unfinished assistant message, no execution runs.
		"unfinished message":       func(e *delEnv) { e.nat.set(func(n *delNative) { n.sess["ses_d1"].unfinished = true }) },
		"child unfinished message": func(e *delEnv) { e.nat.set(func(n *delNative) { n.sess["ses_d1c"].unfinished = true }) },
		"running child":            func(e *delEnv) { e.nat.set(func(n *delNative) { n.sess["ses_d1g"].busy = true }) },
		"held guard on the root":   func(e *delEnv) { _, _ = e.s.Runs.ReserveLifecycle("ses_d1") },
		"held guard on a child":    func(e *delEnv) { _, _ = e.s.Runs.ReserveLifecycle("ses_d1c") },
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			e := newDelEnv(t, nil)
			e.ready("ses_d1")
			set(e)
			_, err := e.del("ses_d1", 3)
			if codeOf(err) != "SESSION_BUSY" || e.nat.deleteCount() != 0 || e.dc.unitsUsed() != 0 || e.store.Tombstoned("opencode:ses_d1") {
				t.Fatalf("%v (deletes %d, units %d)", err, e.nat.deleteCount(), e.dc.unitsUsed())
			}
		})
	}
}

// Guard 4: no force path; once the guard holder is gone (the operator's release_guard), the same call succeeds.
func TestDeleteSucceedsAfterTheGuardIsReleased(t *testing.T) {
	e := newDelEnv(t, nil)
	e.ready("ses_d1")
	release, err := e.s.Runs.ReserveLifecycle("ses_d1c")
	if err != nil {
		t.Fatal(err)
	}
	a := args{SessionID: "opencode:ses_d1", ConfirmSessionID: "opencode:ses_d1", ConfirmTreeSize: 3, IdempotencyKey: e.key()}
	if _, err := e.delArgs(a); codeOf(err) != "SESSION_BUSY" {
		t.Fatalf("held: %v", err)
	}
	release()
	a.IdempotencyKey = e.key()
	if out, err := e.delArgs(a); err != nil || !out.Deleted {
		t.Fatalf("after release: %+v %v", out, err)
	}
}

func TestDeleteTimeoutIsUnknownNeverRetriedAndReplayed(t *testing.T) {
	e := newDelEnv(t, nil)
	e.ready("ses_d2")
	deleteWriteBound = 200 * time.Millisecond
	e.nat.set(func(n *delNative) { n.deleteAs = "hang" })
	a := args{SessionID: "opencode:ses_d2", ConfirmSessionID: "opencode:ses_d2", ConfirmTreeSize: 1, IdempotencyKey: "same-key-1"}
	_, err := e.delArgs(a)
	if codeOf(err) != "UNKNOWN_OUTCOME" || e.nat.deleteCount() != 1 {
		t.Fatalf("timeout: %v, %d deletes", err, e.nat.deleteCount())
	}
	_, again := e.delArgs(a)
	if codeOf(again) != "UNKNOWN_OUTCOME" || e.nat.deleteCount() != 1 {
		t.Fatalf("same key: %v, %d deletes", again, e.nat.deleteCount())
	}
	if e.store.Tombstoned("opencode:ses_d2") || e.dc.unitsUsed() != 1 {
		t.Fatalf("tombstone on unknown, or units %d (kept on unknown: 1)", e.dc.unitsUsed())
	}
}

func TestDeleteSameKeyReplaysASuccessWithoutANativeCall(t *testing.T) {
	e := newDelEnv(t, nil)
	e.ready("ses_d2")
	a := args{SessionID: "opencode:ses_d2", ConfirmSessionID: "opencode:ses_d2", ConfirmTreeSize: 1, IdempotencyKey: "same-key-2"}
	if _, err := e.delArgs(a); err != nil {
		t.Fatal(err)
	}
	n := len(e.log.events())
	out, err := e.delArgs(a)
	if err != nil || !out.Replay || !out.Deleted {
		t.Fatalf("replay: %+v %v", out, err)
	}
	for _, ev := range e.log.events()[n:] {
		if strings.HasPrefix(ev, "native:") {
			t.Fatalf("a replay made a native call: %v", ev)
		}
	}
	a.SessionID, a.ConfirmSessionID = "opencode:ses_d3", "opencode:ses_d3"
	if _, err := e.delArgs(a); codeOf(err) != "INVALID_INPUT" {
		t.Fatalf("a key reused for another session: %v", err)
	}
}

func TestDeleteNotProvedIsUnknown(t *testing.T) {
	for name, mode := range map[string]string{
		"404 after a positive pre-read": "404",
		"false body":                    "false",
		"true body, a child remains":    "keep:ses_d1g",
	} {
		t.Run(name, func(t *testing.T) {
			e := newDelEnv(t, nil)
			e.ready("ses_d1")
			e.nat.set(func(n *delNative) { n.deleteAs = mode })
			_, err := e.del("ses_d1", 3)
			if codeOf(err) != "UNKNOWN_OUTCOME" || e.nat.deleteCount() != 1 {
				t.Fatalf("%v, %d deletes", err, e.nat.deleteCount())
			}
			for _, id := range []string{"ses_d1", "ses_d1c", "ses_d1g"} {
				if e.store.Tombstoned("opencode:" + id) {
					t.Fatalf("tombstone of %s on unknown", id)
				}
			}
			if e.dc.unitsUsed() != 3 {
				t.Fatalf("units %d, want 3 kept on unknown", e.dc.unitsUsed())
			}
			last := e.att.phases[len(e.att.phases)-1]
			if last != audit.PhaseResult || e.att.lines[len(e.att.lines)-1]["outcome"] != "unknown" {
				t.Fatalf("outcome line: %s %v", last, e.att.lines[len(e.att.lines)-1])
			}
		})
	}
}

func TestDeleteCapCountsSessionsNotCalls(t *testing.T) {
	t.Run("sixth call in an hour", func(t *testing.T) {
		e := newDelEnv(t, func(c *lifecycle.Config) { c.DeletePerHour = 5 })
		e.nat.set(func(n *delNative) { n.sess["ses_x"] = &delSess{dir: e.root} })
		e.ready("ses_d2", "ses_d3", "ses_d4", "ses_d5", "ses_d6", "ses_x")
		for _, id := range []string{"ses_d2", "ses_d3", "ses_d4", "ses_d5", "ses_d6"} {
			if _, err := e.del(id, 1); err != nil {
				t.Fatalf("%s: %v", id, err)
			}
		}
		_, err := e.del("ses_x", 1)
		if codeOf(err) != "SESSION_LIMIT" || e.nat.deleteCount() != 5 || e.dc.unitsUsed() != 5 {
			t.Fatalf("sixth: %v, %d deletes, %d units", err, e.nat.deleteCount(), e.dc.unitsUsed())
		}
		// The cap is a sliding hour.
		e.advance(time.Hour)
		if _, err := e.del("ses_x", 1); err != nil {
			t.Fatalf("after the hour: %v", err)
		}
	})
	t.Run("a 15-session tree after 10 sessions", func(t *testing.T) {
		e := newDelEnv(t, nil)
		var tree []string
		e.nat.set(func(n *delNative) {
			for i := 0; i < 14; i++ {
				id := fmt.Sprintf("ses_t%02d", i)
				n.sess[id] = &delSess{dir: e.root, parent: "ses_big"}
				tree = append(tree, id)
			}
			n.sess["ses_big"] = &delSess{dir: e.root}
			for i := 0; i < 10; i++ {
				n.sess[fmt.Sprintf("ses_s%02d", i)] = &delSess{dir: e.root}
			}
		})
		ids := []string{"ses_big"}
		for i := 0; i < 10; i++ {
			ids = append(ids, fmt.Sprintf("ses_s%02d", i))
		}
		e.ready(ids...)
		for _, id := range ids[1:] {
			if _, err := e.del(id, 1); err != nil {
				t.Fatalf("%s: %v", id, err)
			}
		}
		_, err := e.del("ses_big", 15)
		if codeOf(err) != "SESSION_LIMIT" || e.nat.deleteCount() != 10 || e.dc.unitsUsed() != 10 {
			t.Fatalf("%v, %d deletes, %d units", err, e.nat.deleteCount(), e.dc.unitsUsed())
		}
	})
	t.Run("units given back on a refusal before the write", func(t *testing.T) {
		e := newDelEnv(t, func(c *lifecycle.Config) { c.DeletePerHour = 3 })
		e.ready("ses_d1")
		deleteHook = func(stage string) {
			if stage == "before_last_read" {
				e.nat.set(func(n *delNative) { n.sess["ses_late"] = &delSess{dir: e.root, parent: "ses_d1"} })
			}
		}
		_, err := e.del("ses_d1", 3)
		if codeOf(err) != "INVALID_INPUT" || reasonOf(err) != "tree_changed" {
			t.Fatalf("tree changed: %v", err)
		}
		deleteHook = nil
		e.nat.set(func(n *delNative) { delete(n.sess, "ses_late") })
		if e.dc.unitsUsed() != 0 {
			t.Fatalf("units %d kept by a pre-write refusal", e.dc.unitsUsed())
		}
		if _, err := e.del("ses_d1", 3); err != nil {
			t.Fatalf("the whole budget must be back: %v", err)
		}
	})
}

func TestDeleteUnderReadOnlyIsNotRegisteredAndRefused(t *testing.T) {
	e := newDelEnv(t, nil)
	e.ready("ses_d2")
	e.s.ReadOnly = true
	_, err := e.del("ses_d2", 1)
	if codeOf(err) != "FORBIDDEN" || e.nat.deleteCount() != 0 {
		t.Fatalf("read-only: %v", err)
	}
	if hasTool(t, e.s, "delete_session") {
		t.Fatal("delete_session is registered under read-only")
	}
	e2 := newDelEnv(t, nil)
	if !hasTool(t, e2.s, "delete_session") {
		t.Fatal("delete_session is not registered when configured")
	}
	e2.s.Delete = nil
	e3 := &Server{Client: e2.s.Client, Runs: e2.s.Runs, Policy: e2.s.Policy, Token: "t"}
	if hasTool(t, e3, "delete_session") {
		t.Fatal("delete_session registered without its configuration")
	}
}

func TestDeleteAuditCarriesNoTitlePathOrText(t *testing.T) {
	e := newDelEnv(t, nil)
	logs := captureLogs(t)
	e.ready("ses_d1")
	if _, err := e.del("ses_d1", 3); err != nil {
		t.Fatal(err)
	}
	_, _ = e.del("ses_nodel", 1)
	if len(e.att.lines) < 3 {
		t.Fatalf("lines: %v", e.att.lines)
	}
	for _, l := range e.att.lines {
		for k, v := range l {
			if strings.Contains(v, "secret title") || strings.Contains(v, e.root) || strings.Contains(v, "/") {
				t.Fatalf("audit %s=%q carries a title or a path", k, v)
			}
		}
	}
	if strings.Contains(logs.String(), "secret title") {
		t.Fatalf("a title reached the logs: %s", logs.String())
	}
	intent := e.att.lines[0]
	for _, k := range []string{"session_id", "root_id", "tree_size", "archived_hours", "key_hash"} {
		if intent[k] == "" {
			t.Fatalf("intent line lacks %s: %v", k, intent)
		}
	}
	if intent["tree_size"] != "3" || intent["archived_hours"] != "25" {
		t.Fatalf("intent: %v", intent)
	}
}

func TestDeleteRefusesAClaudeSession(t *testing.T) {
	e := newDelEnv(t, nil)
	_, err := e.delArgs(args{SessionID: "claudecode:0123abcd-0123-4abc-8def-0123456789ab", ConfirmSessionID: "claudecode:0123abcd-0123-4abc-8def-0123456789ab", ConfirmTreeSize: 1, IdempotencyKey: e.key()})
	e.wantNoDelete(err, "FORBIDDEN", "claude_delete_unsupported")
}

func TestDeleteTreeRead(t *testing.T) {
	t.Run("a child only /children returns is found, counted and checked", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.nat.set(func(n *delNative) { n.sess["ses_hidden"] = &delSess{dir: e.root, parent: "ses_d2", unlisted: true} })
		e.ready("ses_d2")
		_, err := e.del("ses_d2", 1)
		e.wantNoDelete(err, "INVALID_INPUT", "", "ses_d2")
		e.nat.set(func(n *delNative) { n.sess["ses_hidden"].busy = true })
		if _, err := e.del("ses_d2", 2); codeOf(err) != "SESSION_BUSY" {
			t.Fatalf("a busy hidden child: %v", err)
		}
		e.nat.set(func(n *delNative) { n.sess["ses_hidden"].busy = false })
		if out, err := e.del("ses_d2", 2); err != nil || out.TreeSize != 2 {
			t.Fatalf("with the hidden child: %+v %v", out, err)
		}
	})
	t.Run("201 nodes", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.nat.set(func(n *delNative) {
			for i := 0; i < 200; i++ {
				n.sess[fmt.Sprintf("ses_k%03d", i)] = &delSess{dir: e.root, parent: "ses_d2"}
			}
		})
		e.ready("ses_d2")
		_, err := e.del("ses_d2", 200)
		e.wantNoDelete(err, "FORBIDDEN", "tree_too_large", "ses_d2")
	})
	t.Run("a cycle", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.nat.set(func(n *delNative) { n.kids["ses_d1g"] = []string{"ses_d1c"} })
		e.ready("ses_d1")
		_, err := e.del("ses_d1", 3)
		e.wantNoDelete(err, "FORBIDDEN", "tree_too_large", "ses_d1")
	})
	t.Run("depth 17", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.nat.set(func(n *delNative) {
			parent := "ses_d2"
			for i := 0; i < 17; i++ {
				id := fmt.Sprintf("ses_deep%02d", i)
				n.sess[id] = &delSess{dir: e.root, parent: parent}
				parent = id
			}
		})
		e.ready("ses_d2")
		_, err := e.del("ses_d2", 18)
		e.wantNoDelete(err, "FORBIDDEN", "tree_too_large", "ses_d2")
	})
	t.Run("an unreadable children answer", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.nat.set(func(n *delNative) { n.fail["/session/ses_d1c/children"] = true })
		e.ready("ses_d1")
		_, err := e.del("ses_d1", 3)
		e.wantNoDelete(err, "UPSTREAM_FAILURE", "", "ses_d1")
	})
	t.Run("a child under a root without the delete mode", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.nat.set(func(n *delNative) { n.sess["ses_d1g"].dir = e.noDel })
		e.ready("ses_d1")
		_, err := e.del("ses_d1", 3)
		e.wantNoDelete(err, "FORBIDDEN", "child_outside_delete_root", "ses_d1")
	})
	t.Run("a static-ACL child", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.ready("ses_d1")
		e.policy.Sessions["ses_d1g"] = true
		_, err := e.del("ses_d1", 3)
		e.wantNoDelete(err, "FORBIDDEN", "static_acl_session", "ses_d1")
	})
	t.Run("a child outside every root", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.nat.set(func(n *delNative) { n.sess["ses_d1g"].dir = "/elsewhere" })
		e.ready("ses_d1")
		_, err := e.del("ses_d1", 3)
		e.wantNoDelete(err, "FORBIDDEN", "child_outside_delete_root", "ses_d1")
	})
	t.Run("a child added between the confirmation and the last read", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.ready("ses_d1")
		deleteHook = func(stage string) {
			if stage == "before_last_read" {
				e.nat.set(func(n *delNative) { n.sess["ses_late"] = &delSess{dir: e.root, parent: "ses_d1g"} })
			}
		}
		_, err := e.del("ses_d1", 3)
		e.wantNoDelete(err, "INVALID_INPUT", "tree_changed", "ses_d1")
	})
	t.Run("the root NOT_FOUND wins over an empty children answer", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.ready("ses_d2")
		e.nat.set(func(n *delNative) { delete(n.sess, "ses_d2") })
		_, err := e.del("ses_d2", 1)
		e.wantNoDelete(err, "NOT_FOUND", "", "ses_d2")
	})
}

func TestDeleteAuditSinkRefusesTheWrite(t *testing.T) {
	t.Run("failing intent line", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.ready("ses_d2")
		e.att.failPhase = audit.PhaseAttempt
		_, err := e.del("ses_d2", 1)
		e.wantNoDelete(err, "UPSTREAM_FAILURE", "audit_unavailable", "ses_d2")
		if !e.s.Runs.AuditLatched() {
			t.Fatal("a failed delete line did not latch the process-wide writer (reply_permission must refuse too)")
		}
	})
	t.Run("latched by a permission reply", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.ready("ses_d2")
		e.att.latched = true // a failed reply_permission line latched the one writer
		_, err := e.del("ses_d2", 1)
		e.wantNoDelete(err, "UPSTREAM_FAILURE", "audit_unavailable", "ses_d2")
		for _, ev := range e.log.events() {
			if strings.HasPrefix(ev, "native:") {
				t.Fatalf("a latched writer still made a native read: %s", ev)
			}
		}
	})
	t.Run("failing outcome line still returns the result", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.ready("ses_d2")
		e.att.failPhase = audit.PhaseResult
		out, err := e.del("ses_d2", 1)
		if err != nil || !out.Deleted || e.nat.deleteCount() != 1 {
			t.Fatalf("result hidden by an outcome-line failure: %+v %v", out, err)
		}
		if !e.att.Unavailable() || !e.s.Runs.AuditLatched() {
			t.Fatal("the latch is not set after a failed outcome line")
		}
	})
}

func TestDeleteIdleBudgetRunsOut(t *testing.T) {
	e := newDelEnv(t, nil)
	e.ready("ses_d1")
	e.nat.set(func(n *delNative) {
		n.hook = func(method, path string) {
			if path == "/permission" {
				e.advance(11 * time.Second)
			}
		}
	})
	_, err := e.del("ses_d1", 3)
	e.wantNoDelete(err, "UPSTREAM_TIMEOUT", "", "ses_d1")
}

func TestDeleteStateFailureRefusesWithZeroNativeCalls(t *testing.T) {
	e := newDelEnv(t, nil)
	e.ready("ses_d2")
	if err := os.WriteFile(filepath.Join(e.ovDir, overlay.DeletedFileName), []byte(`{"version":1,`), 0o600); err != nil {
		t.Fatal(err)
	}
	n := len(e.log.events())
	_, err := e.del("ses_d2", 1)
	e.wantNoDelete(err, "UPSTREAM_FAILURE", "delete_state_unavailable", "ses_d2")
	for _, ev := range e.log.events()[n:] {
		if strings.HasPrefix(ev, "native:") {
			t.Fatalf("a native call with an unusable deleted.json: %s", ev)
		}
	}
	v, err := e.s.call(context.Background(), "get_session", args{SessionID: "opencode:ses_d2"})
	if err != nil {
		t.Fatalf("get_session must not fail because of the preview: %v", err)
	}
	if p := v.(Session).DeletePreview; p == nil || p.State != "unavailable" {
		t.Fatalf("preview: %+v", p)
	}
}

// The live shape of PR #1005: a session in a directory that is not a Git top level is refused (ADR-036 guard 1
// keeps ADR-022 3.2 rule 3; the ADR gives no other path).
func TestDeleteRefusesTheNonGitLiveShape(t *testing.T) {
	e := newDelEnv(t, nil)
	e.ready("ses_nongit")
	_, err := e.del("ses_nongit", 1)
	e.wantNoDelete(err, "FORBIDDEN", "", "ses_nongit")
	if !strings.Contains(envelope(err).Message, "non_git") {
		t.Fatalf("message: %q", envelope(err).Message)
	}
}

func TestDeletePreview(t *testing.T) {
	get := func(t *testing.T, e *delEnv, id string) *DeletePreview {
		t.Helper()
		v, err := e.s.call(context.Background(), "get_session", args{SessionID: "opencode:" + id})
		if err != nil {
			t.Fatal(err)
		}
		return v.(Session).DeletePreview
	}
	t.Run("ids only for authorized children, a count for the rest", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.nat.set(func(n *delNative) {
			n.sess["ses_out"] = &delSess{dir: "/elsewhere/secret-dir", parent: "ses_d1", title: "hidden title"}
			n.sess["ses_nd"] = &delSess{dir: e.noDel, parent: "ses_d1"}
		})
		e.policy.Sessions["ses_acl"] = true
		e.nat.set(func(n *delNative) { n.sess["ses_acl"] = &delSess{dir: e.root, parent: "ses_d1"} })
		e.ready("ses_d1")
		p := get(t, e, "ses_d1")
		if p == nil || p.State != "ok" || p.TreeSize != 6 || p.OtherChildren != 3 || p.BlockedBy != "tree_not_deletable" {
			t.Fatalf("preview: %+v", p)
		}
		if strings.Join(p.ChildIDs, ",") != "opencode:ses_d1c,opencode:ses_d1g" {
			t.Fatalf("child_ids: %v", p.ChildIDs)
		}
		b, _ := json.Marshal(p)
		for _, leak := range []string{"ses_out", "ses_nd", "ses_acl", "secret-dir", "hidden title", "child_outside_delete_root", "static_acl_session"} {
			if strings.Contains(string(b), leak) {
				t.Fatalf("the preview leaks %q: %s", leak, b)
			}
		}
	})
	t.Run("eligible_at and archive_first", func(t *testing.T) {
		e := newDelEnv(t, nil)
		if err := e.dc.Enable(context.Background()); err != nil {
			t.Fatal(err)
		}
		e.archiveAt("ses_d2")
		p := get(t, e, "ses_d2")
		if p == nil || p.State != "ok" || p.TreeSize != 1 || p.EligibleAt != "2026-12-11T08:00:00Z" || p.BlockedBy != "archive_first" {
			t.Fatalf("preview: %+v", p)
		}
	})
	t.Run("51 nodes", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.nat.set(func(n *delNative) {
			for i := 0; i < 50; i++ {
				n.sess[fmt.Sprintf("ses_p%02d", i)] = &delSess{dir: e.root, parent: "ses_d2"}
			}
		})
		e.ready("ses_d2")
		p := get(t, e, "ses_d2")
		if p == nil || p.State != "too_large_or_slow" || p.TreeSizeAtLeast < 51 || len(p.ChildIDs) != 0 || p.TreeSize != 0 {
			t.Fatalf("preview: %+v", p)
		}
	})
	t.Run("2 s on the fake clock", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.ready("ses_d1")
		e.nat.set(func(n *delNative) {
			n.hook = func(method, path string) {
				if strings.HasSuffix(path, "/children") {
					e.advance(1500 * time.Millisecond)
				}
			}
		})
		p := get(t, e, "ses_d1")
		if p == nil || p.State != "too_large_or_slow" || len(p.ChildIDs) != 0 {
			t.Fatalf("preview: %+v", p)
		}
	})
	t.Run("absent outside a delete root", func(t *testing.T) {
		e := newDelEnv(t, nil)
		e.ready("ses_nodel")
		if p := get(t, e, "ses_nodel"); p != nil {
			t.Fatalf("preview outside a delete root: %+v", p)
		}
	})
}

func TestDeleteInputIsClosed(t *testing.T) {
	for name, a := range map[string]args{
		"no confirmation id": {SessionID: "opencode:ses_d2", ConfirmTreeSize: 1, IdempotencyKey: "kkkkkkkk"},
		"no tree size":       {SessionID: "opencode:ses_d2", ConfirmSessionID: "opencode:ses_d2", IdempotencyKey: "kkkkkkkk"},
		"tree size 201":      {SessionID: "opencode:ses_d2", ConfirmSessionID: "opencode:ses_d2", ConfirmTreeSize: 201, IdempotencyKey: "kkkkkkkk"},
		"no key":             {SessionID: "opencode:ses_d2", ConfirmSessionID: "opencode:ses_d2", ConfirmTreeSize: 1},
		"a prompt":           {SessionID: "opencode:ses_d2", ConfirmSessionID: "opencode:ses_d2", ConfirmTreeSize: 1, IdempotencyKey: "kkkkkkkk", Prompt: "x"},
	} {
		if err := validateArgs("delete_session", a); codeOf(err) != "INVALID_INPUT" {
			t.Errorf("%s: %v", name, err)
		}
	}
	// confirm_* belong to delete_session only.
	if err := validateArgs("get_session", args{SessionID: "opencode:ses_d2", ConfirmSessionID: "opencode:ses_d2"}); codeOf(err) != "INVALID_INPUT" {
		t.Errorf("confirm_session_id accepted on get_session: %v", err)
	}
}

// A tombstone hides a session from list_catalog even when a stale native answer still serves it (ADR-036 section 5).
func TestCatalogHidesATombstonedSession(t *testing.T) {
	e := newDelEnv(t, nil)
	if err := e.store.Tombstone(context.Background(), []string{"opencode:ses_d2"}); err != nil {
		t.Fatal(err)
	}
	v, err := e.s.call(context.Background(), "list_catalog", args{IncludeArchived: true})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), `"opencode:ses_d2"`) || !strings.Contains(string(b), `"opencode:ses_d3"`) {
		t.Fatalf("catalog: %s", b)
	}
}

// Review #1079 F1 (ADR-036 guard 12): a re-read after the DELETE that fails (a 500, a 403, a timeout) is not proof that the node is gone. The outcome is
// UNKNOWN_OUTCOME with that node counted in still_present, no tombstone, the units kept and no second DELETE.
func TestDeleteAFailedReReadIsNotProof(t *testing.T) {
	for name, tc := range map[string]struct {
		reread map[string]string
		want   string // still_present; "" = at least 1
	}{
		"500 on the root":    {map[string]string{"ses_d1": "500"}, "1"},
		"500 on a child":     {map[string]string{"ses_d1c": "500"}, "1"},
		"403 on a child":     {map[string]string{"ses_d1c": "403"}, "1"}, // only NOT_FOUND is proof, never another refusal
		"timeout on a child": {map[string]string{"ses_d1c": "hang"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := newDelEnv(t, nil)
			e.ready("ses_d1")
			e.nat.set(func(n *delNative) { n.reread = tc.reread })
			if strings.Contains(name, "timeout") {
				deleteBudget = 300 * time.Millisecond // the re-reads share one budget; the cleanup of newDelEnv restores it
			}
			_, err := e.del("ses_d1", 3)
			if codeOf(err) != "UNKNOWN_OUTCOME" || e.nat.deleteCount() != 1 {
				t.Fatalf("%v, %d deletes (want UNKNOWN_OUTCOME and exactly one DELETE)", err, e.nat.deleteCount())
			}
			line := e.att.lines[len(e.att.lines)-1]
			if e.att.phases[len(e.att.phases)-1] != audit.PhaseResult || line["outcome"] != "unknown" {
				t.Fatalf("outcome line: %v", line)
			}
			if got := line["still_present"]; (tc.want != "" && got != tc.want) || got == "" || got == "0" {
				t.Fatalf("still_present = %q, want %q (a failed re-read counts as present)", got, tc.want)
			}
			for _, id := range []string{"ses_d1", "ses_d1c", "ses_d1g"} {
				if e.store.Tombstoned("opencode:" + id) {
					t.Fatalf("tombstone of %s without proof", id)
				}
			}
			if e.dc.unitsUsed() != 3 {
				t.Fatalf("units %d, want 3 kept on unknown", e.dc.unitsUsed())
			}
		})
	}
}
