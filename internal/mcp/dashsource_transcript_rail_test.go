package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// ADR-041 T4: the rail's numbers are counted HERE, from the history store: tool counts of the main thread, the changes of the session (paths and +/- line counts of the
// edit tool inputs, never a string of them) and the start evidence of each run (closed words and counts).

func TestTranscriptModelCountsTheToolsOfTheMainThread(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	recs := []claudecode.Record{
		histTurnStart(1, "e1", "p", t0),
		trTool(2, "e1", "Read", `{"file_path":"/r/a.go"}`, claudecode.ThreadMain, t0),
		trTool(3, "e1", "Read", `{"file_path":"/r/b.go"}`, claudecode.ThreadMain, t0),
		trTool(4, "e1", "Bash", `{"command":"x"}`, claudecode.ThreadMain, t0),
		trTool(5, "e1", "Grep", `{"pattern":"x"}`, claudecode.ThreadMain, t0),
		trTool(6, "e1", "Grep", `{"pattern":"y"}`, claudecode.ThreadMain, t0),
		trTool(7, "e1", "Read", `{"file_path":"/r/c.go"}`, claudecode.ThreadMain, t0),
		trTool(8, "e1", "Read", `{}`, "sub:toolu_9", t0),
		trTool(9, "e1", "Bash", `{}`, "sub:toolu_9", t0),
		trTool(10, "e1", "Read", `{}`, "", t0), // a record that states no thread: counted apart, never as the main thread's
		histTurnEnd(11, "e1", "completed", t0.Add(time.Second)),
		histTurnStart(12, "e2", "q", t0.Add(2*time.Second)),
		trTool(13, "e2", "Bash", `{"command":"y"}`, claudecode.ThreadMain, t0),
		histTurnEnd(14, "e2", "completed", t0.Add(3*time.Second)),
	}
	m := trModel(t, recs)
	want := []dashboard.ToolCount{{Name: "Read", Count: 3}, {Name: "Bash", Count: 2}, {Name: "Grep", Count: 2}}
	if len(m.ToolCounts) != len(want) {
		t.Fatalf("tool counts %+v", m.ToolCounts)
	}
	for i, w := range want {
		if m.ToolCounts[i] != w {
			t.Errorf("tool count %d: %+v want %+v (by count, then name)", i, m.ToolCounts[i], w)
		}
	}
	if m.SubagentCalls != 2 || m.UnknownThreadCalls != 1 {
		t.Errorf("subagent %d unknown %d", m.SubagentCalls, m.UnknownThreadCalls)
	}
}

func TestTranscriptModelSummarisesTheChangesWithoutAnyText(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	recs := []claudecode.Record{
		histTurnStart(1, "e1", "p", t0),
		trTool(2, "e1", "Edit", `{"file_path":"/r/a.go","old_string":"one\ntwo\n","new_string":"ONE-SECRET\ntwo\nthree\n"}`, claudecode.ThreadMain, t0),
		trTool(3, "e1", "Edit", `{"file_path":"/r/a.go","old_string":"x","new_string":"p\nq"}`, claudecode.ThreadMain, t0),
		trTool(4, "e1", "Write", `{"file_path":"/r/new.go","content":"a\nb\nc"}`, claudecode.ThreadMain, t0),
		trTool(5, "e1", "Edit", `{"file_path":"/r/cut.go","old_string":"abc`, claudecode.ThreadMain, t0), // an input cut at the store's bound: not countable
		trTool(6, "e1", "Edit", `{"file_path":"/r/odd.go","old_string":5}`, claudecode.ThreadMain, t0),
		trTool(7, "e1", "Read", `{"file_path":"/r/read.go"}`, claudecode.ThreadMain, t0),
		trTool(8, "e1", "Bash", `{"file_path":"/r/bash.go","command":"rm"}`, claudecode.ThreadMain, t0),
		trTool(9, "e1", "Edit", `{"file_path":"/r/sub.go","old_string":"a","new_string":"b"}`, "sub:toolu_9", t0),
		trTool(10, "e1", "Edit", `{"file_path":"/r/nothread.go","old_string":"a","new_string":"b"}`, "", t0),
		histTurnEnd(11, "e1", "completed", t0.Add(time.Second)),
	}
	m := trModel(t, recs)
	got := map[string]dashboard.FileChange{}
	for _, c := range m.Changes {
		got[c.Path] = c
	}
	if len(m.Changes) != 3 || m.UnattributedEdits != 1 {
		t.Fatalf("changes %+v unattributed %d (only the main thread's Edit and Write calls; an input cut at the bound has no readable path)", m.Changes, m.UnattributedEdits)
	}
	if c := got["/r/a.go"]; c.Edits != 2 || c.Added != 5 || c.Removed != 3 || c.Writes != 0 || c.Unreadable != 0 {
		t.Errorf("a.go %+v: two edits, +5 -3 (2+1 lines out, 3+2 in)", c)
	}
	if c := got["/r/new.go"]; c.Writes != 1 || c.Added != 3 || c.Removed != 0 {
		t.Errorf("new.go %+v", c)
	}
	if _, ok := got["/r/cut.go"]; ok {
		t.Errorf("a cut input produced a path row")
	}
	if c := got["/r/odd.go"]; c.Unreadable != 1 || c.Edits != 1 || c.Added != 0 || c.Removed != 0 {
		t.Errorf("odd.go %+v", c)
	}
	for i := 1; i < len(m.Changes); i++ {
		if m.Changes[i-1].Path >= m.Changes[i].Path {
			t.Errorf("changes are not sorted by path: %+v", m.Changes)
		}
	}
	b, _ := json.Marshal(m)
	for _, bad := range []string{"ONE-SECRET", "three", "\\n", "two"} {
		if strings.Contains(string(b), bad) {
			t.Errorf("the model carries text of an edit: %q", bad)
		}
	}
}

func TestTranscriptModelCapsTheChangedFiles(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	recs := []claudecode.Record{histTurnStart(1, "e1", "p", t0)}
	for i := 0; i < dashboard.MaxChangedFiles+30; i++ {
		recs = append(recs, trTool(int64(2+i), "e1", "Write", `{"file_path":"/r/f`+strings.Repeat("0", 5-len(itoa(i)))+itoa(i)+`.go","content":"x"}`, claudecode.ThreadMain, t0))
	}
	recs = append(recs, histTurnEnd(9999, "e1", "completed", t0))
	m := trModel(t, recs)
	if len(m.Changes) != dashboard.MaxChangedFiles || m.ChangesMore != 30 {
		t.Fatalf("changes %d more %d", len(m.Changes), m.ChangesMore)
	}
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

func TestTranscriptModelCarriesTheStartEvidenceOfEachRun(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	end1 := histTurnEnd(3, "e1", "completed", t0.Add(time.Second))
	end1.Evidence = &claudecode.StartEvidence{Mode: "dontAsk", ModeOK: true, Login: "none", LoginOK: true, ListsKnown: true, Plugins: 2, PluginsUnapproved: 1, MCP: 3, MCPUnapproved: 1, MCPDenied: 1, ExtensionsChecked: true, Tools: 9, ToolsOK: true}
	recs := []claudecode.Record{histTurnStart(1, "e1", "p", t0), end1, histTurnStart(4, "e2", "q", t0.Add(2*time.Second)), histTurnEnd(5, "e2", "completed", t0.Add(3*time.Second))}
	m := trModel(t, recs)
	if len(m.Runs) != 2 {
		t.Fatalf("runs %d", len(m.Runs))
	}
	e := m.Runs[0].Evidence
	if e == nil || e.Mode != "dontAsk" || !e.ModeOK || e.Login != "none" || e.Plugins != 2 || e.PluginsUnapproved != 1 || e.MCP != 3 || e.MCPUnapproved != 1 || e.MCPDenied != 1 || !e.ExtensionsChecked || e.Tools != 9 || !e.ToolsOK || !e.ListsKnown {
		t.Errorf("run 1 evidence %+v", e)
	}
	if m.Runs[1].Evidence != nil {
		t.Errorf("run 2 has no recorded evidence but the model invented %+v", m.Runs[1].Evidence)
	}
	if b, _ := json.Marshal(m); strings.Contains(string(b), "SECRET") {
		t.Errorf("hostile text in the model: %s", b)
	}
}

// Review #1389 P3-1: an unreadable Write is counted as an unreadable Write.
func TestTranscriptModelCountsAnUnreadableWriteApartFromAnEdit(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	recs := []claudecode.Record{
		histTurnStart(1, "e1", "p", t0),
		trTool(2, "e1", "Write", `{"file_path":"/r/w.go","content":"a\nb"}`, claudecode.ThreadMain, t0),
		trTool(3, "e1", "Write", `{"file_path":"/r/w.go","content":5}`, claudecode.ThreadMain, t0),
		trTool(4, "e1", "Edit", `{"file_path":"/r/w.go","old_string":"x"}`, claudecode.ThreadMain, t0),
		histTurnEnd(5, "e1", "completed", t0.Add(time.Second)),
	}
	m := trModel(t, recs)
	if len(m.Changes) != 1 {
		t.Fatalf("changes %+v", m.Changes)
	}
	c := m.Changes[0]
	if c.Writes != 2 || c.Edits != 1 || c.Unreadable != 2 || c.UnreadableWrites != 1 || c.Added != 2 {
		t.Errorf("w.go %+v: two writes (one unreadable), one unreadable edit", c)
	}
}

// Review #1389 P2-1: the three checks that had no flag reach the page model.
func TestTranscriptModelCarriesTheNewEvidenceFlags(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	end := histTurnEnd(3, "e1", "unknown", t0.Add(time.Second))
	end.Evidence = &claudecode.StartEvidence{Mode: "default", ModeOK: true, Login: "none", LoginOK: true, CwdOK: false, SessionOK: true, VersionOK: false, ListsKnown: true, Tools: 3, ToolsOK: true}
	m := trModel(t, []claudecode.Record{histTurnStart(1, "e1", "p", t0), end})
	e := m.Runs[0].Evidence
	if e == nil || e.CwdOK || !e.SessionOK || e.VersionOK || e.OK {
		t.Errorf("evidence %+v", e)
	}
}
