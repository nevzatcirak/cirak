package mcp

import (
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// RUN-RECORD and RUN-COST (task #2784, D229): a run that ended is read from the history record when the Bridge's memory is gone, a run the restart cut says so, and a run's cost is its own.

const (
	recRun1 = "0000000000000000000000000000aaa1"
	recRun2 = "0000000000000000000000000000aaa2"
	recRun3 = "0000000000000000000000000000aaa3"
)

func recHistory() claudecode.ReadResult {
	at := func(s int64) time.Time { return time.Unix(1700000000+s, 0).UTC() }
	return claudecode.ReadResult{Records: []claudecode.Record{
		{Seq: 1, ExecutionID: recRun1, Kind: claudecode.KindTurnStart, Prompt: "first", At: at(1)},
		{Seq: 2, ExecutionID: recRun1, Kind: claudecode.KindTurnEnd, State: "completed", CostUSD: 0.50, At: at(2)},
		{Seq: 3, ExecutionID: recRun2, Kind: claudecode.KindTurnStart, Prompt: "second", At: at(3)},
		{Seq: 4, ExecutionID: recRun2, Kind: claudecode.KindTurnEnd, State: "completed", CostUSD: 0.80, At: at(4)},
		{Seq: 5, ExecutionID: recRun3, Kind: claudecode.KindTurnStart, Prompt: "third", At: at(5)},
		{Seq: 6, ExecutionID: recRun3, Kind: claudecode.KindRestartGap, At: at(6)},
	}}
}

func TestAnEndedRunIsReadFromTheRecordAfterARestartAndSaysSoAndWhatItLacks(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge) // the fake's memory holds no run: the Bridge restarted
	f.history = recHistory()
	s := structured(t, invoke(t, client, "get_execution_status", map[string]any{"execution_id": recRun2}, false))
	if s["state"] != "completed" || s["session_id"] != claudeGlobal || s["execution_id"] != recRun2 || s["ended_at"] == nil {
		t.Fatalf("status %v", s)
	}
	rec, _ := s["record"].(map[string]any)
	if rec == nil || rec["source"] != "history_record" || rec["ended_by"] != nil || !strings.Contains(rec["note"].(string), "history record") {
		t.Fatalf("record %v", rec)
	}
	miss, _ := rec["missing"].([]any)
	for _, want := range []string{"permission_denials", "exit", "liveness", "stop_detail"} {
		found := false
		for _, m := range miss {
			found = found || m == want
		}
		if !found {
			t.Errorf("missing lacks %q: %v", want, miss)
		}
	}
	// the cost: the CLI's figure is the session's total so far, the run's own is the difference
	if s["cost_usd_reported"].(float64) != 0.80 || s["cost_usd_run"] == nil || s["cost_usd_run"].(float64) < 0.2999 || s["cost_usd_run"].(float64) > 0.3001 {
		t.Errorf("cost %v / %v", s["cost_usd_reported"], s["cost_usd_run"])
	}
	// the result: the same execution and the records of that run only
	res := structured(t, invoke(t, client, "get_execution_result", map[string]any{"execution_id": recRun2, "view": "full"}, false))
	ex, _ := res["execution"].(map[string]any)
	msgs, _ := res["messages"].([]any)
	if ex["record"] == nil || ex["state"] != "completed" || len(msgs) != 2 {
		t.Fatalf("result %v", res)
	}
	// no right comes back from a record: a recorded run cannot be interrupted
	if txt := toolText(invoke(t, client, "interrupt_execution", map[string]any{"execution_id": recRun2}, true)); !strings.Contains(txt, "NOT_FOUND") {
		t.Errorf("interrupt of a recorded run: %q", txt)
	}
	if len(f.interrupted) != 0 {
		t.Error("the adapter was asked to interrupt a run read from a record")
	}
}

func TestARunTheRestartCutHasItsOwnWordAndIsNeverCompletedNorNotFound(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	f.history = recHistory()
	s := structured(t, invoke(t, client, "get_execution_status", map[string]any{"execution_id": recRun3}, false))
	rec, _ := s["record"].(map[string]any)
	if s["state"] != "unknown" || s["ended_at"] != nil || rec == nil || rec["ended_by"] != "bridge_restart" || !strings.Contains(rec["note"].(string), "restarted while this run worked") {
		t.Fatalf("a cut run: %v", s)
	}
	if s["cost_usd_reported"] != nil || s["cost_usd_run"] != nil {
		t.Errorf("a cut run has a cost: %v", s)
	}
}

func TestARunTheRecordDoesNotHoldIsNotFoundAndNamesWhereAnOpenCodeRunIsRead(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	f.history = recHistory()
	for _, id := range []string{"00000000000000000000000000000bad", "not-an-id", strings.Repeat("a", 31)} {
		txt := toolText(invoke(t, client, "get_execution_status", map[string]any{"execution_id": id}, true))
		if !strings.Contains(txt, "NOT_FOUND") || !strings.Contains(txt, "read_session_history") {
			t.Errorf("%s: %q", id, txt)
		}
	}
}

func TestARecordOfASessionTheCallerMayNotReadIsNotShown(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	f.history = recHistory()
	delete(bridge.Policy.Sessions, claudeGlobal) // the session left the allowlist: the record is still there
	txt := toolText(invoke(t, client, "get_execution_status", map[string]any{"execution_id": recRun1}, true))
	if !strings.Contains(txt, "FORBIDDEN") || strings.Contains(txt, "completed") {
		t.Errorf("%q", txt)
	}
}

func TestTheResultCostIsTheRunsOwnAndTheSessionsTotalIsSaidAsSuch(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	f.history = recHistory()
	res := structured(t, invoke(t, client, "get_execution_result", map[string]any{"execution_id": recRun2}, false))
	sum, _ := res["summary"].(map[string]any)
	cost, _ := sum["cost"].(map[string]any)
	if cost == nil || cost["cost_usd_reported"].(float64) != 0.80 || cost["cost_usd_run"] == nil || cost["cost_usd_run"].(float64) > 0.3001 {
		t.Errorf("cost %v", cost)
	}
	// the first run of the record has no total before it: its own cost is absent, never the total
	res = structured(t, invoke(t, client, "get_execution_result", map[string]any{"execution_id": recRun1}, false))
	sum, _ = res["summary"].(map[string]any)
	cost, _ = sum["cost"].(map[string]any)
	if cost == nil || cost["cost_usd_run"] != nil || cost["cost_usd_reported"].(float64) != 0.50 {
		t.Errorf("first run cost %v", cost)
	}
}

// FIX-2841 (task #2854, D's P2-1 and P3-1..3 of #2850).

// P2-1: a question for an id nobody holds is answered by the store's index: no session history is read for it, however often it is asked and however many sessions there are.
func TestAnIdNobodyHoldsReadsNoSessionHistoryHoweverOftenItIsAsked(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	f.history = recHistory()
	for i := 0; i < 20; i++ {
		txt := toolText(invoke(t, client, "get_execution_status", map[string]any{"execution_id": "00000000000000000000000000000bad"}, true))
		if !strings.Contains(txt, "NOT_FOUND") {
			t.Fatalf("call %d: %s", i, txt)
		}
	}
	if n := f.reads.Load(); n != 0 {
		t.Errorf("20 questions for an unknown id read %d session histories", n)
	}
	if f.finds != 20 {
		t.Errorf("the index was asked %d times, want 20", f.finds)
	}
	// a hit reads the one session it names: once for the record (the run's cost comes from the same records)
	invoke(t, client, "get_execution_status", map[string]any{"execution_id": recRun2}, false)
	if n := f.reads.Load(); n != 1 {
		t.Errorf("a recorded run read %d histories, want 1", n)
	}
	// the first run of a session has no own cost (nothing before it): the answer is built from the records already read, not from a second read for the cost
	invoke(t, client, "get_execution_status", map[string]any{"execution_id": recRun1}, false)
	if n := f.reads.Load(); n != 2 {
		t.Errorf("two recorded runs read %d histories, want 2", n)
	}
}

// P3-1: a damaged history is not "not found" with the OpenCode words; the records before the damage are used, and a run that is not found says the record is damaged.
func TestADamagedHistoryIsSaidAndItsRecordsBeforeTheDamageAreUsed(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	f.history = recHistory()
	f.historyErr = claudecode.ErrHistoryCorrupt
	s := structured(t, invoke(t, client, "get_execution_status", map[string]any{"execution_id": recRun1}, false))
	if s["state"] != "completed" || s["record"] == nil {
		t.Fatalf("a run before the damage: %v", s)
	}
	f.findDamaged = true
	txt := toolText(invoke(t, client, "get_execution_status", map[string]any{"execution_id": "00000000000000000000000000000bad"}, true))
	if !strings.Contains(txt, "NOT_FOUND") || !strings.Contains(txt, "damaged") {
		t.Errorf("not found beside a damaged session: %s", txt)
	}
	f.findDamaged, f.findMore = false, true
	if txt := toolText(invoke(t, client, "get_execution_status", map[string]any{"execution_id": "00000000000000000000000000000bad"}, true)); !strings.Contains(txt, "ask again") {
		t.Errorf("sessions still to read: %s", txt)
	}
}

// P3-2: a run with a start and neither an end nor a gap is unknown and says its own note.
func TestARunWithOnlyAStartSaysItHasNoEnd(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	f.history = claudecode.ReadResult{Records: []claudecode.Record{{Seq: 1, ExecutionID: recRun1, Kind: claudecode.KindTurnStart, Prompt: "x", At: time.Unix(1700000001, 0).UTC()}}}
	s := structured(t, invoke(t, client, "get_execution_status", map[string]any{"execution_id": recRun1}, false))
	rec, _ := s["record"].(map[string]any)
	if s["state"] != "unknown" || rec == nil || rec["ended_by"] != nil || !strings.Contains(rec["note"].(string), "no end") {
		t.Errorf("start only: %v", s)
	}
}

// P3-3: wait_execution of a run in the record says it is not live (and where to read it); of a run nobody holds, what status says.
func TestWaitExecutionOfARecordedRunSaysItIsNotLive(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	f.history = recHistory()
	txt := toolText(invoke(t, client, "wait_execution", map[string]any{"execution_id": recRun2, "timeout_s": 1}, true))
	if !strings.Contains(txt, "NOT_FOUND") || !strings.Contains(txt, "not live any more") || !strings.Contains(txt, "get_execution_status") {
		t.Errorf("recorded: %s", txt)
	}
	txt = toolText(invoke(t, client, "wait_execution", map[string]any{"execution_id": "00000000000000000000000000000bad", "timeout_s": 1}, true))
	if !strings.Contains(txt, "NOT_FOUND") || !strings.Contains(txt, "read_session_history") {
		t.Errorf("unknown: %s", txt)
	}
}
