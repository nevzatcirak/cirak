package audit

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

// ADR-036 S1 guard 11: the session_delete field set of the attempt writer. The permission-reply
// lines are pinned byte for byte (goodLine and the result/refused lines below).

func goodDelete() Fields {
	return Fields{"tool": "delete_session", "session_id": "opencode:ses_abc", "root_id": "0", "tree_size": "3",
		"archived_hours": "25", "key_hash": "0123456789abcdef", "principal": "local"}
}

func TestDeleteLinesHaveTheirOwnEventAndMessages(t *testing.T) {
	var buf bytes.Buffer
	capture(t, &buf)
	w := newWriter()
	if err := w.WritePhase(context.Background(), PhaseAttempt, goodDelete()); err != nil {
		t.Fatal(err)
	}
	res := goodDelete()
	res["outcome"] = "deleted"
	if err := w.WritePhase(context.Background(), PhaseResult, res); err != nil {
		t.Fatal(err)
	}
	unk := goodDelete()
	unk["outcome"], unk["error_code"], unk["still_present"] = "unknown", "UNKNOWN_OUTCOME", "1"
	if err := w.WritePhase(context.Background(), PhaseResult, unk); err != nil {
		t.Fatal(err)
	}
	ref := Fields{"tool": "delete_session", "outcome": "refused", "error_code": "FORBIDDEN", "reason": "archive_first", "session_id": "opencode:ses_abc"}
	if err := w.WritePhase(context.Background(), PhaseRefused, ref); err != nil {
		t.Fatal(err)
	}
	want := "INFO session delete attempt event=session_delete tool=delete_session phase=attempt session_id=opencode:ses_abc root_id=0 tree_size=3 archived_hours=25 key_hash=0123456789abcdef principal=local human_verified=false owner=default\n" +
		"INFO session delete result event=session_delete tool=delete_session phase=result outcome=deleted session_id=opencode:ses_abc root_id=0 tree_size=3 archived_hours=25 key_hash=0123456789abcdef principal=local human_verified=false owner=default\n" +
		"INFO session delete result event=session_delete tool=delete_session phase=result outcome=unknown error_code=UNKNOWN_OUTCOME session_id=opencode:ses_abc root_id=0 tree_size=3 still_present=1 archived_hours=25 key_hash=0123456789abcdef principal=local human_verified=false owner=default\n" +
		"INFO session delete refused event=session_delete tool=delete_session phase=refused outcome=refused error_code=FORBIDDEN reason=archive_first session_id=opencode:ses_abc human_verified=false owner=default\n"
	if buf.String() != want {
		t.Fatalf("lines:\n%s\nwant:\n%s", buf.String(), want)
	}
}

func TestDeleteFieldsAreClosed(t *testing.T) {
	bad := []Fields{}
	for k, v := range map[string]string{
		"title": "x", "directory": "/srv", "prompt": "p", "decision": "reject", "permission_id": "per_x",
		"session_id": "opencode:ses_a b", "tree_size": "abc", "key_hash": "KEY", "root_id": "-1", "archived_hours": "1.5",
	} {
		f := goodDelete()
		f[k] = v
		bad = append(bad, f)
	}
	for _, k := range []string{"session_id", "root_id", "tree_size", "archived_hours", "key_hash"} {
		f := goodDelete()
		delete(f, k)
		bad = append(bad, f)
	}
	var buf bytes.Buffer
	capture(t, &buf)
	w := newWriter()
	for _, f := range bad {
		if err := w.WritePhase(context.Background(), PhaseAttempt, f); !errors.Is(err, ErrInvalid) {
			t.Errorf("%v: %v", f, err)
		}
	}
	for _, o := range []string{"replied", "refused", "", "deleted_maybe"} {
		f := goodDelete()
		f["outcome"] = o
		if err := w.WritePhase(context.Background(), PhaseResult, f); !errors.Is(err, ErrInvalid) {
			t.Errorf("result outcome %q: %v", o, err)
		}
	}
	// A permission field set never passes as a delete line and the reverse.
	f := good()
	f["tool"] = "delete_session"
	if err := w.WritePhase(context.Background(), PhaseAttempt, f); !errors.Is(err, ErrInvalid) {
		t.Errorf("permission fields as delete: %v", err)
	}
	g := goodDelete()
	g["tool"] = "reply_permission"
	if err := w.WritePhase(context.Background(), PhaseAttempt, g); !errors.Is(err, ErrInvalid) {
		t.Errorf("delete fields as permission: %v", err)
	}
	if buf.Len() != 0 || w.Unavailable() {
		t.Fatalf("an invalid line was written or latched: %q", buf.String())
	}
}

// One journal, one latch (ADR-036 guard 11): a failed delete line refuses a permission line and the reverse.
func TestDeleteAndPermissionShareTheLatch(t *testing.T) {
	for _, first := range []Fields{goodDelete(), good()} {
		capture(t, &failWriter{err: errors.New("disk full")})
		w := newWriter()
		if err := w.WritePhase(context.Background(), PhaseAttempt, first); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("failing journal: %v", err)
		}
		var buf bytes.Buffer
		capture(t, &buf)
		for _, then := range []Fields{good(), goodDelete()} {
			if err := w.WritePhase(context.Background(), PhaseAttempt, then); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("after a failed %s line, %s: %v", first["tool"], then["tool"], err)
			}
		}
		if buf.Len() != 0 {
			t.Fatalf("a latched writer wrote %q", buf.String())
		}
	}
}

// The permission-reply result and refused lines stay byte-identical after the generalisation (goodLine
// pins the attempt line in TestShapeIsAudit01).
func TestPermissionPhaseLinesAreByteIdentical(t *testing.T) {
	var buf bytes.Buffer
	capture(t, &buf)
	w := newWriter()
	r := good()
	r["outcome"], r["accepted"] = "replied", "true"
	if err := w.WritePhase(context.Background(), PhaseResult, r); err != nil {
		t.Fatal(err)
	}
	ref := Fields{"tool": "reply_permission", "outcome": "refused", "accepted": "false", "error_code": "FORBIDDEN", "reason": "audit_unavailable", "principal": "local"}
	if err := w.WritePhase(context.Background(), PhaseRefused, ref); err != nil {
		t.Fatal(err)
	}
	want := "INFO permission reply result event=permission_reply tool=reply_permission phase=result attempt=1 attempt_id=" + aid + " outcome=replied accepted=true decision=reject permission_id=per_abc123 execution_id=" + exID +
		" session_id=opencode:ses_abc native_tool=bash kind=bash scope_digest=0123456789abcdef pattern_count=2 policy_mode=reject_only policy_rule=reject_always_allowed principal=local decided_by=chat_client human_verified=false owner=default\n" +
		"INFO permission reply refused event=permission_reply tool=reply_permission phase=refused outcome=refused accepted=false error_code=FORBIDDEN reason=audit_unavailable principal=local decided_by=chat_client human_verified=false owner=default\n"
	if buf.String() != want {
		t.Fatalf("lines:\n%s\nwant:\n%s", buf.String(), want)
	}
	if strings.Contains(buf.String(), "session_delete") {
		t.Fatal("a delete attribute leaked into a permission line")
	}
}

// ADR-036 S2: a delete line carries the canonical claudecode:<uuid> session id; no other claudecode: form, and the permission-reply lines
// still take only opencode: ids.
func TestDeleteLineTakesACanonicalClaudeID(t *testing.T) {
	const id = "claudecode:0123abcd-0123-4abc-8def-0123456789ab"
	f := Fields{"tool": "delete_session", "session_id": id, "root_id": "0", "tree_size": "1", "archived_hours": "25", "key_hash": "0123456789abcdef"}
	if _, err := CheckForTesting(PhaseAttempt, f); err != nil {
		t.Fatalf("a canonical claudecode: id: %v", err)
	}
	for _, bad := range []string{"claudecode:0123ABCD-0123-4abc-8def-0123456789ab", "claudecode:0123abcd-0123-4abc-8def-0123456789a", "claudecode:x", id + " ", "claudecode:" + id} {
		f["session_id"] = bad
		if _, err := CheckForTesting(PhaseAttempt, f); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
