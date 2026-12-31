package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// TranscriptModel is the dashboard's optional TranscriptModelSource (ADR-041 T1, D86 Q1): the run model of one Claude session built from the Bridge's own history store ONLY.
// It reads no JSONL and no native transcript. A tool call is reduced HERE to its name and, for a file tool, its path: the tool input (a command) and the tool result (an output)
// never leave this function, so the page cannot show them. Thinking is never recorded and never read: only "text" and "tool_use" blocks are looked at. A record written before the
// thread id existed is never drawn as the main thread's tool call. The read is not cached (once per page).
func (d *dashSource) TranscriptModel(ctx context.Context, harness, id string) (dashboard.TranscriptModel, error) {
	if harness != "claudecode" || d.claudeH == nil {
		return dashboard.TranscriptModel{}, dashboard.ErrNotFound
	}
	sess, ok := d.claudeSessionByID(ctx, id)
	if !ok {
		return dashboard.TranscriptModel{}, dashboard.ErrNotFound
	}
	res, err := d.claudeH.History(sess.ID)
	if err != nil || res.Corrupt {
		return dashboard.TranscriptModel{State: dashboard.TranscriptNotReadable, Reason: dashboard.ReasonUnreadable}, nil
	}
	m := buildTranscriptModel(res.Records)
	if d.cl != nil && d.cl.Claude != nil {
		m.CLIVersion = d.cl.Claude.Version() // the pinned CLI version of this Bridge's configuration; "" when it holds none
	}
	m.Partial = res.Partial // the read stopped at its byte bound: older history is not in Runs (the page says so)
	// the create bootstrap is the FIRST run of the history and carries the fixed bootstrap prompt (runner/create.go); on a partial read the first run read is not the first run
	if !m.Partial && len(m.Runs) > 0 && m.Runs[0].Prompt == claudecode.CirakBootstrapPrompt {
		m.Runs[0].Bootstrap = true
	}
	if len(m.Runs) == 0 {
		if len(res.Records) > 0 {
			// the store holds records but no run start: a session Cirak ran whose start the read bound left out (or a store that begins mid-run). Not a terminal run, and no
			// native read (review #1383 P2-1).
			return dashboard.TranscriptModel{State: dashboard.TranscriptNotReadable, Reason: dashboard.ReasonPartialHistory}, nil
		}
		return d.terminalTailModel(ctx, sess), nil
	}
	return m, nil
}

// terminalTailModel is ADR-041 T7 (D86 Q1b): a session with NO record in the store and an admitted native transcript shows the D70 tail, through the one existing reader (claudeNative:
// the Policy-admitted chain re-checked, one file, the same caps and redaction), and nothing wider. A tool use leaves here as its name, a tool result with no text, and the
// question text of a tool use is dropped: the model cannot show what it never holds. Any other answer (no capability, a refused or failing read) is the old "not readable".
func (d *dashSource) terminalTailModel(ctx context.Context, sess claudecode.Session) dashboard.TranscriptModel {
	m := noRunModel(sess.Admitted)
	if sess.Admitted == nil || d.cl == nil {
		return m
	}
	tl, ok := d.cl.claudeNative(ctx, sess)
	if !ok {
		return m
	}
	out := dashboard.TranscriptModel{State: dashboard.TranscriptTerminalTail, TailTruncated: tl.Truncated}
	for _, r := range tl.Records {
		e := dashboard.TailEntry{Role: r.Role, Kind: r.Kind, At: r.At}
		switch r.Kind {
		case "text":
			e.Text = r.Text
		case "tool_use":
			e.Tool = r.Tool
		case "tool_result":
		default:
			continue
		}
		out.Tail = append(out.Tail, e)
	}
	return out
}

// noRunModel is the answer for a session whose store holds no run when no tail can be read: a session Cirak never ran but whose native transcript the Bridge resolved is a
// terminal-run session (not readable); any other is empty. The tail itself is (*dashSource).terminalTailModel.
func noRunModel(admitted *claudecode.Admitted) dashboard.TranscriptModel {
	if admitted != nil {
		return dashboard.TranscriptModel{State: dashboard.TranscriptNotReadable, Reason: dashboard.ReasonTerminalRun}
	}
	return dashboard.TranscriptModel{State: dashboard.TranscriptEmpty}
}

// buildTranscriptModel is the pure reduction of history records to runs and items.
func buildTranscriptModel(in []claudecode.Record) dashboard.TranscriptModel {
	recs := append([]claudecode.Record(nil), in...)
	sort.SliceStable(recs, func(i, j int) bool { return recs[i].Seq < recs[j].Seq })
	m := dashboard.TranscriptModel{State: dashboard.TranscriptOK}
	idx := map[string]int{}                // execution id -> index in m.Runs
	subIdx := map[string]map[string]int{}  // execution id -> thread -> index of its item
	unknownIdx := map[string]int{}         // execution id -> index of its unknown-thread item
	toolIdx := map[string]map[string]int{} // execution id -> tool_use id -> index of its main-thread tool item (TOOL-OUTCOME)
	rail := newRailCounter()               // ADR-041 T4
	costs := claudecode.RunCosts(recs)
	for _, r := range recs {
		switch r.Kind {
		case claudecode.KindTurnStart:
			if _, dup := idx[r.ExecutionID]; dup {
				continue
			}
			idx[r.ExecutionID] = len(m.Runs)
			m.Runs = append(m.Runs, dashboard.TranscriptRun{ExecutionID: r.ExecutionID, Started: r.At, Prompt: r.Prompt, Principal: r.Principal, KeyHash: r.KeyHashPrefix})
		case claudecode.KindTurnEnd:
			if i, ok := idx[r.ExecutionID]; ok {
				run := &m.Runs[i]
				run.State, run.Ended, run.Denials = r.State, r.At, r.Denials
				if rc, ok := costs[r.ExecutionID]; ok { // RUN-COST (D229): the run's own spend (a difference of two totals), 0 where it is not known; the session's so far apart
					if rc.RunKnown {
						run.CostUSD = rc.Run
					}
					m.SessionCostUSD = rc.Session
				}
				run.Evidence = evidenceModel(r.Evidence)
				for _, id := range r.DeniedIDs { // a denial wins over the stream's is_error: it names the call the policy refused
					if j, ok := toolIdx[r.ExecutionID][id]; ok {
						run.Items[j].Outcome = dashboard.OutcomeDenied
					}
				}
			}
		case claudecode.KindToolResult:
			if i, ok := idx[r.ExecutionID]; ok {
				if j, ok := toolIdx[r.ExecutionID][r.ToolUseID]; ok {
					it := &m.Runs[i].Items[j]
					if r.Outcome == claudecode.OutcomeNoError || r.Outcome == claudecode.OutcomeError {
						it.Outcome = r.Outcome
					}
					if r.DurMS != nil {
						it.DurMS, it.HasDur = *r.DurMS, true
					}
				}
			}
		case claudecode.KindAssistantBlock:
			i, ok := idx[r.ExecutionID]
			if !ok || r.Block == nil {
				continue
			}
			run := &m.Runs[i]
			if r.Block.Type == "tool_use" {
				rail.add(r)
			}
			sub := len(r.Thread) > 4 && r.Thread[:4] == "sub:"
			switch {
			case sub:
				// A subagent thread (text and tool calls alike) is one collapsed line per thread.
				if subIdx[r.ExecutionID] == nil {
					subIdx[r.ExecutionID] = map[string]int{}
				}
				j, seen := subIdx[r.ExecutionID][r.Thread]
				if !seen {
					j = len(run.Items)
					subIdx[r.ExecutionID][r.Thread] = j
					run.Items = append(run.Items, dashboard.TranscriptItem{Kind: dashboard.ItemSubagent, At: r.At})
				}
				run.Items[j].Count++
			case r.Block.Type == "text":
				run.Items = append(run.Items, dashboard.TranscriptItem{Kind: dashboard.ItemProse, At: r.At, Text: r.Block.Text})
			case r.Block.Type == "tool_use" && r.Thread == claudecode.ThreadMain:
				run.Items = append(run.Items, dashboard.TranscriptItem{Kind: dashboard.ItemTool, At: r.At, Tool: r.Block.Name, Path: filePath(r.Block), Seq: r.Seq})
				if r.Block.ID != "" {
					if toolIdx[r.ExecutionID] == nil {
						toolIdx[r.ExecutionID] = map[string]int{}
					}
					toolIdx[r.ExecutionID][r.Block.ID] = len(run.Items) - 1
				}
			case r.Block.Type == "tool_use":
				// A record that states no thread: one neutral row per run, never the main thread's call.
				j, seen := unknownIdx[r.ExecutionID]
				if !seen {
					j = len(run.Items)
					unknownIdx[r.ExecutionID] = j
					run.Items = append(run.Items, dashboard.TranscriptItem{Kind: dashboard.ItemUnknownThread, At: r.At})
				}
				run.Items[j].Count++
			}
		}
	}
	rail.finish(&m)
	return m
}

// filePath is the path of a file tool (Read, Edit, Write) from its input text, and "" for every other tool: no other part of any input is carried.
func filePath(b *claudecode.Block) string {
	switch b.Name {
	case "Read", "Edit", "Write":
	default:
		return ""
	}
	var in struct {
		FilePath string `json:"file_path"`
	}
	if json.Unmarshal([]byte(b.Input), &in) != nil {
		return ""
	}
	return in.FilePath
}

// TranscriptPart is the dashboard's optional TranscriptPartSource (ADR-041 T3, Q6): the input or the output of ONE tool call, resolved from the Bridge's own
// history store by the execution id and the record's sequence number, never from a path in the request. Only a main-thread tool_use record of that
// execution is an item (exactly the calls the page draws as tool rows): a subagent call, a record written before the thread id was kept, a text block
// and any other record are ErrNotFound. The output is the tool_result of the same execution whose tool_use_id is the call's id; none is "not recorded".
// The texts are returned as stored (redacted at write time); the page redacts, cleans and caps them again.
func (d *dashSource) TranscriptPart(ctx context.Context, harness, id, execution string, seq int64, part string) (dashboard.TranscriptPart, error) {
	if harness != "claudecode" || d.claudeH == nil || (part != dashboard.TranscriptPartInput && part != dashboard.TranscriptPartOutput) || seq < 1 {
		return dashboard.TranscriptPart{}, dashboard.ErrNotFound
	}
	sess, ok := d.claudeSessionByID(ctx, id)
	if !ok {
		return dashboard.TranscriptPart{}, dashboard.ErrNotFound
	}
	res, err := d.claudeH.History(sess.ID)
	if err != nil {
		return dashboard.TranscriptPart{}, err
	}
	if res.Corrupt {
		return dashboard.TranscriptPart{}, errTranscriptCorrupt
	}
	var call *claudecode.Block
	for i := range res.Records {
		r := &res.Records[i]
		if r.Seq == seq && r.ExecutionID == execution {
			if r.Kind == claudecode.KindAssistantBlock && r.Block != nil && r.Block.Type == "tool_use" && r.Thread == claudecode.ThreadMain {
				call = r.Block
			}
			break
		}
	}
	if call == nil {
		return dashboard.TranscriptPart{}, dashboard.ErrNotFound
	}
	if part == dashboard.TranscriptPartInput {
		return dashboard.TranscriptPart{Tool: call.Name, Text: call.Input, Recorded: true}, nil
	}
	if call.ID != "" {
		for _, r := range res.Records {
			if r.Kind == claudecode.KindToolResult && r.ExecutionID == execution && r.ToolUseID == call.ID {
				return dashboard.TranscriptPart{Tool: call.Name, Text: r.Content, Recorded: true}, nil
			}
		}
	}
	return dashboard.TranscriptPart{Tool: call.Name}, nil
}

// errTranscriptCorrupt is a store that cannot be read: the per-item page answers 503, never a 404 that would read as "no such call".
var errTranscriptCorrupt = errors.New("mcp: the history store of the session could not be read")
