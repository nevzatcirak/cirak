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
	calls []string
}

func (h *holderSource) ClaudeHolder(_ context.Context, harness, id string) string {
	h.calls = append(h.calls, harness+"/"+id)
	return h.word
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
