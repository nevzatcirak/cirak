package mcp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// ADR-041 T3: the per-item input/output is resolved from the Bridge's own history store by the execution id and the record's sequence number. Only a
// main-thread tool_use record of that execution is an item; its output is the tool_result whose tool_use_id is the call's id in the same execution.

func t3Recs(t0 time.Time) []claudecode.Record {
	call := func(seq int64, exec, id, name, input, thread string) claudecode.Record {
		return claudecode.Record{Seq: seq, At: t0, Kind: claudecode.KindAssistantBlock, ExecutionID: exec, Thread: thread,
			Block: &claudecode.Block{Type: "tool_use", ID: id, Name: name, Input: input}}
	}
	res := func(seq int64, exec, id, content string) claudecode.Record {
		return claudecode.Record{Seq: seq, At: t0, Kind: claudecode.KindToolResult, ExecutionID: exec, ToolUseID: id, Content: content}
	}
	return []claudecode.Record{
		histTurnStart(1, "e1", "p1", t0),
		call(2, "e1", "toolu_a", "Bash", `{"command":"ls -la"}`, claudecode.ThreadMain),
		res(3, "e1", "toolu_a", "total 0"),
		call(4, "e1", "toolu_b", "Read", `{"file_path":"/r/a.go"}`, claudecode.ThreadMain),
		call(5, "e1", "toolu_sub", "Bash", `{"command":"secret sub"}`, "sub:toolu_t"),
		res(6, "e1", "toolu_sub", "sub output"),
		call(7, "e1", "toolu_old", "Bash", `{"command":"old"}`, ""),
		{Seq: 8, At: t0, Kind: claudecode.KindAssistantBlock, ExecutionID: "e1", Thread: claudecode.ThreadMain, Block: &claudecode.Block{Type: "text", Text: "prose"}},
		histTurnStart(9, "e2", "p2", t0),
		res(10, "e2", "toolu_b", "a result of ANOTHER execution with the same id"),
	}
}

func t3Part(t *testing.T, recs []claudecode.Record, exec string, seq int64, part string) (dashboard.TranscriptPart, error) {
	t.Helper()
	h := &histReader{hist: map[string]claudecode.ReadResult{claudeGlobal: {Records: recs}}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	return d.TranscriptPart(context.Background(), "claudecode", claudeUUID, exec, seq, part)
}

func TestTranscriptPartInputAndOutputOfAMainThreadCall(t *testing.T) {
	recs := t3Recs(time.Unix(1_700_000_000, 0))
	in, err := t3Part(t, recs, "e1", 2, dashboard.TranscriptPartInput)
	if err != nil || !in.Recorded || in.Tool != "Bash" || in.Text != `{"command":"ls -la"}` {
		t.Errorf("input: %+v %v", in, err)
	}
	out, err := t3Part(t, recs, "e1", 2, dashboard.TranscriptPartOutput)
	if err != nil || !out.Recorded || out.Text != "total 0" {
		t.Errorf("output: %+v %v", out, err)
	}
	// an output never written is "not recorded"; a result of ANOTHER execution with the same tool id is not this call's
	none, err := t3Part(t, recs, "e1", 4, dashboard.TranscriptPartOutput)
	if err != nil || none.Recorded || none.Text != "" || none.Tool != "Read" {
		t.Errorf("unrecorded output: %+v %v", none, err)
	}
}

func TestTranscriptPartRefusesWhatThePageDoesNotDraw(t *testing.T) {
	recs := t3Recs(time.Unix(1_700_000_000, 0))
	for _, c := range []struct {
		name string
		exec string
		seq  int64
	}{
		{"a subagent call", "e1", 5},
		{"a pre-thread record", "e1", 7},
		{"a text block", "e1", 8},
		{"a tool result record", "e1", 3},
		{"a turn start", "e1", 1},
		{"the right seq under another execution", "e2", 2},
		{"a seq that does not exist", "e1", 99},
	} {
		for _, part := range []string{dashboard.TranscriptPartInput, dashboard.TranscriptPartOutput} {
			if p, err := t3Part(t, recs, c.exec, c.seq, part); !errors.Is(err, dashboard.ErrNotFound) {
				t.Errorf("%s (%s): %+v %v, want ErrNotFound", c.name, part, p, err)
			}
		}
	}
	if _, err := t3Part(t, recs, "e1", 2, "both"); !errors.Is(err, dashboard.ErrNotFound) {
		t.Errorf("an unknown part word: %v", err)
	}
}

func TestTranscriptPartUnlistedSessionAndCorruptStore(t *testing.T) {
	h := &histReader{hist: map[string]claudecode.ReadResult{claudeGlobal: {Records: t3Recs(time.Unix(1_700_000_000, 0))}}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	if _, err := d.TranscriptPart(context.Background(), "claudecode", "not-a-listed-session", "e1", 2, "input"); !errors.Is(err, dashboard.ErrNotFound) {
		t.Errorf("an unlisted session: %v", err)
	}
	if _, err := d.TranscriptPart(context.Background(), "opencode", claudeUUID, "e1", 2, "input"); !errors.Is(err, dashboard.ErrNotFound) {
		t.Errorf("another harness: %v", err)
	}
	bad := &histReader{hist: map[string]claudecode.ReadResult{claudeGlobal: {Corrupt: true}}, calls: map[string]int{}}
	d2, _ := histSource(t, bad)
	if _, err := d2.TranscriptPart(context.Background(), "claudecode", claudeUUID, "e1", 2, "input"); err == nil || errors.Is(err, dashboard.ErrNotFound) {
		t.Errorf("a corrupt store must be an error (503), not a 404: %v", err)
	}
}

// The model's main-thread tool rows carry their record's sequence number (the link of the per-item route); no other item does.
func TestTranscriptModelToolRowsCarryTheirSeq(t *testing.T) {
	m := trModel(t, t3Recs(time.Unix(1_700_000_000, 0)))
	if len(m.Runs) != 2 {
		t.Fatalf("runs: %d", len(m.Runs))
	}
	var seqs []int64
	for _, it := range m.Runs[0].Items {
		if it.Kind == dashboard.ItemTool {
			seqs = append(seqs, it.Seq)
		} else if it.Seq != 0 {
			t.Errorf("a %s item carries seq %d", it.Kind, it.Seq)
		}
	}
	if len(seqs) != 2 || seqs[0] != 2 || seqs[1] != 4 {
		t.Errorf("tool seqs %v, want [2 4]", seqs)
	}
}
