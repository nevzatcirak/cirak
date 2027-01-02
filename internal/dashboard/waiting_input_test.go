package dashboard

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// D70 (task #1124): a Claude session that waits for an answer is shown as `waiting_for_input` with the question and its age. Read-only: the page offers no way to answer it (Cirak never
// does). The question is hostile text from a transcript: escaped, redacted and capped here again, whatever the source did.

const waitUUID = "0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f"

func waitSource(question string) *fakeSource {
	waiting := Session{Harness: "claudecode", ID: waitUUID, Title: "Worker", Root: "/srv/demo/work/site", State: "waiting_for_input", WaitingQuestion: question, WaitingSince: v2Now.Add(-42 * time.Minute)}
	idle := Session{Harness: "claudecode", ID: "11111111-2222-4333-8444-555555555555", Title: "Quiet", Root: "/srv/demo/work/other", State: "idle"}
	oc := Session{Harness: "opencode", ID: "ses_aaa", Title: "OC", Root: "/srv/demo/work/oc", State: "running"}
	return &fakeSource{rows: []Session{waiting, idle, oc}, details: map[string]SessionDetail{
		"claudecode/" + waitUUID: {Session: waiting}, "claudecode/11111111-2222-4333-8444-555555555555": {Session: idle}, "opencode/ses_aaa": {Session: oc}}}
}

func TestWaitingForInputIsAClosedStateWithItsOwnLabel(t *testing.T) {
	if normSessionState("waiting_for_input") != "waiting_for_input" {
		t.Fatal("the new state reads as unknown")
	}
	if c := stateChip("waiting_for_input"); c.Label != "Waiting for input" || c.Tone != "secondary" {
		t.Fatalf("chip %+v", c)
	}
	// an invented word is still unknown
	if normSessionState("waiting_for_something") != "unknown" {
		t.Error("an invented state is accepted")
	}
	if w, ok := CanonicalStateFilter("waiting_for_input"); !ok || w != "waiting_for_input" {
		t.Errorf("the state filter lacks the word: %q %v", w, ok)
	}
	if w, _ := CanonicalStateFilter("waiting"); w != "waiting_for_permission" {
		t.Error("`waiting` must keep meaning waiting_for_permission")
	}
}

func TestTheListAndItsFilterCarryTheWaitingSession(t *testing.T) {
	h := NewHandler(waitSource("Which database?"), nil)
	rec := serve(h, http.MethodGet, "/api/state", "")
	var m struct {
		Sessions []apiSession `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	var row *apiSession
	for i := range m.Sessions {
		if m.Sessions[i].ID == waitUUID {
			row = &m.Sessions[i]
		}
	}
	if row == nil || row.State != "waiting_for_input" || row.StateLabel != "Waiting for input" || row.StateTone != "secondary" || row.WaitingInput == nil || row.WaitingInput.Question != "Which database?" {
		t.Fatalf("row %+v", row)
	}
	if row.WaitingInput.AskedAt == "" {
		t.Error("the question has no time")
	}
	for _, r := range m.Sessions {
		if r.ID != waitUUID && r.WaitingInput != nil {
			t.Errorf("a session that is not waiting carries a question: %+v", r)
		}
	}
	// the JSON must not change every second (its ETag): no age in it
	if strings.Contains(rec.Body.String(), `"age`) {
		t.Errorf("an age reached the JSON twin: %s", rec.Body.String())
	}
	page := serve(h, http.MethodGet, "/sessions?state=waiting_for_input", "").Body.String()
	if !strings.Contains(page, waitUUID) || strings.Contains(page, "11111111-2222-4333-8444-555555555555") || strings.Contains(page, "ses_aaa") {
		t.Errorf("the filter did not select exactly the waiting session")
	}
	if !strings.Contains(page, `<option value="waiting_for_input">Waiting for input</option>`) {
		t.Error("the state filter select has no such option")
	}
}

func TestTheDetailPageShowsTheQuestionEscapedRedactedAndCapped(t *testing.T) {
	evil := `<script>alert(1)</script> key sk-ant-api03-ABCDEFGH1234 "quoted" ` + strings.Repeat("why? ", 3000)
	h := NewHandlerOptions(waitSource(evil), nil, Options{Now: func() time.Time { return v2Now }})
	body := serve(h, http.MethodGet, "/session/claudecode/"+waitUUID, "").Body.String()
	if !strings.Contains(body, `<h2 id="h-wait">Waiting for input</h2>`) {
		t.Fatalf("no waiting card:\n%s", body)
	}
	card := body[strings.Index(body, `<h2 id="h-wait">`):]
	card = card[:strings.Index(card, "</section>")]
	if strings.Contains(card, "<script>") || !strings.Contains(card, "&lt;script&gt;") {
		t.Errorf("the question is not escaped: %s", card[:200])
	}
	if strings.Contains(card, "sk-ant-api03") || !strings.Contains(strings.ToLower(card), "[redacted]") {
		t.Errorf("the credential-shaped text was not redacted")
	}
	if len(card) > 4000 {
		t.Errorf("the question card is %d bytes: the cap is missing", len(card))
	}
	if !regexp.MustCompile(`Asked <time datetime="[^"]+" title="[^"]+">`).MatchString(card) || !strings.Contains(card, "42 min ago") {
		t.Errorf("the age is missing: %s", card)
	}
	// the page says plainly that Cirak does not answer it, and offers no way to
	if !strings.Contains(card, "Cirak never answers") || strings.Contains(card, "<form") || strings.Contains(card, "<button") || strings.Contains(card, "<textarea") {
		t.Errorf("the card must be read-only text: %s", card)
	}
	// no card for a session that is not waiting
	if strings.Contains(serve(h, http.MethodGet, "/session/claudecode/11111111-2222-4333-8444-555555555555", "").Body.String(), `id="h-wait"`) {
		t.Error("a quiet session shows a waiting card")
	}
	if strings.Contains(serve(h, http.MethodGet, "/session/opencode/ses_aaa/details", "").Body.String(), `id="h-wait"`) {
		t.Error("an OpenCode session shows a waiting card")
	}
}

func TestTheDetailJSONCarriesTheQuestionAndAskedAtButNoAge(t *testing.T) {
	rec := serve(NewHandler(waitSource("Which?"), nil), http.MethodGet, "/api/state/session/claudecode/"+waitUUID, "")
	var m apiDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m.Session.State != "waiting_for_input" || m.Session.WaitingInput == nil || m.Session.WaitingInput.Question != "Which?" || m.Session.WaitingInput.AskedAt == "" {
		t.Fatalf("%+v", m.Session)
	}
	if strings.Contains(rec.Body.String(), `"age`) {
		t.Errorf("an age reached the detail JSON: %s", rec.Body.String())
	}
}

func TestAStateOtherThanWaitingNeverShowsAQuestion(t *testing.T) {
	// a source that leaves a question on a session that is not waiting (stale data) is not believed
	s := waitSource("stale question")
	rows := s.rows
	rows[0].State = "idle"
	s.details["claudecode/"+waitUUID] = SessionDetail{Session: rows[0]}
	h := NewHandler(s, nil)
	if strings.Contains(serve(h, http.MethodGet, "/session/claudecode/"+waitUUID, "").Body.String(), `id="h-wait"`) {
		t.Error("an idle session shows a waiting card")
	}
	if strings.Contains(serve(h, http.MethodGet, "/api/state", "").Body.String(), "stale question") {
		t.Error("an idle session's question reached the list JSON")
	}
}
