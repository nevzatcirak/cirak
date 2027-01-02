package mcp

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// ADR-031 slice S3: the timeline reader of the production dashboard source. It adds NO route and NO mutating call; it
// feeds dashboard.BuildTimeline with the three item sources of ONE admitted session. Redaction, the page and the JSON
// twin are slice S4, so nothing here is served yet.

// newTimelineGeneration is the Bridge process's random 64-bit generation token (chosen once at start).
func newTimelineGeneration() uint64 {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return uint64(time.Now().UnixNano()) // never reused across restarts in practice; a cursor then expires with the process
	}
	return binary.BigEndian.Uint64(b[:])
}

// claudeReader is all the dashboard may do with the Claude adapter: read its history store and the live view of an execution
// it holds. It has no way to send, interrupt, release or spawn (R787-FIX-2, #796 O2).
type claudeReader interface {
	History(session string) (claudecode.ReadResult, error)
	Owns(executionID string) bool
	Get(executionID string) (execution.Execution, error)
}

// claudeReaderOf narrows the adapter, or returns nil (a nil interface) when there is none.
func claudeReaderOf(h ClaudeHarness) claudeReader {
	if h == nil {
		return nil
	}
	return h
}

// UseAudit hands the source the read-only audit ring the dashboard's audit pages already use.
func (d *dashSource) UseAudit(a dashboard.AuditSource) {
	d.mu.Lock()
	d.audit = a
	d.mu.Unlock()
}

func (d *dashSource) auditSource() dashboard.AuditSource {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.audit
}

const claudeNotEnabled = "the Claude Code adapter is not enabled in this process, so its history is not read"

// SessionTimeline reads one page of the session's timeline. An unlisted session is dashboard.ErrNotFound before any
// native call (the same admission as SessionDetail); a claudecode: session never reaches the OpenCode client: its prompts
// and assistant text (items 2 and 3) and its executions (item 6) come from the ADR-021 history store, read-only, and its
// audit items from the ring. Item 7 for a live Claude execution is its liveness block; it has no permission wait.
func (d *dashSource) SessionTimeline(ctx context.Context, harness, id string, page dashboard.TimelinePage) (dashboard.Timeline, error) {
	qualified := harness + ":" + id
	in := dashboard.TimelineInput{Generation: d.gen}
	switch harness {
	case "claudecode":
		if !d.claudeListed(ctx, id) {
			return dashboard.Timeline{}, dashboard.ErrNotFound
		}
		if page.Expand != "" {
			return d.claudeExpand(id, page)
		}
		d.claudeInput(id, &in, page.Redactor)
	default:
		_, c, err := d.authorizedOpenCode(ctx, harness, id)
		if err != nil {
			return dashboard.Timeline{}, err
		}
		archived, err := d.archivedState(ctx, qualified)
		if err != nil {
			return dashboard.Timeline{}, err
		}
		if archived && !dashboard.ArchivedShown(ctx) {
			return dashboard.Timeline{}, dashboard.ErrNotFound
		}
		if page.Expand != "" {
			return d.openCodeExpand(ctx, c, id, page)
		}
		in.Native = openCodeNative{c: c, id: id, red: page.Redactor, note: d.noteOpenCodeUsage}
		in.WorkingTree = func(ctx context.Context) (dashboard.DiffResult, error) {
			files, err := c.VCSDiff(ctx, opencode.VCSModeGit, -1)
			if err != nil {
				return dashboard.DiffResult{}, notListed(err)
			}
			return diffResult(files), nil
		}
	}
	if a := d.auditSource(); a != nil {
		entries := a.Entries() // newest first, a copy
		if n := len(entries); n > 0 {
			in.OldestSeq, in.OldestTime = entries[n-1].Seq, entries[n-1].Time
		}
		for _, e := range entries {
			if e.Attr("session_id") == qualified {
				in.Audit = append(in.Audit, e)
			}
		}
	}
	if d.runs != nil && harness == "opencode" {
		snap := d.runs.DashboardSnapshot()
		for _, e := range snap.Executions {
			if e.SessionID != qualified {
				continue
			}
			x := dashboard.Execution{ID: e.ID, State: e.State, Started: e.Started, Updated: e.Updated, Ended: e.Ended,
				Liveness: dashLiveness(e.Liveness), Permission: dashPermission(e), UnavailableSince: copyTimePtr(e.UnavailableSince)}
			in.Executions = append(in.Executions, dashboard.ExecutionPos{Index: snap.Index[e.ID], Execution: x})
		}
	}
	return dashboard.BuildTimeline(ctx, in, page)
}

// openCodeNative reads one HistoryPage window and converts it, oldest first, into capped message items.
type openCodeNative struct {
	c   *opencode.Client
	id  string
	red *dashboard.Redactor // the dashboard's redactor, applied before every cut (nil: the default list)
	// note receives the messages of every window read and whether it reached the oldest message (ADR-023 A2 S5 usage); nil: not recorded.
	note func(id string, msgs []opencode.Message, complete bool)
}

func (o openCodeNative) Window(ctx context.Context, limit int, before string) (dashboard.NativeWindow, error) {
	msgs, next, err := o.c.HistoryPage(ctx, o.id, limit, before)
	if errors.Is(err, opencode.ErrResponseTooLarge) {
		return dashboard.NativeWindow{}, dashboard.ErrWindowTooLarge
	}
	if err != nil {
		return dashboard.NativeWindow{}, err
	}
	if o.note != nil && before == "" {
		// only the newest window is summed: an older page would be added to a different set of messages
		o.note(o.id, msgs, next == "")
	}
	conv, err := convertWindow(ctx, msgs, func(m opencode.Message) dashboard.NativeMessage { return convertMessage(o.red, m) })
	if err != nil {
		return dashboard.NativeWindow{}, err
	}
	return dashboard.NativeWindow{Next: next, Messages: conv}, nil
}

// convertWindow converts a window message by message and stops at once when the request context ends (#804 P3-1: a
// hostile window of escape-heavy messages used to be converted in full whatever the caller did).
func convertWindow(ctx context.Context, msgs []opencode.Message, conv func(opencode.Message) dashboard.NativeMessage) ([]dashboard.NativeMessage, error) {
	out := make([]dashboard.NativeMessage, 0, len(msgs))
	for _, m := range msgs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c := conv(m)
		if m.Info.Role == "user" && c.Item.DiffState == string(opencode.DiffChanges) && BranchChangeIn(msgs, m.Info.ID) { // TRUTH-1 item 2 (#3176)
			c.Item.DiffBranch = true
		}
		out = append(out, c)
	}
	return out, nil
}

// convertMessage turns one native message into an atomic item. Part fields are read defensively and every one is
// optional (the tool state's `title`, `output` and `time` do not exist on every status: ADR-031 section 4 step 0); a tool
// OUTPUT is never carried (an output is the per-item expand of slice S4: the part only says it has one), and only text parts
// carry text.
func convertMessage(red *dashboard.Redactor, m opencode.Message) dashboard.NativeMessage {
	var lines []dashboard.PartLine
	for _, raw := range m.Parts {
		var p struct {
			ID    string `json:"id"`
			Type  string `json:"type"`
			Text  string `json:"text"`
			Tool  string `json:"tool"`
			State struct {
				Status string          `json:"status"`
				Title  string          `json:"title"`
				Output json.RawMessage `json:"output"`
			} `json:"state"`
		}
		if json.Unmarshal(raw, &p) != nil {
			continue
		}
		line := dashboard.PartLine{ID: p.ID, Type: p.Type}
		switch p.Type {
		case "text":
			line.Text = p.Text
		case "tool":
			line.Tool, line.Status, line.Title = p.Tool, p.State.Status, p.State.Title
			line.HasOutput = outputText(p.State.Output) != "" // the output itself is NOT carried: it is behind the expand route
		}
		lines = append(lines, line)
	}
	diffState, diffs := "", []dashboard.DiffLine(nil)
	if m.Info.Role == "user" {
		diffState = string(m.Info.DiffState())
		diffs = summaryDiffs(m.Info.Summary)
	}
	return dashboard.NativeMessage{ID: m.Info.ID, Created: time.UnixMilli(m.Info.Time.Created),
		Item: dashboard.NewMessageItem(red, m.Info.Role, lines, diffState, diffs)}
}

// summaryDiffs reads the file list of info.summary.diffs (no extra native read; the patch stays behind the existing diff view).
func summaryDiffs(raw json.RawMessage) []dashboard.DiffLine {
	var s struct {
		Diffs []struct {
			File      string  `json:"file"`
			Additions float64 `json:"additions"`
			Deletions float64 `json:"deletions"`
		} `json:"diffs"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &s) != nil {
		return nil
	}
	out := make([]dashboard.DiffLine, 0, len(s.Diffs))
	for _, d := range s.Diffs {
		out = append(out, dashboard.DiffLine{File: d.File, Additions: int(d.Additions), Deletions: int(d.Deletions)})
	}
	return out
}

// claudeInput fills the Claude half of the timeline input from the history store (a read-only query) after the admission
// the caller already made. A history that cannot be read makes the native source unavailable for the page; an adapter that
// is not enabled leaves one explicit row saying so.
func (d *dashSource) claudeInput(id string, in *dashboard.TimelineInput, red *dashboard.Redactor) {
	if d.claudeH == nil {
		in.NativePending = claudeNotEnabled
		return
	}
	qualified := "claudecode:" + id
	res, err := d.claudeH.History(qualified)
	if err != nil {
		in.Native = unavailableNative{}
		return
	}
	recs := append([]claudecode.Record(nil), res.Records...)
	sort.Slice(recs, func(i, j int) bool { return recs[i].Seq < recs[j].Seq })
	var msgs []dashboard.NativeMessage
	starts := map[string]claudecode.Record{}
	ends := map[string]claudecode.Record{}
	var order []string
	for _, r := range recs {
		recID := "rec_" + strconv.FormatInt(r.Seq, 10)
		switch r.Kind {
		case claudecode.KindTurnStart:
			if _, dup := starts[r.ExecutionID]; !dup {
				starts[r.ExecutionID] = r
				order = append(order, r.ExecutionID)
			}
			msgs = append(msgs, dashboard.NativeMessage{ID: recID, Created: r.At,
				Item: dashboard.NewMessageItem(red, "user", []dashboard.PartLine{{ID: recID, Type: "text", Text: r.Prompt}}, "", nil)})
		case claudecode.KindAssistantBlock:
			if r.Block == nil {
				continue
			}
			line := dashboard.PartLine{ID: recID, Type: r.Block.Type}
			switch r.Block.Type {
			case "text":
				line.Text = r.Block.Text
			case "tool_use":
				// the tool input is not on the page; the expand route shows it (redacted and capped). The store keeps no tool output.
				line.Type, line.Tool, line.HasOutput = "tool", r.Block.Name, r.Block.Input != ""
			}
			msgs = append(msgs, dashboard.NativeMessage{ID: recID, Created: r.At, Item: dashboard.NewMessageItem(red, "assistant", []dashboard.PartLine{line}, "", nil)})
		case claudecode.KindTurnEnd:
			ends[r.ExecutionID] = r
		}
	}
	in.Native = &claudeNative{msgs: msgs}
	if res.Partial || res.Corrupt {
		in.NativeIncomplete = "history incomplete: the stored Claude history was cut short or could not be fully read"
	}
	for _, exec := range order {
		st := starts[exec]
		x := dashboard.Execution{ID: exec, SessionID: qualified, State: "unknown", Started: st.At, Updated: st.At}
		if e, ok := ends[exec]; ok {
			t := e.At
			x.State, x.Updated, x.Ended = e.State, e.At, &t
		}
		if d.claudeH.Owns(exec) { // the adapter's own live view of an execution it holds wins over the recorded one
			// the live record must name THIS session: a record of another session never replaces the recorded state (#804)
			if live, err := d.claudeH.Get(exec); err == nil && live.SessionID == qualified {
				x.State, x.Updated, x.Ended = live.State, live.Updated, copyTimePtr(live.Ended)
				// item 7, the liveness half: the report-only block the Claude runner holds for a live execution (ADR-021 section
				// 8, the ADR-017 analogue) and the first observation of a native-read failure window. There is no permission
				// half: the Claude runner has no permission relay (permission_relay false), so Permission stays nil.
				x.Liveness, x.UnavailableSince = dashLiveness(live.Liveness), copyTimePtr(live.UnavailableSince)
				if !live.Started.IsZero() {
					x.Started = live.Started
				}
			}
		}
		in.Executions = append(in.Executions, dashboard.ExecutionPos{Index: uint64(st.Seq), Execution: x})
	}
}

// claudeNative serves the Claude history as windows with the same contract as HistoryPage: oldest first inside a window,
// the cursor is the ID of the oldest message of the window, "" at the start.
type claudeNative struct{ msgs []dashboard.NativeMessage }

func (c *claudeNative) Window(_ context.Context, limit int, before string) (dashboard.NativeWindow, error) {
	end := len(c.msgs)
	if before != "" {
		end = 0
		for i, m := range c.msgs {
			if m.ID == before {
				end = i
				break
			}
		}
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	w := dashboard.NativeWindow{Messages: append([]dashboard.NativeMessage(nil), c.msgs[start:end]...)}
	if start > 0 {
		w.Next = c.msgs[start].ID
	}
	return w, nil
}

// unavailableNative makes the native source "unavailable" for the page (a history that could not be read).
type unavailableNative struct{}

func (unavailableNative) Window(context.Context, int, string) (dashboard.NativeWindow, error) {
	return dashboard.NativeWindow{}, errors.New("claude history unavailable")
}
