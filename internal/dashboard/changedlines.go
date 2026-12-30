package dashboard

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// CHANGED-LINES-1 (ADR-022 A5, task #2551, D190 way B): the changed lines of ONE file on an agent's Changes tab, at /projects/<project>/<workspace>/<agent>/changes/<n>. Only on the person's
// click: the tab itself carries no line of a change. <n> is the file's place in the tab's own list (the session model's files, as the tab shows them); a path never comes from the request.
// The lines are GitHub's patch of the pull request that a waiting request to merge would merge, at the commit the request names (the Bridge's reader checks the head before and after it
// reads the list). The page is no-store like every page; nothing is kept and nothing is logged. GitHub's patch is untrusted: it takes the transcript page's path (clean, redact over the
// whole patch so that a key across lines is found, cap each line), and the template escapes it. A line whose value looked like a secret says so.

// ChangedLinesSource is optional on the project pages' source: the Bridge's reader of one file's lines. A source without it offers no file to open.
type ChangedLinesSource interface {
	ChangedLines(ctx context.Context, q ChangedLinesQuery) ChangedLinesAnswer
}

// AgentLinesSource is optional on the project pages' source (CHANGED-LINES-2, way A): the Bridge's reader of one file's lines in the agent's own copy, inside its running container, for work
// that no waiting request to merge covers. Its answer's Head is the commit the lines are against (where the agent's work began). A source without it offers no such file to open.
type AgentLinesSource interface {
	AgentLines(ctx context.Context, q AgentLinesQuery) ChangedLinesAnswer
}

// AgentLinesQuery names the file of an agent's copy: the project, the workspace's id, the agent, its directory in the container (/work or /work/<agent>) and the path in its repository.
type AgentLinesQuery struct {
	Project, WorkspaceID, Agent, Directory, Path string
}

// ChangedLinesQuery names the file: the project, the workspace's id, the agent, the waiting request's id and the file's path in the repository (the page's own list's, never the request's).
type ChangedLinesQuery struct {
	Project, WorkspaceID, Agent, Request, Path string
}

// ChangedLinesAnswer is the reader's answer; Word is "" when Patch holds the lines, else one of the closed words below.
type ChangedLinesAnswer struct {
	Word, Head, Status   string
	Additions, Deletions int
	Patch                string
	Cut                  bool
	Size                 int
}

// The closed words of the reader (internal/publish lines.go), each with the one sentence the page says.
var changedLinesSentences = map[string]string{
	"lines_no_request":     "No request to merge waits for this agent, so there is no commit to show. Open the file in VS Code to see its lines.",
	"lines_moved":          "The branch moved after the request was made, so these would not be the lines Merge brings. Nothing is shown.",
	"lines_not_in_pull":    "The pull request does not change this file at the request's commit.",
	"lines_no_patch":       "GitHub gives no lines for this file: a binary file, or a change too large for GitHub to show. Open it on GitHub.",
	"lines_binary":         "A binary file changed; no byte of it is shown.",
	"lines_too_many_files": "The pull request changes more files than Cirak reads in one page; open it on GitHub.",
	"lines_credential":     "GitHub did not accept the publishing token, so the lines cannot be read.",
	"lines_unavailable":    "GitHub could not be read just now. Nothing is shown.",
	// CHANGED-LINES-2: the agent's own copy
	"lines_stopped":    "The workspace is stopped. Start it to see the lines; opening a file never starts it.",
	"lines_no_base":    "Cirak cannot find the commit this agent's work began from, so it shows no lines. Open the file in VS Code.",
	"lines_no_change":  "This file has no change against the commit the agent's work began from.",
	"lines_no_git":     "The workspace's image has no git, so the lines cannot be read there.",
	"copy_unavailable": "The agent's copy could not be read just now. Nothing is shown.",
}

// The bounds of the view (ADR-023 section 3).
const (
	changedLineRunes = 1000 // a longer line is cut
	changedLinesMax  = 5000 // lines of one file shown; the rest is said
)

// changedFileView is the open file: its path as the tab shows it, a sentence when no line is shown, the lines, and what was cut or hidden.
type changedFileView struct {
	Index    int
	Path     string
	Sentence string
	Commit   string
	Own      bool // the lines are of the agent's own copy as it is now (way A), not of a pull request
	Lines    []changedLine
	Notes    []string
	Differs  bool // the lines are of a commit other than the one Merge brings: the page says so (CONSOLE-FIT-10)
}

// changedLine is one row of the open file: the sign in a column of its own (empty for a line without one, which keeps the column), the text, and for the line "@@ ..." between two pieces no
// text at all: a gap, with the place in words for a screen reader only (CONSOLE-FIT-10).
type changedLine struct {
	Class, Mark, Text, Words string
	Gap                      bool
}

var hunkRe = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@ ?(.*)$`)

// hunkWords is the place of a piece in words: "Changes from line 12, in func main() {".
func hunkWords(l string) string {
	m := hunkRe.FindStringSubmatch(l)
	if m == nil {
		return "Another piece of the changes"
	}
	w := "Changes from line " + m[1]
	if m[2] != "" {
		w += ", in " + m[2]
	}
	return w
}

// changedRows turns the split patch into rows: the sign leaves the text, a context line loses its one leading space, an "@@" line becomes a gap.
func changedRows(lines []diffLine) []changedLine {
	out := make([]changedLine, 0, len(lines))
	for _, l := range lines {
		switch {
		case l.Class == "ln hunk" && strings.HasPrefix(l.Text, "@@"):
			out = append(out, changedLine{Class: "ln gap", Gap: true, Words: hunkWords(l.Text)})
		case l.Class == "ln add":
			out = append(out, changedLine{Class: l.Class, Mark: "+", Text: strings.TrimPrefix(l.Text, "+")})
		case l.Class == "ln del":
			out = append(out, changedLine{Class: l.Class, Mark: "−", Text: strings.TrimPrefix(l.Text, "-")})
		default:
			out = append(out, changedLine{Class: l.Class, Mark: " ", Text: strings.TrimPrefix(l.Text, " ")})
		}
	}
	return out
}

// changedLinesIndex reads the <n> of the route: a decimal place in the tab's list, no sign, no leading zero, below agentMaxChanges.
func changedLinesIndex(s string) (int, bool) {
	if s == "" || len(s) > 2 || (len(s) > 1 && s[0] == '0') || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n >= agentMaxChanges {
		return 0, false
	}
	return n, true
}

// openChangedFile builds the view of the file at place i of the tab's list.
func (d *dash) openChangedFile(ctx context.Context, v *agentPageView, wsID, agent, dir string, i int) *changedFileView {
	c := v.Work.Changes[i]
	f := &changedFileView{Index: i, Path: c.Path}
	src, ok := d.projects.(ChangedLinesSource)
	if !ok || v.Merge == nil { // agentAsk gives only a request that waits
		if own, ok := d.projects.(AgentLinesSource); ok && pageDir.MatchString(dir) { // CHANGED-LINES-2: no request covers the work, so the agent's own copy
			return d.openOwnFile(ctx, f, own, AgentLinesQuery{Project: v.Project, WorkspaceID: wsID, Agent: agent, Directory: dir, Path: c.rel})
		}
		f.Sentence = changedLinesSentences["lines_no_request"]
		return f
	}
	if c.rel == "" || strings.HasPrefix(c.rel, "/") { // a file outside the agent's repository is in no pull request
		f.Sentence = changedLinesSentences["lines_not_in_pull"]
		return f
	}
	ctx, cancel := context.WithTimeout(ctx, requestBound)
	defer cancel()
	a := src.ChangedLines(ctx, ChangedLinesQuery{Project: v.Project, WorkspaceID: wsID, Agent: agent, Request: v.Merge.Request, Path: c.rel})
	if h := capHex(a.Head); len(h) >= 7 {
		f.Commit = h[:7]
	}
	if f.Commit != "" {
		if f.Commit != v.Merge.Commit {
			f.Differs = true
		} else if a.Word == "" { // R-FIT10-D P3-3: only when lines are shown; an answer with none says nothing of lines
			v.Merge.Shown = "The lines of an open file are as pushed, the commit Merge brings." // said in "What Cirak checks", not on the page
		}
	}
	if a.Word != "" {
		f.Sentence = changedLinesSentences[a.Word]
		if f.Sentence == "" {
			f.Sentence = changedLinesSentences["lines_unavailable"]
		}
		return f
	}
	d.fillChangedLines(f, a)
	return f
}

// ownWords are the reader's words the page says as they are of a copy; any other is "could not be read just now".
var ownWords = map[string]bool{"lines_stopped": true, "lines_no_base": true, "lines_no_change": true, "lines_no_git": true, "lines_binary": true}

// openOwnFile reads the file of the agent's own copy (way A). A file outside the agent's repository has no lines there.
func (d *dash) openOwnFile(ctx context.Context, f *changedFileView, src AgentLinesSource, q AgentLinesQuery) *changedFileView {
	f.Own = true
	if q.Path == "" || strings.HasPrefix(q.Path, "/") {
		f.Sentence = changedLinesSentences["lines_no_change"]
		return f
	}
	ctx, cancel := context.WithTimeout(ctx, requestBound)
	defer cancel()
	a := src.AgentLines(ctx, q)
	if h := capHex(a.Head); len(h) >= 7 {
		f.Commit = h[:7]
	}
	if a.Word != "" {
		f.Sentence = changedLinesSentences[a.Word]
		if f.Sentence == "" || !ownWords[a.Word] { // a word of the GitHub reader, or one the page does not know, is not said of a copy
			f.Sentence = changedLinesSentences["copy_unavailable"]
		}
		return f
	}
	d.fillChangedLines(f, a)
	return f
}

// fillChangedLines is the one path GitHub's patch takes to the page: clean, redact the whole patch (a match keeps its line breaks, so every line it covers is marked), split, cap.
func (d *dash) fillChangedLines(f *changedFileView, a ChangedLinesAnswer) {
	clean := cleanTranscriptText(a.Patch)
	red, hidden := d.redactPatch(clean)
	lines := splitDiff(red)
	long := 0
	if len(lines) > changedLinesMax {
		f.Notes = append(f.Notes, "The other "+strconv.Itoa(len(lines)-changedLinesMax)+" lines of this file's changes are not shown.")
		lines = lines[:changedLinesMax]
	}
	for i := range lines {
		if utf8.RuneCountInString(lines[i].Text) > changedLineRunes {
			lines[i].Text, long = truncRunes(lines[i].Text, changedLineRunes), long+1
		}
	}
	f.Lines = changedRows(lines)
	if hidden > 0 {
		shows := " and shows as " + redactedText
		if !markerShown(f.Lines) { // R-FIT10-D P3-2: a value only in a hunk header stands in a gap nobody sees: the note does not point at a marker that is not on the page
			shows = ""
		}
		f.Notes = append(f.Notes, agentCount(hidden, "line holds", "lines hold")+" a value that looks like a secret; it is hidden"+shows+". Open the file in VS Code to see it.")
	}
	if long > 0 {
		f.Notes = append(f.Notes, agentCount(long, "line is", "lines are")+" longer than 1,000 characters and cut.")
	}
	switch {
	case a.Cut && a.Size > len(a.Patch):
		f.Notes = append(f.Notes, "The rest of this file's changes, "+kibText(a.Size-len(a.Patch))+", is not shown.")
	case a.Cut:
		f.Notes = append(f.Notes, "The rest of this file's changes is not shown.")
	}
}

// markerShown says whether a row of the page carries the redaction marker as text (a gap's words are read aloud only).
func markerShown(rows []changedLine) bool {
	for _, r := range rows {
		if !r.Gap && strings.Contains(r.Text, redactedText) {
			return true
		}
	}
	return false
}

// redactPatch replaces every match of the dashboard's rules and of the e-mail rule; a match that spans lines becomes one marker per line, each after the line's own diff sign, so that the
// lines stay the lines and every line that held a part of the value says so. It returns the text and how many lines were changed.
func (d *dash) redactPatch(s string) (string, int) {
	before := strings.Split(s, "\n")
	for _, re := range append(append([]*regexp.Regexp(nil), d.red.rules...), emailRule) {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			parts := strings.Split(m, "\n")
			for i := range parts {
				sign := ""
				if i > 0 && parts[i] != "" && strings.ContainsRune("+- ", rune(parts[i][0])) {
					sign = parts[i][:1]
				}
				parts[i] = sign + redactedText
			}
			return strings.Join(parts, "\n")
		})
	}
	after := strings.Split(s, "\n")
	n := 0
	for i := range after {
		if i >= len(before) || after[i] != before[i] {
			n++
		}
	}
	return s, n
}

func kibText(n int) string {
	if n < 1024 {
		return agentCount(n, "byte", "bytes")
	}
	return strconv.Itoa((n+1023)/1024) + " KiB"
}
