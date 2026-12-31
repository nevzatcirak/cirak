package claudecode

import (
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/steps"
)

// LIVE-1 (#3001): what the console's live view reads from the Bridge's own record.

func TestTheInitEventNamesTheModelTheRunUses(t *testing.T) {
	e := DecodeLine([]byte(`{"type":"system","subtype":"init","session_id":"s","model":"claude-sonnet-4-5-20250929","tools":[]}`))
	if e.Init == nil || e.Init.Model != "claude-sonnet-4-5-20250929" {
		t.Fatalf("%+v", e.Init)
	}
	if e := DecodeLine([]byte(`{"type":"system","subtype":"init","session_id":"s"}`)); e.Init == nil || e.Init.Model != "" {
		t.Errorf("a model that was not named is %q", e.Init.Model)
	}
}

func TestATurnEndKeepsTheModelAndTheStopReasonAsPlainWordsOnly(t *testing.T) {
	s, _ := newStore(t, nil)
	if err := s.BeginTurn(testUUID, "exec-1", TurnStart{Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	if err := s.EndTurn(testUUID, "exec-1", TurnEnd{State: "failed", Row: "3", ExitClass: "zero", Model: "claude-opus-4-1", StopReason: "limit_turns"}); err != nil {
		t.Fatal(err)
	}
	if err := s.BeginTurn(testUUID, "exec-2", TurnStart{Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	if err := s.EndTurn(testUUID, "exec-2", TurnEnd{State: "completed", Row: "3", ExitClass: "zero", Model: "has space; rm -rf /", StopReason: strings.Repeat("x", 50)}); err != nil {
		t.Fatal(err)
	}
	res, err := s.Read(testUUID)
	if err != nil {
		t.Fatal(err)
	}
	var ends []Record
	for _, r := range res.Records {
		if r.Kind == KindTurnEnd {
			ends = append(ends, r)
		}
	}
	if len(ends) != 2 || ends[0].Model != "claude-opus-4-1" || ends[0].StopReason != "limit_turns" || ends[1].Model != "" || ends[1].StopReason != "" {
		t.Errorf("%+v", ends)
	}
}

func TestTailReadsOnlyTheEndOfTheNewestSegmentAndSkipsTheCutLine(t *testing.T) {
	s, _ := newStore(t, nil)
	if err := s.BeginTurn(testUUID, "exec-1", TurnStart{Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		mustAppend(t, s, "exec-1", Record{Kind: KindAssistantBlock, Block: &Block{Type: "tool_use", ID: "toolu_" + itoa(i), Name: "Read", Input: `{"file_path":"/r/file` + itoa(i) + `.go"}`}})
	}
	if err := s.EndTurn(testUUID, "exec-1", TurnEnd{State: "completed", Row: "3", ExitClass: "zero"}); err != nil {
		t.Fatal(err)
	}
	all, err := s.Read(testUUID)
	if err != nil {
		t.Fatal(err)
	}
	recs, err := s.Tail(testUUID, 4096)
	if err != nil || len(recs) == 0 || len(recs) >= len(all.Records) {
		t.Fatalf("%d of %d records, %v", len(recs), len(all.Records), err)
	}
	if last := recs[len(recs)-1]; last.Kind != KindTurnEnd || last.State != "completed" {
		t.Errorf("last %+v", last)
	}
	for i := 1; i < len(recs); i++ {
		if recs[i].Seq != recs[i-1].Seq+1 {
			t.Fatalf("a cut line was kept: seq %d after %d", recs[i].Seq, recs[i-1].Seq)
		}
	}
	whole, err := s.Tail(testUUID, 1<<30) // a bound larger than the file reads it all
	if err != nil || len(whole) != len(all.Records) {
		t.Errorf("whole %d of %d, %v", len(whole), len(all.Records), err)
	}
	if none, err := s.Tail(testUUID, 0); err != nil || none != nil {
		t.Errorf("a zero bound read %d: %v", len(none), err)
	}
	if _, err := s.Tail("not-a-uuid", 100); err == nil {
		t.Error("an invalid session was read")
	}
	if recs, err := s.Tail("11111111-2222-4333-8444-555555555555", 100); err != nil || len(recs) != 0 {
		t.Errorf("a session with no record: %d %v", len(recs), err)
	}
}

func TestTailStepsReadsTheLastRunFromTheRecordAfterARestart(t *testing.T) {
	s, _ := newStore(t, nil)
	if err := s.BeginTurn(testUUID, "exec-1", TurnStart{Prompt: "SECRET PROMPT TEXT"}); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, s, "exec-1", Record{Kind: KindAssistantBlock, Block: &Block{Type: "text", Text: "SECRET REPLY"}})
	mustAppend(t, s, "exec-1", Record{Kind: KindAssistantBlock, Block: &Block{Type: "tool_use", ID: "toolu_1", Name: "Bash", Input: `{"command":"go test ./... --token=SECRET-TOKEN"}`}})
	mustAppend(t, s, "exec-1", Record{Kind: KindToolResult, ToolUseID: "toolu_1", Content: "SECRET OUTPUT", Outcome: "error"})
	mustAppend(t, s, "exec-1", Record{Kind: KindAssistantBlock, Block: &Block{Type: "tool_use", ID: "toolu_2", Name: "Write", Input: `{"file_path":"/SECRET-DIR/out.md"}`}})
	if err := s.EndTurn(testUUID, "exec-1", TurnEnd{State: "failed", Row: "3", ExitClass: "zero", Model: "claude-sonnet-4-5-20250929", StopReason: "limit_time"}); err != nil {
		t.Fatal(err)
	}
	tl, err := s.TailSteps(testUUID, steps.TailBytes)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, st := range tl.Steps {
		got = append(got, string(st.Kind)+":"+st.Name)
		if st.Failed {
			got[len(got)-1] += "!"
		}
	}
	if strings.Join(got, " ") != "message: think: test:! write:out.md" {
		t.Errorf("steps %v", got)
	}
	if tl.End == nil || tl.End.Kind != "limit" || tl.End.Limit != "time" || tl.Model != "Sonnet 4.5" {
		t.Errorf("end %+v model %q", tl.End, tl.Model)
	}
}
