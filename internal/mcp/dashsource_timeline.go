package mcp

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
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

const claudeHistoryPending = "history pending (ADR-021): the Claude Code history store has no read-only query yet"

// SessionTimeline reads one page of the session's timeline. An unlisted session is dashboard.ErrNotFound before any
// native call (the same admission as SessionDetail); a claudecode: session never reaches the OpenCode client and shows
// its audit items, its executions-free row and an explicit "history pending" row.
func (d *dashSource) SessionTimeline(ctx context.Context, harness, id string, page dashboard.TimelinePage) (dashboard.Timeline, error) {
	qualified := harness + ":" + id
	in := dashboard.TimelineInput{Generation: d.gen}
	switch harness {
	case "claudecode":
		if !d.claude[id] {
			return dashboard.Timeline{}, dashboard.ErrNotFound
		}
		in.NativePending = claudeHistoryPending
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
		in.Native = openCodeNative{c: c, id: id}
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
	c  *opencode.Client
	id string
}

func (o openCodeNative) Window(ctx context.Context, limit int, before string) (dashboard.NativeWindow, error) {
	msgs, next, err := o.c.HistoryPage(ctx, o.id, limit, before)
	if errors.Is(err, opencode.ErrResponseTooLarge) {
		return dashboard.NativeWindow{}, dashboard.ErrWindowTooLarge
	}
	if err != nil {
		return dashboard.NativeWindow{}, err
	}
	w := dashboard.NativeWindow{Next: next, Messages: make([]dashboard.NativeMessage, 0, len(msgs))}
	for _, m := range msgs {
		w.Messages = append(w.Messages, convertMessage(m))
	}
	return w, nil
}

// convertMessage turns one native message into an atomic item. Part fields are read defensively and every one is
// optional (the tool state's `title`, `output` and `time` do not exist on every status: ADR-031 section 4 step 0); a tool
// OUTPUT is never carried (an output is the per-item expand of slice S4), and only text parts carry text.
func convertMessage(m opencode.Message) dashboard.NativeMessage {
	var lines []dashboard.PartLine
	for _, raw := range m.Parts {
		var p struct {
			ID    string `json:"id"`
			Type  string `json:"type"`
			Text  string `json:"text"`
			Tool  string `json:"tool"`
			State struct {
				Status string `json:"status"`
				Title  string `json:"title"`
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
		}
		lines = append(lines, line)
	}
	diffState, diffs := "", []dashboard.DiffLine(nil)
	if m.Info.Role == "user" {
		diffState = string(m.Info.DiffState())
		diffs = summaryDiffs(m.Info.Summary)
	}
	return dashboard.NativeMessage{ID: m.Info.ID, Created: time.UnixMilli(m.Info.Time.Created),
		Item: dashboard.NewMessageItem(m.Info.Role, lines, diffState, diffs)}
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
