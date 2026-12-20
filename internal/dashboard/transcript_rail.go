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
	PartialNote  string // the rail's counts cover only the history that was read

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
	if m.Partial {
		r.PartialNote = "These counts cover only the history that was read; older history was not read."
	}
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
	badWrites := railClamp(f.UnreadableWrites)
	if badWrites > bad {
		badWrites = bad
	}
	badEdits := bad - badWrites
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
	countedEdits, countedWrites := edits-badEdits, writes-badWrites
	if countedEdits < 0 {
		countedEdits = 0
	}
	if countedWrites < 0 {
		countedWrites = 0
	}
	if countedEdits > 0 {
		parts = append(parts, plural(countedEdits, "edit", "edits"))
	}
	if countedWrites > 0 {
		parts = append(parts, plural(countedWrites, "write", "writes"))
	}
	if badEdits > 0 {
		parts = append(parts, plural(badEdits, "edit", "edits")+" not counted")
	}
	if badWrites > 0 {
		parts = append(parts, plural(badWrites, "write", "writes")+" not counted")
	}
	out.What = strings.Join(parts, ", ")
	return out
}

// railEvidence words the closed evidence of one run. A refused or wrong fact is never worded as expected; lists the CLI did not report are "not recorded", never zero.
func railEvidence(e *StartEvidenceModel) []trRailLine {
	var l []trRailLine
	add := func(s string) { l = append(l, trRailLine{Text: s}) }
	// one explicit line first: a refused init is never shown as clean evidence (review #1389). The failed checks are named by closed words.
	if e.OK {
		add("Every init check held")
	} else {
		add("Start evidence failed: " + failedChecks(e))
	}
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

// failedChecks names, by closed words, the init checks that did not hold. When the init was refused for a reason none of the recorded flags names, it says so.
func failedChecks(e *StartEvidenceModel) string {
	var n []string
	if !e.ModeOK {
		n = append(n, "permission mode")
	}
	if !e.LoginOK {
		n = append(n, "login")
	}
	if !e.CwdOK {
		n = append(n, "directory")
	}
	if !e.SessionOK {
		n = append(n, "session id")
	}
	if !e.VersionOK {
		n = append(n, "CLI version")
	}
	if !e.ToolsOK {
		n = append(n, "tool set")
	}
	if !e.ListsKnown || e.PluginsUnapproved > 0 || e.MCPUnapproved > 0 || e.MCPDenied > 0 {
		n = append(n, "extension set")
	}
	if len(n) == 0 {
		return "an init check did not hold"
	}
	return strings.Join(n, ", ") + " did not hold"
}
