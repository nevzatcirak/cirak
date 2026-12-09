package dashboard

import (
	"net/http"
	"strings"
	"testing"
	"time"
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
	det := SessionDetail{Session: claude, ClaudeTranscript: []TranscriptLine{
		{Role: "user", Text: "fix " + plantedGhp, At: v2Now.Add(-2 * time.Hour)},
		{Role: "assistant", Text: "done <b>bold</b>", At: v2Now.Add(-2*time.Hour + time.Minute)},
	}}
	src := &fakeSource{rows: []Session{claude}, details: map[string]SessionDetail{"claudecode/claudecode-4e59c1bd": det}}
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

// The "unknown" state of an idle Claude session is explained in one line: an unreaped execution holds the guard (the
// optional note of the B delta re-review).
func TestClaudeDetailExplainsUnknownState(t *testing.T) {
	claude := Session{Harness: "claudecode", ID: "claudecode-4e59c1bd", Title: "Docs", Root: "/srv/demo/work/site/docs", State: "unknown", LastActivity: v2Now.Add(-time.Hour)}
	src := &fakeSource{rows: []Session{claude}, details: map[string]SessionDetail{"claudecode/claudecode-4e59c1bd": {Session: claude}}}
	_, body, _ := v2Get(t, v2Handler(src), "/session/claudecode/claudecode-4e59c1bd")
	if !strings.Contains(body, "an unreaped execution holds the guard") {
		t.Errorf("the unknown state is not explained")
	}
}
