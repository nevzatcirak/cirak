package dashboard

import (
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// desk item (1) of #1021: the code-server deep link for a Claude session appears in the header chips, like OpenCode,
// when console.code_url is configured (the same allowlist and escaping as the session page).
func TestClaudeDetailShowsTheCodeLinkInTheHeaderChips(t *testing.T) {
	claude := Session{Harness: "claudecode", ID: "claudecode-4e59c1bd", Title: "Docs", Root: "/srv/demo/work/site/docs", State: "idle", LastActivity: v2Now.Add(-time.Hour)}
	det := SessionDetail{Session: claude}
	src := &fakeSource{rows: []Session{claude}, details: map[string]SessionDetail{"claudecode/claudecode-4e59c1bd": det}}
	link := func(roots []string, root string) (string, bool) {
		if root == "/srv/demo/work/site/docs" {
			return "https://code.example.test/?folder=/srv/demo/work/site/docs", true
		}
		return "", false
	}
	h := NewHandlerOptions(src, nil, Options{Now: func() time.Time { return v2Now }, CodeLink: link})
	code, body, _ := v2Get(t, h, "/session/claudecode/claudecode-4e59c1bd")
	if code != http.StatusOK {
		t.Fatalf("GET = %d", code)
	}
	head := between(t, body, `<p class="head-chips">`, `</p>`)
	if !strings.Contains(head, `href="https://code.example.test/?folder=/srv/demo/work/site/docs"`) || !strings.Contains(head, "Open in VS Code") {
		t.Errorf("the code link is not in the header chips:\n%s", head)
	}
	// without the deep link configured, the page shows no code link at all
	code, body, _ = v2Get(t, v2Handler(src), "/session/claudecode/claudecode-4e59c1bd")
	if code != http.StatusOK || strings.Contains(body, "Open in VS Code") {
		t.Errorf("an unconfigured deep link still shows a code link")
	}
}

// desk item (2) of #1021: the Claude detail page lists a compact, redacted transcript from the history record, even when
// this Bridge process ran nothing; a planted secret and hostile markup never reach the transcript.
func TestClaudeDetailListsARedactedTranscript(t *testing.T) {
	claude := Session{Harness: "claudecode", ID: "claudecode-4e59c1bd", Title: "Docs", Root: "/srv/demo/work/site/docs", State: "idle", LastActivity: v2Now.Add(-time.Hour)}
	det := SessionDetail{Session: claude}
	src := &fakeSource{rows: []Session{claude}, details: map[string]SessionDetail{"claudecode/claudecode-4e59c1bd": det},
		transcripts: map[string][]TranscriptLine{"claudecode/claudecode-4e59c1bd": {
			{Role: "user", Text: "fix " + plantedGhp, At: v2Now.Add(-2 * time.Hour)},
			{Role: "assistant", Text: "done <b>bold</b>", At: v2Now.Add(-2*time.Hour + time.Minute)},
		}}}
	code, body, _ := v2Get(t, v2Handler(src), "/session/claudecode/claudecode-4e59c1bd")
	if code != http.StatusOK {
		t.Fatalf("GET = %d", code)
	}
	if !strings.Contains(body, `<h2 id="h-transcript">Transcript</h2>`) {
		t.Fatalf("the transcript section is missing:\n%s", body)
	}
	if strings.Contains(body, plantedGhp) {
		t.Errorf("a planted secret reached the transcript:\n%s", body)
	}
	if strings.Contains(body, "<b>bold</b>") {
		t.Errorf("hostile markup was not escaped in the transcript")
	}
	for _, want := range []string{"fix", "done", "user", "assistant"} {
		if !strings.Contains(body, want) {
			t.Errorf("the transcript lacks %q", want)
		}
	}
}

// The "unknown" state of a Claude session is explained in one line. Without a held guard the page says "state unknown"
// (an unknown state also happens without a guard: an unreadable history, no recorded run); only when the guard is
// actually held does it name the unreaped execution (A's nit 4).
func TestClaudeDetailExplainsUnknownState(t *testing.T) {
	claude := Session{Harness: "claudecode", ID: "claudecode-4e59c1bd", Title: "Docs", Root: "/srv/demo/work/site/docs", State: "unknown", LastActivity: v2Now.Add(-time.Hour)}
	src := &fakeSource{rows: []Session{claude}, details: map[string]SessionDetail{"claudecode/claudecode-4e59c1bd": {Session: claude}}}
	_, body, _ := v2Get(t, v2Handler(src), "/session/claudecode/claudecode-4e59c1bd")
	if !strings.Contains(body, "state unknown") {
		t.Errorf("an unguarded unknown state is not explained")
	}
	if strings.Contains(body, "an unreaped execution holds the guard") {
		t.Errorf("the guard text is shown for an unknown state with no held guard")
	}
}

// The dashboard source never imports os/exec: the Bridge runs no subprocess on a dashboard request (ADR-023 §1.3 / F1).
// This is a real import scan (go/parser), not a grep, so a stray os/exec import in any non-test file of internal/dashboard
// fails the pin (A's nit 5).
func TestDashboardSourceImportsNoProcessAPI(t *testing.T) {
	ents, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, imp := range f.Imports {
			if p := strings.Trim(imp.Path.Value, `"`); p == "os/exec" {
				t.Errorf("%s imports os/exec", name)
			}
		}
	}
}

// Each transcript line is cut to maxTranscriptRunes on a rune boundary with a truncation marker (B's finding 4): a
// 1000-rune line renders at most maxTranscriptRunes runes plus the marker, never the full line.
func TestTranscriptRowsCapEachLineToMaxRunes(t *testing.T) {
	long := strings.Repeat("é", 1000) // multi-byte runes: a byte cut would split a rune
	out := transcriptRows([]TranscriptLine{{Role: "user", Text: long, At: t0}}, nil)
	if len(out) != 1 {
		t.Fatalf("rendered %d lines, want 1", len(out))
	}
	if utf8.RuneCountInString(out[0].Text) > maxTranscriptRunes+1 {
		t.Errorf("line rendered %d runes, want at most %d + marker", utf8.RuneCountInString(out[0].Text), maxTranscriptRunes)
	}
	if !strings.HasSuffix(out[0].Text, "…") {
		t.Errorf("a cut line lacks the truncation marker: %q", out[0].Text)
	}
	if strings.Contains(out[0].Text, strings.Repeat("é", maxTranscriptRunes+1)) {
		t.Errorf("the full line was not cut: %d runes rendered", utf8.RuneCountInString(out[0].Text))
	}
}
func TestClaudeDetailNamesTheUnreapedExecutionOnlyWhenTheGuardIsHeld(t *testing.T) {
	claude := Session{Harness: "claudecode", ID: "claudecode-4e59c1bd", Title: "Docs", Root: "/srv/demo/work/site/docs", State: "unknown",
		Guard: Guard{Held: true, State: "running"}, LastActivity: v2Now.Add(-time.Hour)}
	src := &fakeSource{rows: []Session{claude}, details: map[string]SessionDetail{"claudecode/claudecode-4e59c1bd": {Session: claude}}}
	_, body, _ := v2Get(t, v2Handler(src), "/session/claudecode/claudecode-4e59c1bd")
	if !strings.Contains(body, "an unreaped execution holds the guard") {
		t.Errorf("a held guard is not explained as the unreaped execution")
	}
	if strings.Contains(body, `id="h-unknown">state unknown`) {
		t.Errorf("the generic unknown text is shown when the guard is held")
	}
}
