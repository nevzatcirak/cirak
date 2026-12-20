package dashboard

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// ADR-041 T7 (D86 item 1, Q1b = yes): a terminal-run session shows the D70 ReadTail tail in the transcript page, labelled as the terminal tail. The model carries
// ReadTail's records as they are (role, kind, tool name, text); the page cleans, redacts and caps every text again, shows a tool use by name only and a tool result
// without its text, and never links anything out of the tail.

func tailEntry(role, kind, tool, text string) TailEntry {
	return TailEntry{Role: role, Kind: kind, Tool: tool, Text: text, At: v2Now.Add(-time.Hour)}
}

func tailModel(entries ...TailEntry) TranscriptModel {
	return TranscriptModel{State: TranscriptTerminalTail, Tail: entries}
}

func tailSection(t *testing.T, m TranscriptModel) string {
	t.Helper()
	code, body, _ := trGet(t, newTrSource(m), trPage)
	if code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	return between(t, body, `<section class="transcript cards"`, `</section>`)
}

func TestT7TerminalTailIsLabelledAndShowsTheConversationText(t *testing.T) {
	sec := tailSection(t, tailModel(
		tailEntry("user", "text", "", "please fix the bug"),
		tailEntry("assistant", "text", "", "Looking at it."),
		tailEntry("assistant", "tool_use", "Bash", ""),
		tailEntry("tool", "tool_result", "", "OUTPUT-OF-A-TOOL"),
		tailEntry("assistant", "text", "", "Done."),
	))
	for _, want := range []string{"Terminal tail", "run in a terminal", "not the full transcript", "please fix the bug", "Looking at it.", "Done."} {
		if !strings.Contains(sec, want) {
			t.Errorf("the tail page lacks %q:\n%s", want, sec)
		}
	}
	if strings.Contains(sec, "Not readable") || strings.Contains(sec, "tr-filter") || strings.Contains(sec, "tr-search") {
		t.Errorf("the tail page shows the not-readable card or the run filters:\n%s", sec)
	}
	// the order of the tail is the order of the page
	if strings.Index(sec, "please fix the bug") > strings.Index(sec, "Looking at it.") || strings.Index(sec, "Looking at it.") > strings.Index(sec, "Done.") {
		t.Errorf("the entries are out of order")
	}
}

// A tool use is its name only, a tool result is a row without its text (invariant 8: no tool input or output in the page).
func TestT7TheTailShowsToolsByNameOnlyAndNoToolResultText(t *testing.T) {
	sec := tailSection(t, tailModel(
		tailEntry("assistant", "tool_use", "Bash", "THE-COMMAND-TEXT"),
		tailEntry("tool", "tool_result", "", "OUTPUT-OF-A-TOOL"),
		tailEntry("assistant", "tool_use", "AskUserQuestion", "Which database should I use?"),
	))
	if !strings.Contains(sec, "Bash") || !strings.Contains(sec, "AskUserQuestion") {
		t.Errorf("a tool name is missing:\n%s", sec)
	}
	for _, bad := range []string{"THE-COMMAND-TEXT", "OUTPUT-OF-A-TOOL", "Which database"} {
		if strings.Contains(sec, bad) {
			t.Errorf("the tail page carries %q (a tool input, output or question)", bad)
		}
	}
	if !strings.Contains(sec, "tool result") {
		t.Errorf("a tool result is not marked:\n%s", sec)
	}
}

// Every text takes the page's one path: clean, redact (the dashboard's rules and the e-mail rule), cap; the template escapes it last.
func TestT7TailTextIsCleanedRedactedEscapedAndCapped(t *testing.T) {
	hostile := `<script>alert(1)</script> "><img src=x onerror=alert(2)> javascript:alert(3) ` + "\u202e\x00" + ` ` + plantedAnt + ` ` + plantedGhp + ` mail me at someone.private@example.org`
	sec := tailSection(t, tailModel(
		tailEntry("user", "text", "", hostile),
		tailEntry("assistant", "text", "", strings.Repeat("é", trMaxProse*2)),
	))
	for _, bad := range []string{"<script>", "<img", "onerror=alert(2)>", plantedAnt, plantedGhp, "someone.private@example.org", "\u202e", "\x00"} {
		if strings.Contains(sec, bad) {
			t.Errorf("the tail page carries %q", bad)
		}
	}
	if !strings.Contains(sec, "[redacted]") {
		t.Errorf("no redaction marker:\n%s", sec)
	}
	if n := strings.Count(sec, "é"); n > trMaxProse+8 {
		t.Errorf("a text is not capped: %d runes", n)
	}
	// no link comes from the tail's text; the page's own links are back and timeline
	if n := strings.Count(strings.ToLower(sec), "<a "); n > 3 {
		t.Errorf("%d links in the tail page", n)
	}
}

func TestT7TailTruncationAndSizeAreSaid(t *testing.T) {
	m := tailModel(tailEntry("user", "text", "", "x"))
	m.TailTruncated = true
	if sec := tailSection(t, m); !strings.Contains(sec, "older entries") {
		t.Errorf("a truncated tail does not say so:\n%s", sec)
	}
	m.TailTruncated = false
	if sec := tailSection(t, m); strings.Contains(sec, "older entries") {
		t.Errorf("a complete tail says it is truncated:\n%s", sec)
	}
	// a hostile source cannot make the page unbounded: the entries and the bytes are capped
	many := make([]TailEntry, 0, 2000)
	for i := 0; i < 2000; i++ {
		many = append(many, tailEntry("user", "text", "", strings.Repeat("w", 4000)))
	}
	code, body, _ := trGet(t, newTrSource(tailModel(many...)), trPage)
	if code != http.StatusOK || len(body) > 1<<20 {
		t.Errorf("code %d, %d bytes", code, len(body))
	}
}

// An empty tail is said in words, not an empty page; a role or kind outside the closed sets is dropped, never drawn.
func TestT7EmptyTailAndUnknownEntriesAreHandled(t *testing.T) {
	if sec := tailSection(t, tailModel()); !strings.Contains(sec, "no recent") {
		t.Errorf("an empty tail does not say so:\n%s", sec)
	}
	sec := tailSection(t, tailModel(
		tailEntry("user", "text", "", "kept"),
		tailEntry("root", "text", "", "DROPPED-ROLE"),
		tailEntry("user", "thinking", "", "DROPPED-KIND"),
	))
	if !strings.Contains(sec, "kept") || strings.Contains(sec, "DROPPED") {
		t.Errorf("unknown role/kind handling:\n%s", sec)
	}
}

// A model that is not a tail never shows the tail section, and a tail model that also carries runs shows the tail only when its state says so.
func TestT7OnlyTheTerminalTailStateShowsTheTail(t *testing.T) {
	m := TranscriptModel{State: TranscriptNotReadable, Reason: ReasonTerminalRun, Tail: []TailEntry{tailEntry("user", "text", "", "SHOULD-NOT-SHOW")}}
	if sec := tailSection(t, m); strings.Contains(sec, "SHOULD-NOT-SHOW") || !strings.Contains(sec, "Not readable") {
		t.Errorf("a not-readable model showed a tail:\n%s", sec)
	}
	m = TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{trRunOf(1, prose("alpha"))}, Tail: []TailEntry{tailEntry("user", "text", "", "SHOULD-NOT-SHOW")}}
	sec := tailSection(t, m)
	if strings.Contains(sec, "SHOULD-NOT-SHOW") || strings.Contains(sec, "Terminal tail") {
		t.Errorf("a Cirak-run model showed the tail:\n%s", sec)
	}
}

// The page never shows more than the D70 tail: at most MaxTailRecords entries, the NEWEST ones, whatever a source hands over.
func TestT7ThePageShowsAtMostTheD70RecordCapNewestFirst(t *testing.T) {
	var many []TailEntry
	for i := 0; i < 1000; i++ {
		many = append(many, tailEntry("user", "text", "", fmt.Sprintf("entry-%04d", i)))
	}
	sec := tailSection(t, tailModel(many...))
	if n := strings.Count(sec, "entry-"); n != 400 {
		t.Errorf("%d entries shown, want the 400 of the D70 cap", n)
	}
	if !strings.Contains(sec, "entry-0999") || strings.Contains(sec, "entry-0599") || !strings.Contains(sec, "entry-0600") {
		t.Errorf("not the newest 400")
	}
}

// Review #1383 P3-1: a tool name comes from a transcript file, so it takes the page's one path too (redacted, escaped, capped).
func TestT7ToolNameIsRedactedEscapedAndCapped(t *testing.T) {
	sec := tailSection(t, tailModel(
		tailEntry("assistant", "tool_use", "Tool-"+plantedGhp, ""),
		tailEntry("assistant", "tool_use", "<script>alert(1)</script>", ""),
		tailEntry("assistant", "tool_use", strings.Repeat("N", 500), ""),
	))
	for _, bad := range []string{plantedGhp, "<script>"} {
		if strings.Contains(sec, bad) {
			t.Errorf("the tail page carries %q in a tool name", bad)
		}
	}
	if strings.Contains(sec, strings.Repeat("N", trMaxToolName+1)) {
		t.Errorf("a tool name is not capped")
	}
}

// Review #1383 P2-1: the closed reason of a session that has records but no run is its own sentence, never "run in a terminal".
func TestT7PartialHistoryReasonIsNotTheTerminalRunSentence(t *testing.T) {
	sec := tailSection(t, TranscriptModel{State: TranscriptNotReadable, Reason: ReasonPartialHistory})
	if !strings.Contains(sec, "Not readable") || strings.Contains(sec, "run in a terminal") || !strings.Contains(sec, "no run") {
		t.Errorf("partial history page:\n%s", sec)
	}
}

// The merge of T4 (the rail) and T7 (the tail): the tail page returns before the rail is built, so even a model that carries rail data shows no rail on it,
// and the tail page does not say "Session at a glance" (task #1415, review #1405 N1).
func TestT7TheTailPageHasNoRail(t *testing.T) {
	m := tailModel(tailEntry("user", "text", "", "hello from the terminal"))
	m.ToolCounts = []ToolCount{{Name: "Read", Count: 5}}
	m.SubagentCalls = 3
	m.Changes = []FileChange{{Path: "internal/x.go", Edits: 1, Added: 2, Removed: 1}}
	code, body, _ := trGet(t, newTrSource(m), trPage)
	if code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	if !strings.Contains(body, "hello from the terminal") {
		t.Fatalf("the tail is not on the page")
	}
	for _, bad := range []string{`class="tr-rail"`, "Session at a glance", "Read ×5", "internal/x.go"} {
		if strings.Contains(body, bad) {
			t.Errorf("the tail page shows rail content %q", bad)
		}
	}
}

// The merge of T5 (follow live) and T7 (the tail): the tail page is a snapshot of the D70 tail, so it carries none of the follow hooks and does not load the follow script
// (task #1432). The rail's own test is TestT7TheTailPageHasNoRail.
func TestT7TheTailPageDoesNotFollowLive(t *testing.T) {
	code, body, _ := trGet(t, newTrSource(tailModel(tailEntry("user", "text", "", "hello from the terminal"))), trPage)
	if code != http.StatusOK || !strings.Contains(body, "hello from the terminal") {
		t.Fatalf("the tail page: %d", code)
	}
	for _, bad := range []string{`id="tr-live"`, `id="tr-live-say"`, `id="tr-live-runs"`, `id="tr-live-items"`, "data-tail=", "data-after=", `src="/` + scriptTranscript + `"`, "Following live"} {
		if strings.Contains(body, bad) {
			t.Errorf("the tail page carries a follow-live hook %q", bad)
		}
	}
}
