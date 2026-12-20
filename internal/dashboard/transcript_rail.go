package dashboard

import (
	"strconv"
	"strings"
)

// ADR-041 T4 (section 2.5): the right rail of the transcript page. It shows the session at a glance: tokens (T0 observed none, so the line says so), the tool counts of the
// main thread, the changes of the session as counts and paths, and the start evidence of one run as closed words and counts. Every string goes the one path of the page
// (cleaned, redacted, capped, escaped); no number is printed unclamped; nothing here is a style, a script, a picture or a route.

const (
	maxRailFiles = 50      // changed files shown
	maxRailTools = 12      // tool counts shown
	railCountMax = 1000000 // a count printed on the rail is clamped to this
	railBarCells = 10      // the text bar of a change
)

type trRailTool struct{ Name, Count string }

type trRailFile struct {
	Path, Add, Rem, What, Bar string
}

type trRailLine struct{ Text string }

type trRail struct {
	Tools        []trRailTool
	MoreTools    string
	Subagent     string
	Unknown      string
	Files        []trRailFile
	MoreFiles    string
	Unattributed string
	NoChanges    bool

	EvRun   int
	EvNone  bool
	EvLines []trRailLine
}

func railClamp(n int) int {
	switch {
	case n < 0:
		return 0
	case n > railCountMax:
		return railCountMax
	}
	return n
}

// railMode and railLogin close the two evidence words on the page's side too: a word outside the set is "other", whatever the source carried.
func railMode(s string) string {
	switch s {
	case "default", "acceptEdits", "bypassPermissions", "plan", "dontAsk":
		return s
	}
	return "other"
}

func railLogin(s string) string {
	if s == "none" {
		return "none"
	}
	return "other"
}

func expected(ok bool) string {
	if ok {
		return "as expected"
	}
	return "not as expected"
}

// transcriptRail builds the rail from the model. evRun is the 1-based number of the run whose start evidence is shown and ev its evidence (nil: none recorded).
func (d *dash) transcriptRail(m TranscriptModel, evRun int, ev *StartEvidenceModel) *trRail {
	r := &trRail{EvRun: evRun}
	for i, t := range m.ToolCounts {
		if i == maxRailTools {
			r.MoreTools = plural(len(m.ToolCounts)-maxRailTools, "more tool", "more tools") + " not shown"
			break
		}
		name, _ := d.transcriptText(t.Name, trMaxToolName)
		r.Tools = append(r.Tools, trRailTool{Name: name, Count: strconv.Itoa(railClamp(t.Count))})
	}
	if n := railClamp(m.SubagentCalls); n > 0 {
		r.Subagent = plural(n, "tool call", "tool calls") + " in subagent threads, not counted above"
	}
	if n := railClamp(m.UnknownThreadCalls); n > 0 {
		r.Unknown = plural(n, "tool call", "tool calls") + " of an unknown thread (recorded before the thread was kept), not counted above"
	}
	files := m.Changes
	left := railClamp(m.ChangesMore)
	if len(files) > maxRailFiles {
		left += len(files) - maxRailFiles
		files = files[:maxRailFiles]
	}
	for _, f := range files {
		r.Files = append(r.Files, d.railFile(f))
	}
	if left > 0 {
		r.MoreFiles = plural(left, "more file", "more files") + " not shown"
	}
	if n := railClamp(m.UnattributedEdits); n > 0 {
		r.Unattributed = plural(n, "edit call", "edit calls") + " could not be counted (their input was cut or unreadable)"
	}
	r.NoChanges = len(r.Files) == 0 && r.Unattributed == "" && left == 0
	if ev == nil {
		r.EvNone = true
		return r
	}
	r.EvLines = railEvidence(ev)
	return r
}

func (d *dash) railFile(f FileChange) trRailFile {
	path, _ := d.transcriptText(f.Path, trMaxPath)
	add, rem := railClamp(f.Added), railClamp(f.Removed)
	edits, writes, bad := railClamp(f.Edits), railClamp(f.Writes), railClamp(f.Unreadable)
	out := trRailFile{Path: path}
	if add > 0 {
		out.Add = strconv.Itoa(add)
	}
	if rem > 0 {
		out.Rem = strconv.Itoa(rem)
	}
	if add+rem > 0 {
		plus := (add*railBarCells + (add+rem)/2) / (add + rem)
		if plus == 0 && add > 0 {
			plus = 1
		}
		if plus == railBarCells && rem > 0 {
			plus = railBarCells - 1
		}
		out.Bar = strings.Repeat("+", plus) + strings.Repeat("−", railBarCells-plus)
	}
	var parts []string
	counted := edits - bad
	if counted < 0 {
		counted = 0
	}
	if counted > 0 {
		parts = append(parts, plural(counted, "edit", "edits"))
	}
	if writes > 0 {
		parts = append(parts, plural(writes, "write", "writes"))
	}
	if bad > 0 {
		parts = append(parts, plural(bad, "edit", "edits")+" not counted")
	}
	out.What = strings.Join(parts, ", ")
	return out
}

// railEvidence words the closed evidence of one run. A refused or wrong fact is never worded as expected; lists the CLI did not report are "not recorded", never zero.
func railEvidence(e *StartEvidenceModel) []trRailLine {
	var l []trRailLine
	add := func(s string) { l = append(l, trRailLine{Text: s}) }
	add("Permission mode: " + railMode(e.Mode) + " (" + expected(e.ModeOK) + ")")
	add("Login: " + railLogin(e.Login) + " (" + expected(e.LoginOK) + ")")
	if !e.ListsKnown {
		add("Plugins and MCP servers: not recorded")
	} else {
		if !e.ExtensionsChecked {
			add("The approved set not in use (account extensions off): every plugin and MCP server counts as outside it")
		}
		add("Plugins: " + strconv.Itoa(railClamp(e.Plugins)) + " seen, " + strconv.Itoa(railClamp(e.PluginsUnapproved)) + " outside the approved set")
		add("MCP servers: " + strconv.Itoa(railClamp(e.MCP)) + " seen, " + strconv.Itoa(railClamp(e.MCPUnapproved)) + " outside the approved set, " + strconv.Itoa(railClamp(e.MCPDenied)) + " denied")
	}
	add("Tools: " + strconv.Itoa(railClamp(e.Tools)) + " seen (" + expected(e.ToolsOK) + ")")
	return l
}
