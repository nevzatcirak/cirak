package audit

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

// ADR-038 section 6.2 (W5): every workspace transition writes lines through the attempt writer, the same writer, journal, lock and latch. The field set is closed.

const wsID = "ws_abcdefghijklmnopqrstuvwxyz"

func goodWS() Fields {
	return Fields{"tool": "workspace_transition", "transition": "stop", "reason": "idle_stop", "workspace_id": wsID}
}

func TestWorkspaceTransitionLinesHaveTheirOwnEventAndMessages(t *testing.T) {
	var buf bytes.Buffer
	capture(t, &buf)
	w := newWriter()
	if err := w.WritePhase(context.Background(), PhaseAttempt, goodWS()); err != nil {
		t.Fatal(err)
	}
	res := goodWS()
	res["outcome"], res["files"], res["bytes"] = "done", "3", "12345"
	if err := w.WritePhase(context.Background(), PhaseResult, res); err != nil {
		t.Fatal(err)
	}
	del := goodWS()
	del["transition"], del["outcome"], del["reason"] = "delete", "done", "delete_manual"
	if err := w.WritePhase(context.Background(), PhaseResult, del); err != nil {
		t.Fatalf("a delete transition line: %v", err)
	}
	fail := goodWS()
	fail["transition"], fail["outcome"], fail["reason"] = "dormant", "failed", "export_over_bound"
	if err := w.WritePhase(context.Background(), PhaseResult, fail); err != nil {
		t.Fatal(err)
	}
	ref := goodWS()
	ref["transition"], ref["outcome"], ref["reason"] = "start", "refused", "start_cap"
	if err := w.WritePhase(context.Background(), PhaseRefused, ref); err != nil {
		t.Fatal(err)
	}
	want := "INFO workspace transition attempt event=workspace_transition tool=workspace_transition phase=attempt transition=stop reason=idle_stop workspace_id=" + wsID + " owner=default\n" +
		"INFO workspace transition result event=workspace_transition tool=workspace_transition phase=result transition=stop outcome=done reason=idle_stop workspace_id=" + wsID + " files=3 bytes=12345 owner=default\n" +
		"INFO workspace transition result event=workspace_transition tool=workspace_transition phase=result transition=delete outcome=done reason=delete_manual workspace_id=" + wsID + " owner=default\n" +
		"INFO workspace transition result event=workspace_transition tool=workspace_transition phase=result transition=dormant outcome=failed reason=export_over_bound workspace_id=" + wsID + " owner=default\n" +
		"INFO workspace transition refused event=workspace_transition tool=workspace_transition phase=refused transition=start outcome=refused reason=start_cap workspace_id=" + wsID + " owner=default\n"
	if buf.String() != want {
		t.Fatalf("lines:\n%s\nwant:\n%s", buf.String(), want)
	}
}

func TestWorkspaceTransitionFieldsAreClosed(t *testing.T) {
	var bad []Fields
	for k, v := range map[string]string{
		"title": "x", "directory": "/srv/p", "prompt": "p", "path": "/etc/passwd", "session_id": "opencode:ses_a",
		"transition": "remove", "workspace_id": "ws_x", "reason": "has space", "files": "-1", "bytes": "1.5", "outcome": "deleted",
	} {
		f := goodWS()
		f[k] = v
		bad = append(bad, f)
	}
	for _, k := range []string{"transition", "reason", "workspace_id"} {
		f := goodWS()
		delete(f, k)
		bad = append(bad, f)
	}
	for _, f := range bad {
		var buf bytes.Buffer
		capture(t, &buf)
		err := newWriter().WritePhase(context.Background(), PhaseAttempt, f)
		if !errors.Is(err, ErrInvalid) || buf.Len() != 0 {
			t.Errorf("%v: err %v, wrote %q", f, err, buf.String())
		}
	}
	// an intent line carries no outcome; a result carries one; a refusal is outcome=refused; nothing of the cross rules slips
	a := goodWS()
	a["outcome"] = "done"
	if err := newWriter().WritePhase(context.Background(), PhaseAttempt, a); !errors.Is(err, ErrInvalid) {
		t.Errorf("an intent line with an outcome: %v", err)
	}
	if err := newWriter().WritePhase(context.Background(), PhaseResult, goodWS()); !errors.Is(err, ErrInvalid) {
		t.Errorf("a result without an outcome: %v", err)
	}
	r := goodWS()
	r["outcome"] = "done"
	if err := newWriter().WritePhase(context.Background(), PhaseRefused, r); !errors.Is(err, ErrInvalid) {
		t.Errorf("a refusal that says done: %v", err)
	}
	// the permission and delete tools are untouched by the new one
	if _, err := CheckForTesting(PhaseAttempt, Fields{"tool": "workspace_transition", "transition": "stop", "reason": "idle_stop", "workspace_id": wsID, "decision": "reject"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a permission field in a workspace line: %v", err)
	}
}

func TestAFailedWorkspaceLineLatchesTheSameWriter(t *testing.T) {
	w := newWriter()
	restore := w.SetJournalForTesting(panicky{})
	defer restore()
	if err := w.WritePhase(context.Background(), PhaseAttempt, goodWS()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err %v", err)
	}
	if !w.Unavailable() {
		t.Fatal("the writer is not latched")
	}
	if err := w.WritePhase(context.Background(), PhaseAttempt, goodDelete()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("a delete line after a failed workspace line: %v", err)
	}
}

// WS-CLEAN (ADR-038 A12): the clear of a cache is a transition of its own; a word that is not one is refused
func TestTheClearOfACacheIsAnAllowedTransitionAndNothingNear(t *testing.T) {
	w := newWriter()
	var buf bytes.Buffer
	capture(t, &buf)
	ok := goodWS()
	ok["transition"], ok["outcome"], ok["reason"] = "clear_cache", "failed", "clear_failed"
	if err := w.WritePhase(context.Background(), PhaseResult, ok); err != nil {
		t.Fatalf("a clear_cache line: %v", err)
	}
	for _, bad := range []string{"clear", "clear_cache_all", "clean", "clear_cache "} {
		f := goodWS()
		f["transition"] = bad
		if err := w.WritePhase(context.Background(), PhaseAttempt, f); err == nil {
			t.Errorf("transition %q was written", bad)
		}
	}
}
