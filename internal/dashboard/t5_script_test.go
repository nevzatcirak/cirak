package dashboard

import (
	"os"
	"strings"
	"testing"
)

// ADR-041 T5 (task #1374): the follow-live script, run in the Node harness with the transcript page's ids. It polls the tail through the core's one
// request site, appends the new rows with textContent, announces a short summary in the ONE polite live region, never moves focus, holds the rows while
// the reader is scrolled up or has focus inside the transcript, and stops on a reset or a cursor of the wrong shape.

const t5After = "exec-2:3"

func t5DOM(after string) map[string]any {
	li := withText(node("li", map[string]string{"class": "tr-prose"}), "shown row")
	return withID(node("main", nil,
		withID(node("a", map[string]string{"href": "/x"}), "in-transcript"),
		withID(node("ol", map[string]string{"class": "tr-items"}, li), "tr-live-items"),
		withID(node("div", nil), "tr-live-runs"),
		hiddenEl(withID(node("div", map[string]string{"data-tail": t5Tail, "data-after": after},
			withID(node("p", map[string]string{"class": "label", "aria-live": "polite"}), "tr-live-say")), "tr-live")),
	), "content")
}

func t5Body(cursor string, items ...map[string]any) map[string]any {
	return map[string]any{"cursor": cursor, "items": items}
}

func t5OK(body map[string]any, etag string) map[string]any {
	return map[string]any{"status": 200, "body": body, "headers": map[string]string{"ETag": etag}}
}

var t5Read = []string{"tr-live-items", "tr-live-say", "tr-live-runs", "tr-live"}

func TestT5ScriptFollowsTheTailAndAnnouncesPolitely(t *testing.T) {
	res := runJS(t, map[string]any{
		"dom": t5DOM(t5After),
		"responses": []any{
			t5OK(t5Body("exec-2:5",
				map[string]any{"k": "p", "t": "<img src=x onerror=alert(1)>"},
				map[string]any{"k": "t", "n": "Bash", "i": "/session/claudecode/" + trSession + "/transcript/output/exec-2:7/input", "o": "/session/claudecode/" + trSession + "/transcript/output/exec-2:7/output"}), `"a"`),
			map[string]any{"status": 304, "headers": map[string]string{"ETag": `"a"`}},
		},
		"steps": []any{
			map[string]any{"advance": 2000, "read": t5Read},
			map[string]any{"advance": 2000, "read": t5Read},
		},
	})
	if len(res.Log.Fetches) != 2 {
		t.Fatalf("%d fetches", len(res.Log.Fetches))
	}
	if u := res.Log.Fetches[0].URL; u != t5Tail+"?after="+t5After {
		t.Errorf("first poll %q", u)
	}
	if u := res.Log.Fetches[1].URL; u != t5Tail+"?after=exec-2:5" || res.Log.Fetches[1].Headers["If-None-Match"] != `"a"` {
		t.Errorf("second poll %q %v: the cursor did not advance or the tag was not sent", u, res.Log.Fetches[1].Headers)
	}
	items := res.el(t, 0, "tr-live-items")
	if !strings.Contains(items.HTML, "&lt;img src=x onerror=alert(1)&gt;") || strings.Contains(items.HTML, "<img") {
		t.Errorf("the row is not text: %s", items.HTML)
	}
	if !strings.Contains(items.HTML, `<a href="/session/claudecode/`+trSession+`/transcript/output/exec-2:7/input">show input</a>`) || !strings.Contains(items.HTML, ">Bash<") {
		t.Errorf("the tool row: %s", items.HTML)
	}
	if !strings.Contains(items.HTML, "shown row") {
		t.Error("the rows already on the page were replaced")
	}
	if say := res.el(t, 0, "tr-live-say"); say.Text != "2 new entries." {
		t.Errorf("live region %q", say.Text)
	}
	if res.el(t, 0, "tr-live").Hidden {
		t.Error("the follow block is still hidden")
	}
	if res.Log.Focus != 0 || res.Active != "body" {
		t.Errorf("focus moved: %d focus calls, active %q", res.Log.Focus, res.Active)
	}
	if !strings.Contains(res.el(t, 0, "tr-live").HTML, `aria-live="polite"`) {
		t.Error("the live region is not polite")
	}
}

// Scrolled up, or focus inside the transcript: the rows are held (nothing appended, the region says how many wait); back at the end they are appended.
func TestT5ScriptPausesWhileTheReaderIsAway(t *testing.T) {
	for _, away := range []map[string]any{
		{"scroll": map[string]any{"y": 0, "h": 800, "sh": 3000}},
		{"focus": "in-transcript"},
	} {
		sc := map[string]any{
			"dom": t5DOM(t5After),
			"responses": []any{
				t5OK(t5Body("exec-2:4", map[string]any{"k": "p", "t": "held row"}), `"a"`),
			},
		}
		var steps []any
		if s, ok := away["scroll"]; ok {
			sc["scroll"] = s
			steps = append(steps, map[string]any{"advance": 2000, "read": t5Read}, map[string]any{"scroll": map[string]any{"y": 2200}, "read": t5Read})
		} else {
			steps = append(steps, map[string]any{"focus": away["focus"]}, map[string]any{"advance": 2000, "read": t5Read}, map[string]any{"focus": "body", "scroll": map[string]any{"y": 0}, "read": t5Read})
		}
		sc["steps"] = steps
		res := runJS(t, sc)
		n := len(steps) - 2
		if h := res.el(t, n, "tr-live-items").HTML; strings.Contains(h, "held row") {
			t.Errorf("%v: appended while away: %s", away, h)
		}
		if say := res.el(t, n, "tr-live-say").Text; !strings.Contains(say, "1 new") || !strings.Contains(say, "scroll to the end") {
			t.Errorf("%v: while away the region says %q", away, say)
		}
		if h := res.el(t, n+1, "tr-live-items").HTML; !strings.Contains(h, "held row") {
			t.Errorf("%v: not appended on return: %s", away, h)
		}
		if res.Log.Focus != 0 {
			t.Errorf("%v: focus moved", away)
		}
	}
}

// A new run: a new section with its header text, the rows go into its list; a skip says so.
func TestT5ScriptStartsANewRunSection(t *testing.T) {
	body := t5Body("exec-3:1", map[string]any{"k": "p", "t": "first of run three"})
	body["run"] = map[string]any{"n": 3, "state": "running", "prompt": "<b>prompt three</b>", "source": "operator"}
	body["skip"] = true
	res := runJS(t, map[string]any{
		"dom":       t5DOM(t5After),
		"responses": []any{t5OK(body, `"a"`), t5OK(t5Body("exec-3:2", map[string]any{"k": "p", "t": "second of run three"}), `"b"`)},
		"steps":     []any{map[string]any{"advance": 2000}, map[string]any{"advance": 2000, "read": t5Read}},
	})
	runs := res.el(t, 1, "tr-live-runs").HTML
	for _, want := range []string{"<h2>Run 3</h2>", `<p class="label">running</p>`, `<pre class="msg-text">&lt;b&gt;prompt three&lt;/b&gt;</pre>`, `<p class="label">Prompt, operator</p>`,
		`<pre class="msg-text">first of run three</pre>`, `<pre class="msg-text">second of run three</pre>`, "reload the page"} {
		if !strings.Contains(runs, want) {
			t.Errorf("the new run lacks %q: %s", want, runs)
		}
	}
	if strings.Contains(res.el(t, 1, "tr-live-items").HTML, "run three") {
		t.Error("rows of the new run went into the old run's list")
	}
}

// Hidden: no request; a failure backs off (the core's doubling); a reset or a malformed cursor stops the polling for good.
func TestT5ScriptPausesWhenHiddenBacksOffAndStops(t *testing.T) {
	res := runJS(t, map[string]any{
		"dom": t5DOM(t5After),
		"responses": []any{
			map[string]any{"status": 503, "headers": map[string]string{"Retry-After": "5"}},
			t5OK(map[string]any{"cursor": "", "items": []any{}, "reset": true}, `"r"`),
		},
		"steps": []any{
			map[string]any{"hidden": true},
			map[string]any{"advance": 10000},
			map[string]any{"hidden": false},
			map[string]any{"advance": 3000},
			map[string]any{"advance": 2000, "read": t5Read},
			map[string]any{"advance": 60000, "read": t5Read},
			map[string]any{"hidden": true},
			map[string]any{"hidden": false, "read": t5Read},
		},
	})
	f, _, _ := res.step(t, 1)
	if f != 0 {
		t.Errorf("%d requests while hidden", f)
	}
	f, _, _ = res.step(t, 3)
	if f != 1 {
		t.Errorf("after the failure %d requests within 3 s (back-off: max(interval, Retry-After) = 5 s)", f)
	}
	f, _, _ = res.step(t, 5)
	if f != 2 {
		t.Errorf("%d requests: polling went on after the reset", f)
	}
	if f, _, _ = res.step(t, 7); f != 2 {
		t.Errorf("%d requests: a visible tab restarted a stopped follow", f)
	}
	if say := res.el(t, 5, "tr-live-say").Text; !strings.Contains(say, "reload the page") {
		t.Errorf("after the reset the region says %q", say)
	}
	for _, bad := range []string{"", "x", "exec-2", "exec-2:3&x=1", "../a:1", "exec-2:3/../"} {
		res := runJS(t, map[string]any{"dom": t5DOM(bad), "steps": []any{map[string]any{"advance": 10000, "read": t5Read}}})
		if len(res.Log.Fetches) != 0 {
			t.Errorf("cursor %q: %d requests", bad, len(res.Log.Fetches))
		}
	}
	// a cursor of the wrong shape in an answer stops it too
	res = runJS(t, map[string]any{
		"dom":       t5DOM(t5After),
		"responses": []any{t5OK(t5Body("exec-2:4?x", map[string]any{"k": "p", "t": "row"}), `"a"`)},
		"steps":     []any{map[string]any{"advance": 2000}, map[string]any{"advance": 10000}},
	})
	if len(res.Log.Fetches) != 1 {
		t.Errorf("a malformed answered cursor: %d requests", len(res.Log.Fetches))
	}
}

// The script: within the ADR-041 Q5 budget of 6 KiB, in the D34 table (so the cap and the forbidden-API scans run over it), no request site of its own,
// no focus call, no assertive region.
func TestT5ScriptBudgetAndShape(t *testing.T) {
	b, err := os.ReadFile("assets/" + scriptTranscript)
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	if len(b) > 6<<10 {
		t.Errorf("%s is %d bytes, over its 6 KiB budget", scriptTranscript, len(b))
	}
	found := false
	for _, n := range allScripts {
		found = found || n == scriptTranscript
	}
	if !found {
		t.Error("the script is not in allScripts: the D34 caps and scans would not see it")
	}
	for _, bad := range []string{"fetch(", ".focus(", "assertive", "innerHTML", "scrollIntoView", "scrollTo("} {
		if strings.Contains(js, bad) {
			t.Errorf("the script contains %q", bad)
		}
	}
	if !strings.Contains(js, "textContent") && !strings.Contains(js, "D.el(") {
		t.Error("the rows are not built as text")
	}
}

// A link the script draws is only a /session/claudecode/... path: any other value from the answer (a scheme, another route) draws no anchor.
func TestT5ScriptDrawsOnlySessionLinks(t *testing.T) {
	res := runJS(t, map[string]any{
		"dom": t5DOM(t5After),
		"responses": []any{t5OK(t5Body("exec-2:5",
			map[string]any{"k": "t", "n": "Bash", "i": "javascript:alert(1)", "o": "/session/claudecode/" + trSession + "/transcript/output/exec-2:7/output"},
			map[string]any{"k": "t", "n": "Read", "i": "//evil.example/x", "o": "/api/state"},
		), `"a"`)},
		"steps": []any{map[string]any{"advance": 2000, "read": t5Read}},
	})
	h := res.el(t, 0, "tr-live-items").HTML
	if strings.Contains(h, "javascript") || strings.Contains(h, "evil") || strings.Contains(h, `href="/api/state"`) || strings.Count(h, "<a ") != 1 {
		t.Errorf("a link outside the session routes was drawn (only the one session link may be): %s", h)
	}
	if !strings.Contains(h, ">Bash<") || !strings.Contains(h, ">Read<") {
		t.Errorf("the rows are missing: %s", h)
	}
}
