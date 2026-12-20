package mcp

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// ADR-041 T4: the right rail's numbers, counted from the history store only. A tool call is reduced to its tool name and, for Edit and Write, to line COUNTS of its input:
// no string of an input, no command and no output ever enters the model.

// railCounter accumulates the rail while buildTranscriptModel walks the records in order.
type railCounter struct {
	tools        map[string]int
	sub          int
	unknown      int
	files        map[string]*dashboard.FileChange
	unattributed int
}

func newRailCounter() *railCounter {
	return &railCounter{tools: map[string]int{}, files: map[string]*dashboard.FileChange{}}
}

// add counts one tool_use record of a run the model knows.
func (c *railCounter) add(r claudecode.Record) {
	b := r.Block
	switch {
	case len(r.Thread) > 4 && r.Thread[:4] == "sub:":
		c.sub++
	case r.Thread != claudecode.ThreadMain:
		c.unknown++ // a record that states no thread: never counted as the main thread's
	default:
		c.tools[boundedTool(b.Name)]++
		if b.Name == "Edit" || b.Name == "Write" {
			c.change(b)
		}
	}
}

// boundedTool keeps a tool name to a sane length (the store already bounds it; this is the model's own line).
func boundedTool(n string) string {
	if len(n) > 64 {
		return n[:64]
	}
	return n
}

// change records one Edit or Write of the main thread by its path: counts of lines, from the input text, which is dropped right here.
func (c *railCounter) change(b *claudecode.Block) {
	var raw map[string]json.RawMessage
	var path string
	if json.Unmarshal([]byte(b.Input), &raw) != nil || json.Unmarshal(raw["file_path"], &path) != nil || path == "" {
		// an input cut at the store's bound, or of another shape: there is no path to count it under
		c.unattributed++
		return
	}
	str := func(key string) (string, bool) {
		var s string
		return s, json.Unmarshal(raw[key], &s) == nil && raw[key] != nil
	}
	f := c.files[path]
	if f == nil {
		f = &dashboard.FileChange{Path: path}
		c.files[path] = f
	}
	switch b.Name {
	case "Write":
		f.Writes++
		content, ok := str("content")
		if !ok {
			f.Unreadable++
			f.UnreadableWrites++
			return
		}
		f.Added += lineCount(content)
	default:
		f.Edits++
		old, ok1 := str("old_string")
		nw, ok2 := str("new_string")
		if !ok1 || !ok2 {
			f.Unreadable++
			return
		}
		f.Removed += lineCount(old)
		f.Added += lineCount(nw)
	}
}

// lineCount is the number of lines of s: none for "", else the newlines plus one for an unterminated last line.
func lineCount(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

// finish writes the rail into the model: tools most called first (then by name), changes by path with the cap.
func (c *railCounter) finish(m *dashboard.TranscriptModel) {
	for n, k := range c.tools {
		m.ToolCounts = append(m.ToolCounts, dashboard.ToolCount{Name: n, Count: k})
	}
	sort.Slice(m.ToolCounts, func(i, j int) bool {
		if m.ToolCounts[i].Count != m.ToolCounts[j].Count {
			return m.ToolCounts[i].Count > m.ToolCounts[j].Count
		}
		return m.ToolCounts[i].Name < m.ToolCounts[j].Name
	})
	m.SubagentCalls, m.UnknownThreadCalls, m.UnattributedEdits = c.sub, c.unknown, c.unattributed
	for _, f := range c.files {
		m.Changes = append(m.Changes, *f)
	}
	sort.Slice(m.Changes, func(i, j int) bool { return m.Changes[i].Path < m.Changes[j].Path })
	if len(m.Changes) > dashboard.MaxChangedFiles {
		m.ChangesMore = len(m.Changes) - dashboard.MaxChangedFiles
		m.Changes = m.Changes[:dashboard.MaxChangedFiles]
	}
}

// evidenceModel is the start evidence of a turn_end record as the page model carries it (nil: none recorded).
func evidenceModel(e *claudecode.StartEvidence) *dashboard.StartEvidenceModel {
	if e == nil {
		return nil
	}
	return &dashboard.StartEvidenceModel{Mode: e.Mode, ModeOK: e.ModeOK, Login: e.Login, LoginOK: e.LoginOK, Tools: e.Tools, ToolsOK: e.ToolsOK, ListsKnown: e.ListsKnown,
		CwdOK: e.CwdOK, SessionOK: e.SessionOK, VersionOK: e.VersionOK, ExtensionsChecked: e.ExtensionsChecked, Plugins: e.Plugins, PluginsUnapproved: e.PluginsUnapproved, MCP: e.MCP, MCPUnapproved: e.MCPUnapproved, MCPDenied: e.MCPDenied, OK: e.OK}
}
