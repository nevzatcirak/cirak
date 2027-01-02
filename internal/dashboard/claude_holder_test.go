package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// ADR-037 S2: the detail JSON of a Claude session carries one closed word, human_holder (none, found or unknown), taken from the optional
// ClaudeHolderSource capability. The extension reads it, with GET, before it lets a human open a writer terminal: only "none" allows it.
// The capability is separate from Source, so the Source method set (the proof that the dashboard cannot mutate) is unchanged.

type holderSource struct {
	*fakeSource
	word  string
	pids  []int
	calls []string
}

func (h *holderSource) ClaudeHolder(_ context.Context, harness, id string) (string, []int) {
	h.calls = append(h.calls, harness+"/"+id)
	return h.word, h.pids
}

func claudeHolderRig(word string) (*holderSource, http.Handler) {
	claude := Session{Harness: "claudecode", ID: "0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f", Title: "Docs", Root: "/srv/demo/work/site", State: "idle"}
	base := &fakeSource{rows: []Session{claude, {Harness: "opencode", ID: "ses_aaa", Root: "/srv/demo/work/site", State: "idle"}},
		details: map[string]SessionDetail{"claudecode/" + claude.ID: {Session: claude}, "opencode/ses_aaa": {Session: Session{Harness: "opencode", ID: "ses_aaa", Root: "/srv/demo/work/site", State: "idle"}}}}
	src := &holderSource{fakeSource: base, word: word}
	return src, NewHandler(src, nil)
}

func detailHolder(t *testing.T, h http.Handler, target string) (string, bool) {
	t.Helper()
	rec := serve(h, http.MethodGet, target, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", target, rec.Code, rec.Body.String())
	}
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	v, ok := m["human_holder"].(string)
	return v, ok
}

func TestClaudeDetailJSONCarriesTheHolderWord(t *testing.T) {
	for _, word := range []string{"none", "found", "unknown"} {
		src, h := claudeHolderRig(word)
		got, ok := detailHolder(t, h, "/api/state/session/claudecode/0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f")
		if !ok || got != word {
			t.Errorf("source says %q: human_holder = %q (present %v)", word, got, ok)
		}
		if len(src.calls) != 1 || src.calls[0] != "claudecode/0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f" {
			t.Errorf("source calls: %v", src.calls)
		}
	}
}

func TestAnythingButTheThreeWordsReadsUnknown(t *testing.T) {
	for _, word := range []string{"", "None", "<script>", "none ", "yes", strings.Repeat("a", 500)} {
		_, h := claudeHolderRig(word)
		if got, ok := detailHolder(t, h, "/api/state/session/claudecode/0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f"); !ok || got != "unknown" {
			t.Errorf("source says %q: human_holder = %q (present %v), want unknown", word, got, ok)
		}
	}
}

func TestTheHolderWordIsOnlyForAClaudeSessionAndOnlyWithTheCapability(t *testing.T) {
	src, h := claudeHolderRig("none")
	if _, ok := detailHolder(t, h, "/api/state/session/opencode/ses_aaa"); ok {
		t.Error("an OpenCode session carries human_holder")
	}
	for _, c := range src.calls {
		if strings.HasPrefix(c, "opencode/") {
			t.Errorf("the scan was asked for an OpenCode session: %v", src.calls)
		}
	}
	// a source without the capability: the field is absent (the extension reads that as unknown and withholds the writer attach)
	claude := Session{Harness: "claudecode", ID: "0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f", Root: "/srv/demo/work/site", State: "idle"}
	plain := &fakeSource{rows: []Session{claude}, details: map[string]SessionDetail{"claudecode/" + claude.ID: {Session: claude}}}
	if _, ok := detailHolder(t, NewHandler(plain, nil), "/api/state/session/claudecode/"+claude.ID); ok {
		t.Error("a source without the capability produced human_holder")
	}
	// the list never carries it: one scan per session on every list poll would be a cost, and the list is not the attach decision
	rec := serve(h, http.MethodGet, "/api/state", "")
	if strings.Contains(rec.Body.String(), "human_holder") {
		t.Errorf("the list carries human_holder: %s", rec.Body.String())
	}
}

// The capability is not part of Source: the dashboard's read-only proof is the method set of Source, and it must not move.
func TestTheHolderCapabilityIsNotASourceMethod(t *testing.T) {
	var _ Source = (*fakeSource)(nil) // fakeSource has no ClaudeHolder and is still a Source
	if _, ok := Source(&fakeSource{}).(ClaudeHolderSource); ok {
		t.Error("the plain fake source already implements the capability")
	}
}

const holderUUID = "0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f"

func detailJSON(t *testing.T, h http.Handler) map[string]any {
	t.Helper()
	rec := serve(h, http.MethodGet, "/api/state/session/claudecode/"+holderUUID, "")
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// D74: "found" carries the holders' pids (positive, sorted, without repeats, bounded); the other words carry none. Every word carries the console's label.
func TestTheHolderPIDsComeWithFoundOnly(t *testing.T) {
	src, h := claudeHolderRig("found")
	src.pids = []int{4343, 4242, 4343, 0, -1, 9, 8, 7, 6, 5, 4, 3, 2}
	m := detailJSON(t, h)
	got, _ := json.Marshal(m["human_holder_pids"])
	if string(got) != "[2,3,4,5,6,7,8,9]" {
		t.Errorf("found: human_holder_pids = %s, want the 8 lowest positive pids", got)
	}
	src, h = claudeHolderRig("found") // a fresh handler: the detail JSON is kept between polls
	src.pids = []int{4242}
	m = detailJSON(t, h)
	if m["human_holder_label"] != "single writer: held by another claude, pid 4242 (watch-only)" {
		t.Errorf("found label: %v", m["human_holder_label"])
	}
	for word, label := range map[string]string{"none": "single writer: no other claude holds it", "unknown": "single writer: unknown (scan did not finish)",
		"junk": "single writer: unknown (scan did not finish)"} {
		src, h := claudeHolderRig(word)
		src.pids = []int{4242}
		m := detailJSON(t, h)
		if _, ok := m["human_holder_pids"]; ok {
			t.Errorf("%s carries pids: %v", word, m["human_holder_pids"])
		}
		if m["human_holder_label"] != label {
			t.Errorf("%s label: %v, want %q", word, m["human_holder_label"], label)
		}
	}
}

// D74: the console detail page of a Claude session shows the same verdict as the JSON the extension reads; an unknown scan is never "busy".
func TestTheConsoleDetailShowsTheHolderVerdict(t *testing.T) {
	for word, want := range map[string]string{
		"none":    "single writer: no other claude holds it",
		"found":   "single writer: held by another claude, pid 4242 (watch-only)",
		"unknown": "single writer: unknown (scan did not finish)",
	} {
		src, h := claudeHolderRig(word)
		src.pids = []int{4242}
		_, body, _ := v2Get(t, h, "/session/claudecode/"+holderUUID)
		if !strings.Contains(body, `<span class="label" id="h-holder">`+want+`</span>`) {
			t.Errorf("%s: the page does not show %q", word, want)
		}
		if word == "unknown" && strings.Contains(strings.ToLower(body[strings.Index(body, `id="h-holder"`):][:80]), "busy") {
			t.Errorf("an unknown scan reads busy")
		}
	}
	// an OpenCode session and a source without the capability show no verdict
	_, h := claudeHolderRig("none")
	if _, body, _ := v2Get(t, h, "/session/opencode/ses_aaa"+"/details"); strings.Contains(body, `id="h-holder"`) {
		t.Error("an OpenCode session shows a holder verdict")
	}
	claude := Session{Harness: "claudecode", ID: holderUUID, Root: "/srv/demo/work/site", State: "idle"}
	plain := &fakeSource{rows: []Session{claude}, details: map[string]SessionDetail{"claudecode/" + claude.ID: {Session: claude}}}
	if _, body, _ := v2Get(t, NewHandler(plain, nil), "/session/claudecode/"+holderUUID); strings.Contains(body, `id="h-holder"`) {
		t.Error("a source without the capability shows a holder verdict")
	}
}

// The detail poll refreshes the verdict from human_holder_label, as text (never markup).
func TestTheDetailPollRefreshesTheHolderVerdictAsText(t *testing.T) {
	b, err := assets.ReadFile("assets/dashboard-detail.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	if !strings.Contains(js, "byId('h-holder')") || !strings.Contains(js, "hh.textContent = m.human_holder_label") {
		t.Error("the detail poll does not refresh #h-holder from human_holder_label")
	}
	if strings.Contains(js, "innerHTML") {
		t.Error("the detail script writes markup")
	}
}
