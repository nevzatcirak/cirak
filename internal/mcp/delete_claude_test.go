package mcp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// ADR-036 S2 (D75 item 3, D77) against fakes: delete_session for a Claude Code session admitted by root. Every S1 guard that applies, plus the
// single-writer scan: read-only, typed confirmation (the id, and a tree of exactly 1), idempotency, the audit latch, the overlay, the static
// ACL, the delete mode, archive-first, the Bridge's reservation, the cap, the re-check under the reservation, the intent line before the one
// removal, never retried, and the removal proved. found -> SESSION_BUSY interactive_holder (no pid); unknown -> FORBIDDEN holder_scan_unknown.

const delClaudeUUID = "0123abcd-0123-4abc-8def-0123456789ab"
const delClaudeID = "claudecode:" + delClaudeUUID

type delClaude struct {
	*fakeRootClaude
	mu        sync.Mutex
	word      string
	pids      []int
	busy      bool
	held      map[string]bool
	checkErr  error
	removeErr error
	present   int
	removed   []claudecode.Admitted
	checked   []claudecode.Admitted
	checks    int
	scans     int
	log       *delLog
}

func (d *delClaude) HolderState(_ context.Context, uuid, dir string) (string, []int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.scans++
	d.log.add("scan:" + uuid)
	return d.word, d.pids
}

func (d *delClaude) ReserveLifecycle(session string) (func(), error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.busy || d.held[session] {
		return nil, execution.Fail("SESSION_BUSY", "busy")
	}
	d.held[session] = true
	return func() { d.mu.Lock(); delete(d.held, session); d.mu.Unlock() }, nil
}

func (d *delClaude) CheckRemoval(a claudecode.Admitted) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.checks++
	d.checked = append(d.checked, a)
	return d.checkErr
}

func (d *delClaude) RemoveSession(a claudecode.Admitted, _ func(string)) (claudecode.Removal, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.log.add("remove:" + a.UUID)
	d.removed = append(d.removed, a)
	return claudecode.Removal{ConfigRoot: "/home/u/.claude", Removed: []string{"projects/x/" + a.UUID + ".jsonl"}, Present: d.present}, d.removeErr
}

func (d *delClaude) set(f func(*delClaude)) { d.mu.Lock(); f(d); d.mu.Unlock() }

func newDelClaudeEnv(t *testing.T) (*delEnv, *delClaude) {
	t.Helper()
	e := newDelEnv(t, nil)
	dir := filepath.Join(e.root, "claudeproj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	base := newFakeClaude()
	base.sess = nil
	rc := &fakeRootClaude{fakeClaude: base, admit: map[string]claudecode.Session{}}
	rc.admit[delClaudeID] = claudecode.Session{ID: delClaudeID, Root: dir, Admitted: &claudecode.Admitted{ID: delClaudeID, UUID: delClaudeUUID, Dir: dir, Name: "n",
		Transcript: "/home/u/.claude/projects/n/" + delClaudeUUID + ".jsonl"}}
	dc := &delClaude{fakeRootClaude: rc, word: "none", held: map[string]bool{}, log: e.log}
	e.s.Claude = dc
	e.policy.EnableClaudeRootAdmission()
	return e, dc
}

func (e *delEnv) readyClaude() {
	e.t.Helper()
	if err := e.dc.Enable(context.Background()); err != nil {
		e.t.Fatal(err)
	}
	if _, _, err := e.store.Archive(context.Background(), delClaudeID, "op"); err != nil {
		e.t.Fatal(err)
	}
	e.advance(25 * time.Hour)
}

func (e *delEnv) delClaude(size int) (DeleteOutput, error) {
	return e.delArgs(args{SessionID: delClaudeID, ConfirmSessionID: delClaudeID, ConfirmTreeSize: size, IdempotencyKey: e.key()})
}

// wantNoClaudeDelete is wantNoDelete for the Claude path: no removal, no tombstone, no reservation, no unit.
func (e *delEnv) wantNoClaudeDelete(dc *delClaude, err error, code, reason string) {
	e.t.Helper()
	e.wantNoDelete(err, code, reason)
	dc.mu.Lock()
	defer dc.mu.Unlock()
	if len(dc.removed) != 0 || e.store.Tombstoned(delClaudeID) || len(dc.held) != 0 {
		e.t.Fatalf("a refused call removed %d, tombstoned %v, kept the reservation %v", len(dc.removed), e.store.Tombstoned(delClaudeID), dc.held)
	}
	for _, ph := range e.att.phases {
		if ph == "attempt" {
			e.t.Fatal("a refused call wrote the intent line")
		}
	}
}

func TestClaudeDeleteRemovesAnEligibleSession(t *testing.T) {
	e, dc := newDelClaudeEnv(t)
	e.readyClaude()
	out, err := e.delClaude(1)
	if err != nil || !out.Deleted || out.SessionID != delClaudeID || out.TreeSize != 1 || out.Root != e.root || out.HumanVerified {
		t.Fatalf("delete: %+v %v", out, err)
	}
	if strings.Join(out.NotRemoved, ",") != strings.Join(claudecode.NotRemoved, ",") {
		t.Fatalf("not_removed %v", out.NotRemoved)
	}
	if len(dc.removed) != 1 || dc.removed[0].Transcript == "" || !e.store.Tombstoned(delClaudeID) || len(dc.held) != 0 {
		t.Fatalf("removed %v tombstoned %v held %v", dc.removed, e.store.Tombstoned(delClaudeID), dc.held)
	}
	// order: the scans and the checks before the intent line, the one removal after it, then the result line
	ev := strings.Join(e.log.events(), " ")
	if !strings.Contains(ev, "scan:"+delClaudeUUID+" scan:"+delClaudeUUID+" audit:attempt: remove:"+delClaudeUUID+" audit:result:deleted") {
		t.Fatalf("order: %s", ev)
	}
	if dc.checks != 2 || dc.scans != 2 || e.dc.unitsUsed() != 1 {
		t.Fatalf("checks %d scans %d units %d", dc.checks, dc.scans, e.dc.unitsUsed())
	}
	// a replay makes no second removal and writes no line
	lines := len(e.att.lines)
	again, err := e.delArgs(args{SessionID: delClaudeID, ConfirmSessionID: delClaudeID, ConfirmTreeSize: 1, IdempotencyKey: e.keyAt(e.keyCount)})
	if err != nil || !again.Replay || len(dc.removed) != 1 || len(e.att.lines) != lines {
		t.Fatalf("replay: %+v %v removed %d", again, err, len(dc.removed))
	}
}

func TestClaudeDeleteGuards(t *testing.T) {
	for name, tc := range map[string]struct {
		mod          func(*delEnv, *delClaude)
		size         int
		code, reason string
	}{
		"a human holds it":           {func(e *delEnv, d *delClaude) { d.word, d.pids = "found", []int{77777} }, 1, "SESSION_BUSY", "interactive_holder"},
		"the scan cannot tell":       {func(e *delEnv, d *delClaude) { d.word = "unknown" }, 1, "FORBIDDEN", "holder_scan_unknown"},
		"a Bridge run holds it":      {func(e *delEnv, d *delClaude) { d.busy = true }, 1, "SESSION_BUSY", ""},
		"a tree size other than 1":   {nil, 2, "INVALID_INPUT", reasonConfirm},
		"a symlinked component":      {func(e *delEnv, d *delClaude) { d.checkErr = claudecode.ErrUnsafeComponent }, 1, "FORBIDDEN", reasonStoreUnsafe},
		"the chain changed":          {func(e *delEnv, d *delClaude) { d.checkErr = claudecode.ErrChainChanged }, 1, "FORBIDDEN", reasonStoreUnsafe},
		"over the removal bound":     {func(e *delEnv, d *delClaude) { d.checkErr = claudecode.ErrRemovalBound }, 1, "FORBIDDEN", reasonTreeTooLarge},
		"read-only":                  {func(e *delEnv, d *delClaude) { e.s.ReadOnly = true }, 1, "FORBIDDEN", ""},
		"on the static ACL":          {func(e *delEnv, d *delClaude) { e.policy.Sessions[delClaudeID] = true }, 1, "FORBIDDEN", reasonStaticACL},
		"not admitted":               {func(e *delEnv, d *delClaude) { delete(d.admit, delClaudeID) }, 1, "NOT_FOUND", ""},
		"the audit writer latched":   {func(e *delEnv, d *delClaude) { e.att.latched = true }, 1, "", ""},
		"an adapter without removal": {func(e *delEnv, d *delClaude) { e.s.Claude = d.fakeRootClaude }, 1, "FORBIDDEN", reasonClaudeDelete},
	} {
		t.Run(name, func(t *testing.T) {
			e, dc := newDelClaudeEnv(t)
			e.readyClaude()
			if tc.mod != nil {
				tc.mod(e, dc)
			}
			_, err := e.delClaude(tc.size)
			if tc.code == "" { // the latched writer: refused with its own code, and no line can be written
				if err == nil || len(dc.removed) != 0 {
					t.Fatalf("a latched audit writer: %v removed %d", err, len(dc.removed))
				}
				return
			}
			e.wantNoClaudeDelete(dc, err, tc.code, tc.reason)
			if tc.reason == "interactive_holder" && strings.Contains(err.Error(), "77777") {
				t.Fatalf("the refusal names the holder's pid: %v", err)
			}
		})
	}
}

func TestClaudeDeleteNeedsArchiveFirstAndTheDeleteMode(t *testing.T) {
	e, dc := newDelClaudeEnv(t)
	if err := e.dc.Enable(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := e.delClaude(1) // not archived
	e.wantNoClaudeDelete(dc, err, "FORBIDDEN", reasonArchiveFirst)
	if _, _, err := e.store.Archive(context.Background(), delClaudeID, "op"); err != nil {
		t.Fatal(err)
	}
	e.advance(23 * time.Hour) // archived, but not long enough
	_, err = e.delClaude(1)
	e.wantNoClaudeDelete(dc, err, "FORBIDDEN", reasonArchiveFirst)
	e.advance(2 * time.Hour)
	dc.admit[delClaudeID] = claudecode.Session{ID: delClaudeID, Root: e.noDel, Admitted: dc.admit[delClaudeID].Admitted} // a root without the delete mode
	_, err = e.delClaude(1)
	e.wantNoClaudeDelete(dc, err, "FORBIDDEN", "")
}

func TestClaudeDeleteRechecksUnderTheReservation(t *testing.T) {
	for name, mod := range map[string]func(*delEnv, *delClaude){
		"a human resumes it":       func(e *delEnv, d *delClaude) { d.set(func(d *delClaude) { d.word = "found" }) },
		"the scan stops answering": func(e *delEnv, d *delClaude) { d.set(func(d *delClaude) { d.word = "unknown" }) },
		"it is unarchived":         func(e *delEnv, d *delClaude) { _, _ = e.store.Unarchive(context.Background(), delClaudeID) },
		"the store changes":        func(e *delEnv, d *delClaude) { d.set(func(d *delClaude) { d.checkErr = claudecode.ErrChainChanged }) },
		"the transcript is replaced": func(e *delEnv, d *delClaude) {
			s := d.admit[delClaudeID]
			a := *s.Admitted
			a.Transcript += ".x"
			s.Admitted = &a
			d.admit[delClaudeID] = s
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, dc := newDelClaudeEnv(t)
			e.readyClaude()
			deleteHook = func(stage string) {
				if stage == "before_last_read" {
					mod(e, dc)
				}
			}
			_, err := e.delClaude(1)
			if err == nil {
				t.Fatal("the re-check let the removal run")
			}
			e.wantNoClaudeDelete(dc, err, codeOf(err), "")
		})
	}
}

func TestClaudeDeleteUnprovedIsUnknownAndNeverRetried(t *testing.T) {
	for name, mod := range map[string]func(*delClaude){
		"a target still present": func(d *delClaude) { d.present = 1 },
		"the removal failed":     func(d *delClaude) { d.removeErr = os.ErrPermission; d.present = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			e, dc := newDelClaudeEnv(t)
			e.readyClaude()
			mod(dc)
			_, err := e.delClaude(1)
			if codeOf(err) != "UNKNOWN_OUTCOME" || len(dc.removed) != 1 || e.store.Tombstoned(delClaudeID) {
				t.Fatalf("%v removed %d tombstoned %v", err, len(dc.removed), e.store.Tombstoned(delClaudeID))
			}
			res := e.att.lines[len(e.att.lines)-1]
			if res["outcome"] != "unknown" || res["still_present"] == "0" {
				t.Fatalf("result line %v", res)
			}
		})
	}
}

func TestClaudeDeleteWithoutTheAdapterIsUnsupported(t *testing.T) {
	e := newDelEnv(t, nil) // no Claude adapter
	_, err := e.delArgs(args{SessionID: delClaudeID, ConfirmSessionID: delClaudeID, ConfirmTreeSize: 1, IdempotencyKey: e.key()})
	e.wantNoDelete(err, "FORBIDDEN", reasonClaudeDelete)
}

// keyAt is the idempotency key e.key() returned as its n-th value.
func (e *delEnv) keyAt(n int) string { return fmt.Sprintf("key-%08d", n) }

// get_session of a Claude session under a delete root carries the preview: a tree of 1, the archive-first time and what blocks it.
func TestClaudeGetSessionCarriesTheDeletePreview(t *testing.T) {
	e, dc := newDelClaudeEnv(t)
	get := func() *DeletePreview {
		t.Helper()
		v, err := e.s.call(context.Background(), "get_session", args{SessionID: delClaudeID})
		if err != nil {
			t.Fatal(err)
		}
		return v.(Session).DeletePreview
	}
	if err := e.dc.Enable(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p := get(); p == nil || p.State != previewOK || p.TreeSize != 1 || p.BlockedBy != reasonArchiveFirst {
		t.Fatalf("not archived: %+v", p)
	}
	if _, _, err := e.store.Archive(context.Background(), delClaudeID, "op"); err != nil {
		t.Fatal(err)
	}
	e.advance(25 * time.Hour)
	if p := get(); p == nil || p.BlockedBy != "" || p.EligibleAt == "" {
		t.Fatalf("eligible: %+v", p)
	}
	dc.fakeClaude.state = "running"
	if p := get(); p == nil || p.BlockedBy != reasonPreviewBusy {
		t.Fatalf("a Bridge run: %+v", p)
	}
	dc.fakeClaude.state = "idle"
	dc.admit[delClaudeID] = claudecode.Session{ID: delClaudeID, Root: e.noDel, Admitted: dc.admit[delClaudeID].Admitted}
	if p := get(); p != nil {
		t.Fatalf("outside every delete root: %+v", p)
	}
	if len(dc.removed) != 0 || dc.scans != 0 {
		t.Fatal("the preview removed or scanned")
	}
}

// scanOnlyClaude has the scan and the reservation but no removal.
type scanOnlyClaude struct {
	*fakeRootClaude
	d *delClaude
}

func (s *scanOnlyClaude) HolderState(ctx context.Context, uuid, dir string) (string, []int) {
	return s.d.HolderState(ctx, uuid, dir)
}
func (s *scanOnlyClaude) ReserveLifecycle(id string) (func(), error) { return s.d.ReserveLifecycle(id) }

func TestClaudeDeleteRefusesBeforeTheScanAndTheIntentLine(t *testing.T) {
	t.Run("archive-first refuses before the reservation and the scan", func(t *testing.T) {
		e, dc := newDelClaudeEnv(t)
		if err := e.dc.Enable(context.Background()); err != nil {
			t.Fatal(err)
		}
		_, err := e.delClaude(1)
		e.wantNoClaudeDelete(dc, err, "FORBIDDEN", reasonArchiveFirst)
		if dc.scans != 0 || dc.checks != 0 {
			t.Fatalf("scans %d checks %d before the archive-first refusal", dc.scans, dc.checks)
		}
	})
	t.Run("an unsafe store refuses at the first check, before the cap and the re-check", func(t *testing.T) {
		e, dc := newDelClaudeEnv(t)
		e.readyClaude()
		dc.checkErr = claudecode.ErrUnsafeComponent
		_, err := e.delClaude(1)
		e.wantNoClaudeDelete(dc, err, "FORBIDDEN", reasonStoreUnsafe)
		if dc.checks != 1 || dc.scans != 1 {
			t.Fatalf("checks %d scans %d, want the first check to refuse", dc.checks, dc.scans)
		}
	})
	t.Run("an intent line that cannot be written means no removal", func(t *testing.T) {
		e, dc := newDelClaudeEnv(t)
		e.readyClaude()
		e.att.failPhase = "attempt"
		_, err := e.delClaude(1)
		if err == nil || len(dc.removed) != 0 || e.store.Tombstoned(delClaudeID) {
			t.Fatalf("%v removed %d", err, len(dc.removed))
		}
	})
	t.Run("an adapter with the scan and the reservation but no removal", func(t *testing.T) {
		e, dc := newDelClaudeEnv(t)
		e.readyClaude()
		e.s.Claude = &scanOnlyClaude{fakeRootClaude: dc.fakeRootClaude, d: dc}
		_, err := e.delClaude(1)
		e.wantNoClaudeDelete(dc, err, "FORBIDDEN", reasonClaudeDelete)
	})
}

// #1265 F3 (task #1273): the re-admission under the reservation is the one the last check and the removal use, not the first read. The
// fake answers the second admission with a different (fresh) chain value; both the last CheckRemoval and RemoveSession must get it.
func TestClaudeDeleteUsesTheFreshAdmission(t *testing.T) {
	e, dc := newDelClaudeEnv(t)
	e.readyClaude()
	fresh := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	deleteHook = func(stage string) {
		if stage == "before_last_read" {
			s := dc.admit[delClaudeID]
			a := *s.Admitted
			a.MTime = fresh // same directory and transcript: the re-check passes
			s.Admitted = &a
			dc.admit[delClaudeID] = s
		}
	}
	t.Cleanup(func() { deleteHook = nil })
	if out, err := e.delClaude(1); err != nil || !out.Deleted {
		t.Fatalf("delete: %+v %v", out, err)
	}
	if len(dc.checked) != 2 || !dc.checked[0].MTime.IsZero() || !dc.checked[1].MTime.Equal(fresh) {
		t.Fatalf("the checks saw %v, want the first read then the fresh admission", dc.checked)
	}
	if len(dc.removed) != 1 || !dc.removed[0].MTime.Equal(fresh) {
		t.Fatalf("the removal got %v, want the fresh admission", dc.removed)
	}
}
