package dashboard

import (
	"strings"
	"testing"
)

// Task #1403: the script turns "capped" into one closed sentence and stops polling, after drawing the rows it got; and it draws a link only in the
// shape of this session's per-item routes (#1386 finding 5: no ".." segment, no other session).

func TestT5ScriptStopsWithASentenceWhenCapped(t *testing.T) {
	body := t5Body("exec-2:5", map[string]any{"k": "p", "t": "last shown row"})
	body["capped"] = true
	res := runJS(t, map[string]any{
		"dom":       t5DOM(t5After),
		"responses": []any{t5OK(body, `"a"`)},
		"steps":     []any{map[string]any{"advance": 2000, "read": t5Read}, map[string]any{"advance": 60000, "read": t5Read}},
	})
	if len(res.Log.Fetches) != 1 {
		t.Fatalf("%d requests: polling went on after capped", len(res.Log.Fetches))
	}
	if !strings.Contains(res.el(t, 0, "tr-live-items").HTML, "last shown row") {
		t.Error("the rows of the capped answer were not drawn")
	}
	if say := res.el(t, 0, "tr-live-say").Text; !strings.Contains(say, "longer than this page shows") {
		t.Errorf("the region says %q", say)
	}
	// held while away: the rows are drawn when the reader comes back, then it stops
	res = runJS(t, map[string]any{
		"dom":       t5DOM(t5After),
		"responses": []any{t5OK(body, `"a"`)},
		"steps": []any{
			map[string]any{"focus": "in-transcript"},
			map[string]any{"advance": 2000, "read": t5Read},
			map[string]any{"focus": "body", "scroll": map[string]any{"y": 0}, "read": t5Read},
			map[string]any{"advance": 60000},
		},
	})
	if len(res.Log.Fetches) != 1 {
		t.Errorf("away: %d requests", len(res.Log.Fetches))
	}
	if h := res.el(t, 1, "tr-live-items").HTML; strings.Contains(h, "last shown row") {
		t.Error("drawn while the reader was away")
	}
	if h := res.el(t, 2, "tr-live-items").HTML; !strings.Contains(h, "last shown row") {
		t.Error("not drawn when the reader came back")
	}
	if say := res.el(t, 2, "tr-live-say").Text; !strings.Contains(say, "longer than this page shows") {
		t.Errorf("after coming back the region says %q", say)
	}
}

func TestT5ScriptDrawsOnlyThisSessionsItemLinks(t *testing.T) {
	base := "/session/claudecode/" + trSession + "/transcript/output/"
	res := runJS(t, map[string]any{
		"dom": t5DOM(t5After),
		"responses": []any{t5OK(t5Body("exec-2:6",
			map[string]any{"k": "t", "n": "Good", "i": base + "exec-2:7/input", "o": base + "exec-2:7/output"},
			map[string]any{"k": "t", "n": "Dots", "i": "/session/claudecode/../../x", "o": base + "../../../api/state/output"},
			map[string]any{"k": "t", "n": "Other", "i": "/session/claudecode/claudecode-other/transcript/output/exec-2:7/input", "o": "/session/claudecode/claudecode-other/transcript/output/exec-2:7/output"},
			map[string]any{"k": "t", "n": "Shape", "i": base + "exec-2:7/input/x", "o": base + "exec-2/output"},
		), `"a"`)},
		"steps": []any{map[string]any{"advance": 2000, "read": t5Read}},
	})
	h := res.el(t, 0, "tr-live-items").HTML
	if strings.Count(h, "<a ") != 2 || strings.Contains(h, "..") || strings.Contains(h, "claudecode-other") || strings.Contains(h, "input/x") {
		t.Errorf("only the two links of this session's item may be drawn: %s", h)
	}
}

// The reviewers' probe: the page already shows the first 200 rows, so the first answer is capped with no row at all; it still stops with the sentence.
func TestT5ScriptStopsOnACappedAnswerWithNoRows(t *testing.T) {
	body := t5Body("exec-1:200")
	body["items"] = []any{}
	body["capped"] = true
	res := runJS(t, map[string]any{
		"dom":       t5DOM("exec-1:200"),
		"responses": []any{t5OK(body, `"c"`)},
		"steps":     []any{map[string]any{"advance": 2000, "read": t5Read}, map[string]any{"advance": 60000}},
	})
	if len(res.Log.Fetches) != 1 {
		t.Errorf("%d requests: polling went on after a capped answer with no rows", len(res.Log.Fetches))
	}
	if say := res.el(t, 0, "tr-live-say").Text; !strings.Contains(say, "longer than this page shows") {
		t.Errorf("the region says %q", say)
	}
}
