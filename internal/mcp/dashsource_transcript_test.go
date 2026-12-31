package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// ADR-041 T1: the transcript model source reads the history store only and reduces a tool call to a name and, for a file tool, a path.

func trTool(seq int64, exec, name, input, thread string, at time.Time) claudecode.Record {
	return claudecode.Record{Seq: seq, At: at, Kind: claudecode.KindAssistantBlock, ExecutionID: exec, Thread: thread,
		Block: &claudecode.Block{Type: "tool_use", ID: "toolu_x", Name: name, Input: input}}
}

func trModel(t *testing.T, recs []claudecode.Record) dashboard.TranscriptModel {
	t.Helper()
	h := &histReader{hist: map[string]claudecode.ReadResult{claudeGlobal: {Records: recs}}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	m, err := d.TranscriptModel(context.Background(), "claudecode", claudeUUID)
	if err != nil {
		t.Fatalf("TranscriptModel: %v", err)
	}
	return m
}

func TestTranscriptModelRunsAndRows(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	recs := []claudecode.Record{
		// out of order on purpose: the model sorts by seq
		histTurnEnd(9, "e1", "completed", t0.Add(40*time.Second)),
		{Seq: 1, At: t0, Kind: claudecode.KindTurnStart, ExecutionID: "e1", Prompt: "do it", Principal: "operator", KeyHashPrefix: "ab12cd34"},
		histAssistant(2, "e1", "I will read", t0.Add(time.Second)),
		trTool(3, "e1", "Read", `{"file_path":"/r/a.go","offset":3}`, claudecode.ThreadMain, t0.Add(2*time.Second)),
		trTool(4, "e1", "Bash", `{"command":"curl -u user:pw https://x && export TOKEN=abc"}`, claudecode.ThreadMain, t0.Add(3*time.Second)),
		trTool(5, "e1", "Edit", `{"file_path":"/r/b.go","old_string":"SECRET-OLD","new_string":"SECRET-NEW"}`, claudecode.ThreadMain, t0.Add(4*time.Second)),
		{Seq: 6, At: t0, Kind: claudecode.KindToolResult, ExecutionID: "e1", ToolUseID: "toolu_x", Content: "OUTPUT-SECRET-TEXT", Thread: claudecode.ThreadMain},
		{Seq: 7, At: t0, Kind: claudecode.KindAssistantBlock, ExecutionID: "e1", Block: &claudecode.Block{Type: "thinking", Text: "THINKING-TEXT"}, Thread: claudecode.ThreadMain},
		histAssistant(8, "e1", "done", t0.Add(5*time.Second)),
	}
	// A non-file tool never yields a path, even when its input has a file_path key.
	recs = append(recs, trTool(10, "e1", "Bash", `{"file_path":"/not/a/file/tool","command":"x"}`, claudecode.ThreadMain, t0.Add(6*time.Second)),
		trTool(11, "e1", "NotebookEdit", `{"file_path":"/nb"}`, claudecode.ThreadMain, t0.Add(7*time.Second)))
	recs[0].Denials, recs[0].CostUSD = 2, 0.5
	m := trModel(t, recs)
	if m.State != dashboard.TranscriptOK || len(m.Runs) != 1 {
		t.Fatalf("model %+v", m)
	}
	r := m.Runs[0]
	if r.ExecutionID != "e1" || r.State != "completed" || r.Prompt != "do it" || r.Principal != "operator" || r.KeyHash != "ab12cd34" || r.Denials != 2 || r.CostUSD != 0 /* RUN-COST: the only total of the record gives no difference */ || m.SessionCostUSD != 0.5 || !r.Ended.Equal(t0.Add(40*time.Second)) {
		t.Errorf("run %+v", r)
	}
	var kinds []string
	for _, it := range r.Items {
		kinds = append(kinds, it.Kind+":"+it.Tool+":"+it.Path)
	}
	want := "prose::,tool:Read:/r/a.go,tool:Bash:,tool:Edit:/r/b.go,prose::,tool:Bash:,tool:NotebookEdit:"
	if strings.Join(kinds, ",") != want {
		t.Errorf("items %v", kinds)
	}
	// Nothing of a command, an edit's strings, an output or a thought is in the model at all.
	b, _ := json.Marshal(m)
	for _, bad := range []string{"curl", "TOKEN", "SECRET-OLD", "SECRET-NEW", "OUTPUT-SECRET", "THINKING-TEXT", "offset", "/not/a/file/tool", "/nb"} {
		if strings.Contains(string(b), bad) {
			t.Errorf("the model carries %q", bad)
		}
	}
}

// A record without a thread is never drawn as the main thread's tool call; a subagent thread is one collapsed line.
func TestTranscriptModelThreads(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	recs := []claudecode.Record{
		histTurnStart(1, "e1", "p", t0),
		trTool(2, "e1", "Read", `{"file_path":"/r/old"}`, "", t0),
		trTool(3, "e1", "Bash", `{"command":"ls"}`, "", t0),
		trTool(4, "e1", "Read", `{"file_path":"/r/main"}`, claudecode.ThreadMain, t0),
		trTool(5, "e1", "Read", `{"file_path":"/r/sub1"}`, "sub:toolu_1", t0),
		histAssistant(6, "e1", "sub prose", t0),
		trTool(7, "e1", "Grep", `{"pattern":"x"}`, "sub:toolu_1", t0),
		trTool(8, "e1", "Read", `{"file_path":"/r/sub2"}`, "sub:toolu_2", t0),
	}
	recs[5].Thread = "sub:toolu_1"
	m := trModel(t, recs)
	var got []string
	for _, it := range m.Runs[0].Items {
		got = append(got, it.Kind+":"+it.Tool+":"+it.Path+":"+string(rune('0'+it.Count)))
	}
	want := "unknown_thread:::2,tool:Read:/r/main:0,subagent:::3,subagent:::1"
	if strings.Join(got, ",") != want {
		t.Errorf("items\n got %v\nwant %s", got, want)
	}
	if strings.Contains(trJSON(m), "/r/old") || strings.Contains(trJSON(m), "/r/sub") || strings.Contains(trJSON(m), "sub prose") {
		t.Errorf("a pre-field or subagent record leaked into the model: %s", trJSON(m))
	}
}

func trJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestTranscriptModelStates(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	ctx := context.Background()
	// zero records: empty
	if m := trModel(t, nil); m.State != dashboard.TranscriptEmpty {
		t.Errorf("no records: %+v", m)
	}
	// a corrupt store and a read error: not readable
	for name, h := range map[string]*histReader{
		"corrupt": {hist: map[string]claudecode.ReadResult{claudeGlobal: {Records: []claudecode.Record{histTurnStart(1, "e1", "p", t0)}, Corrupt: true}}, calls: map[string]int{}},
		"error":   {calls: map[string]int{}},
	} {
		d, _ := histSource(t, h)
		m, err := d.TranscriptModel(ctx, "claudecode", claudeUUID)
		if err != nil || m.State != dashboard.TranscriptNotReadable || m.Reason != dashboard.ReasonUnreadable || len(m.Runs) != 0 {
			t.Errorf("%s: %+v %v", name, m, err)
		}
	}
	// not listed / not claude: ErrNotFound
	d, _ := histSource(t, &histReader{hist: map[string]claudecode.ReadResult{}, calls: map[string]int{}})
	if _, err := d.TranscriptModel(ctx, "claudecode", "claudecode-00000000"); !errors.Is(err, dashboard.ErrNotFound) {
		t.Errorf("unlisted: %v", err)
	}
	if _, err := d.TranscriptModel(ctx, "opencode", claudeUUID); !errors.Is(err, dashboard.ErrNotFound) {
		t.Errorf("opencode: %v", err)
	}
}

// A session Cirak did not run (a native transcript is resolved, the store holds nothing) is a terminal-run session: not readable, and no native file is read here.
func TestTranscriptModelNoRunAnswers(t *testing.T) {
	if m := noRunModel(&claudecode.Admitted{}); m.State != dashboard.TranscriptNotReadable || m.Reason != dashboard.ReasonTerminalRun || len(m.Runs) != 0 {
		t.Errorf("terminal: %+v", m)
	}
	if m := noRunModel(nil); m.State != dashboard.TranscriptEmpty {
		t.Errorf("empty: %+v", m)
	}
}

// F1: a partial read (older segments left out) is carried into the model; a complete one is not marked.
func TestTranscriptModelCarriesAPartialRead(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	for _, partial := range []bool{true, false} {
		h := &histReader{hist: map[string]claudecode.ReadResult{claudeGlobal: {Records: []claudecode.Record{histTurnStart(1, "e1", "p", t0)}, Partial: partial}}, calls: map[string]int{}}
		d, _ := histSource(t, h)
		m, err := d.TranscriptModel(context.Background(), "claudecode", claudeUUID)
		if err != nil || m.State != dashboard.TranscriptOK || m.Partial != partial {
			t.Errorf("partial=%v: %+v %v", partial, m, err)
		}
	}
}

// Review #1471 P2-1 (task #1474): the create bootstrap is the FIRST run of the history and carries the fixed bootstrap prompt; the source marks it, and never on a partial read
// (the first run read is then not the first run) nor on a run whose prompt only resembles it.
func TestTranscriptModelMarksTheCreateBootstrapOnTheFirstRunOnly(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	two := []claudecode.Record{histTurnStart(1, "e1", claudecode.CirakBootstrapPrompt, t0), histTurnStart(2, "e2", claudecode.CirakBootstrapPrompt, t0.Add(time.Minute))}
	for name, c := range map[string]struct {
		recs    []claudecode.Record
		partial bool
		want    []bool
	}{
		"the first run with the bootstrap prompt": {two, false, []bool{true, false}},
		"a partial read": {two, true, []bool{false, false}},
		"another prompt": {[]claudecode.Record{histTurnStart(1, "e1", "do it", t0), histTurnStart(2, "e2", claudecode.CirakBootstrapPrompt, t0.Add(time.Minute))}, false, []bool{false, false}},
		"a prompt that only resembles the bootstrap": {[]claudecode.Record{histTurnStart(1, "e1", claudecode.CirakBootstrapPrompt+" ", t0)}, false, []bool{false}},
	} {
		h := &histReader{hist: map[string]claudecode.ReadResult{claudeGlobal: {Records: c.recs, Partial: c.partial}}, calls: map[string]int{}}
		d, _ := histSource(t, h)
		m, err := d.TranscriptModel(context.Background(), "claudecode", claudeUUID)
		if err != nil || len(m.Runs) != len(c.want) {
			t.Fatalf("%s: %+v %v", name, m, err)
		}
		for i, w := range c.want {
			if m.Runs[i].Bootstrap != w {
				t.Errorf("%s: run %d Bootstrap = %v, want %v", name, i+1, m.Runs[i].Bootstrap, w)
			}
		}
	}
}

// Task #1617 item 2: the title of a session is the first REAL prompt: the create bootstrap prompt is never one, and a session that holds only the bootstrap has no title here (the
// dashboard then names it by repository and short id).
func TestTheSessionTitleSkipsTheCreateBootstrapPrompt(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	for name, c := range map[string]struct {
		recs []claudecode.Record
		want string
	}{
		"the bootstrap then a real prompt": {[]claudecode.Record{histTurnStart(1, "e1", claudecode.CirakBootstrapPrompt, t0), histTurnStart(2, "e2", "Fix the retry test", t0.Add(time.Minute))}, "Fix the retry test"},
		"the bootstrap only":               {[]claudecode.Record{histTurnStart(1, "e1", claudecode.CirakBootstrapPrompt, t0)}, ""},
		"a real prompt first":              {[]claudecode.Record{histTurnStart(1, "e1", "Do it", t0), histTurnStart(2, "e2", "Later", t0.Add(time.Minute))}, "Do it"},
	} {
		h := &histReader{hist: map[string]claudecode.ReadResult{claudeGlobal: {Records: c.recs}}, calls: map[string]int{}}
		d, _ := histSource(t, h)
		title, _, _, err := d.claudeSummary(claudeGlobal)
		if err != nil || title != c.want {
			t.Errorf("%s: title %q (%v), want %q", name, title, err, c.want)
		}
	}
}

// Task #1617 item 7: the pinned CLI version of the Bridge's configuration reaches the model, so the page can show it.
func TestTranscriptModelCarriesThePinnedCLIVersion(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	h := &histReader{hist: map[string]claudecode.ReadResult{claudeGlobal: {Records: []claudecode.Record{histTurnStart(1, "e1", "do it", t0)}}}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	m, err := d.TranscriptModel(context.Background(), "claudecode", claudeUUID)
	if err != nil || m.CLIVersion != "2.1.322" {
		t.Fatalf("CLIVersion = %q (%v), want the fake adapter's 2.1.322", m.CLIVersion, err)
	}
	if m.WorkerProfile != "" || m.Sandbox != "" {
		t.Errorf("a fact the Bridge does not hold was filled: %q %q", m.WorkerProfile, m.Sandbox)
	}
}

// Review #1638 P2-1: the cached title is cut AFTER the dashboard's redaction, so it keeps four times what the page shows. A token that starts before the 120th rune is whole in it.
func TestTheCachedTitleKeepsAWholeTokenAcrossTheShownCut(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	token := "ghp_" + strings.Repeat("A1b2", 9)
	prompt := strings.Repeat("x", 110) + " " + token + " and more words"
	h := &histReader{hist: map[string]claudecode.ReadResult{claudeGlobal: {Records: []claudecode.Record{histTurnStart(1, "e1", prompt, t0)}}}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	title, _, _, err := d.claudeSummary(claudeGlobal)
	if err != nil || !strings.Contains(title, token) {
		t.Errorf("the title cut the token (%v): %q", err, title)
	}
	long := strings.Repeat("é", 2000)
	h = &histReader{hist: map[string]claudecode.ReadResult{claudeGlobal: {Records: []claudecode.Record{histTurnStart(1, "e1", long, t0)}}}, calls: map[string]int{}}
	d, _ = histSource(t, h)
	if title, _, _, _ = d.claudeSummary(claudeGlobal); len([]rune(title)) != maxClaudeTitleRunes+1 {
		t.Errorf("the cached title is %d runes, want %d and the cut mark", len([]rune(title)), maxClaudeTitleRunes)
	}
}
