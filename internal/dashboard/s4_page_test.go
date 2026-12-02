package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// ADR-031 slice S4: the timeline page, its JSON twin and the per-item expand route.

var s4Update = flag.Bool("update-golden-timeline", false, "rewrite the timeline golden files under testdata/golden-timeline")

var s4Now = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// tlSource serves a fixed timeline and records what it was asked.
type tlSource struct {
	NullSource
	mu       sync.Mutex
	pages    []TimelinePage
	build    func(TimelinePage) (Timeline, error)
	tlCalls  int
	archived []bool
}

func (s *tlSource) SessionTimeline(ctx context.Context, harness, id string, p TimelinePage) (Timeline, error) {
	s.mu.Lock()
	s.tlCalls++
	s.pages = append(s.pages, p)
	s.archived = append(s.archived, ArchivedShown(ctx))
	s.mu.Unlock()
	if harness != "opencode" || id != "ses_a" {
		return Timeline{}, ErrNotFound
	}
	return s.build(p)
}

func (s *tlSource) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tlCalls
}

func s4At(sec int) time.Time { return s4Now.Add(-time.Duration(sec) * time.Second) }

// s4Timeline is the fixture: every planted value is a decoy that matches a shipped pattern. A source built like the
// production one passes every text through the page's redactor before it caps it.
func s4Timeline(red *Redactor, raw bool) Timeline {
	mk := func(role string, parts []PartLine, ds string, diffs []DiffLine) MessageItem {
		if raw { // a Source that forgot to redact: the handler must still not show a planted value
			m := MessageItem{Role: role, Parts: parts, DiffState: ds, Diffs: diffs}
			for i := range m.Parts {
				m.Parts[i].Collapsed = m.Parts[i].Type == "tool" && m.Parts[i].Tool == "bash"
			}
			return m
		}
		return NewMessageItem(red, role, parts, ds, diffs)
	}
	asst := mk("assistant", []PartLine{
		{ID: "prt_a1", Type: "text", Text: "I set the key " + plantedAnt + " in the environment. <script>alert(1)</script>"},
		{ID: "prt_a2", Type: "tool", Tool: "bash", Status: "completed", Title: "curl -H '" + plantedBearer + "' https://example.test && echo " + plantedGhp, HasOutput: true},
		{ID: "prt_a3", Type: "tool", Tool: "read", Status: "completed", Title: "<img src=x onerror=alert(1)>"},
	}, "", nil)
	user := mk("user", []PartLine{{ID: "prt_u1", Type: "text", Text: "please run the deploy with " + plantedAKIA}}, "changes",
		[]DiffLine{{File: "deploy/<b>.yaml", Additions: 3, Deletions: 1}})
	pr := 21
	started := s4At(90)
	return Timeline{
		Items: []TimelineItem{
			{Source: SourceExecution, Kind: "execution", Time: started, TimeSource: "execution_started", ID: "exec_1", Pos: "3",
				Execution: &ExecutionItem{AsOf: s4At(5), Execution: Execution{ID: "exec_1", State: "running", Started: started, Updated: s4At(5),
					Liveness: &Liveness{NativeStatus: "busy", StallSuspected: true, StallReason: "NO_PROGRESS", ObservedAt: s4At(5)}}}},
			{Source: SourceNative, Kind: "assistant_message", Time: s4At(60), TimeSource: "message_created", ID: "msg_a2", Pos: "msg_a2", Message: &asst},
			{Source: SourceNative, Kind: "user_message", Time: s4At(100), TimeSource: "message_created", ID: "msg_u2", Pos: "msg_u2", Message: &user},
			{Source: SourceAudit, Kind: "mcp_call", Time: s4At(120), TimeSource: "audit_record", ID: "audit:7", Pos: "7",
				Audit: &AuditItem{Event: "prompt_submission", Outcome: "new", Principal: "local", ExecutionID: "exec_1", PromptBytes: &pr, Idem: true}},
		},
		Next:        "eyJnIjoiMSIsInMiOnt9fQ",
		WorkingTree: &WorkingTreeSummary{Files: []WorkingTreeFile{{Path: "main.go", Status: "modified", Additions: 4, Deletions: 1}, {Path: "docs/<i>.md", Status: "added", Additions: 9}}, More: 1},
	}
}

func s4Handler(src Source, red *Redactor) http.Handler {
	return NewHandlerOptions(src, nil, Options{Now: func() time.Time { return s4Now }, Redactor: red, Label: "demo"})
}

func s4Source(raw bool) *tlSource {
	s := &tlSource{}
	s.build = func(p TimelinePage) (Timeline, error) {
		if p.Expand != "" {
			return Timeline{Expanded: s4Expanded(p.Redactor, raw, p.Expand)}, nil
		}
		return s4Timeline(p.Redactor, raw), nil
	}
	return s
}

// s4Expanded is the fixture of the expand route: the OUTPUT of the bash part, with a planted value in it.
func s4Expanded(red *Redactor, raw bool, item string) *ExpandedItem {
	if item != "msg_a2" && item != "msg_a2:prt_a2" {
		return nil
	}
	p := ExpandedPart{ID: "prt_a2", Type: "tool", Tool: "bash", Status: "completed", Kind: "output",
		Title: "curl https://example.test " + plantedGhp, Text: "token=" + plantedAnt + "\n<script>alert(2)</script>\n" + plantedAKIA}
	if raw {
		return &ExpandedItem{ID: "msg_a2", Role: "assistant", Parts: []ExpandedPart{p}}
	}
	it := NewExpandedItem(red, "msg_a2", "assistant", []ExpandedPart{p})
	return &it
}

var s4Planted = []string{plantedAnt, plantedGhp, plantedAKIA, "PLANTEDBEARERVALUE123456", "sk-ant-api03", "ghp_PLANTED", "AKIAPLANTED"}

func s4Check(t *testing.T, name, body string) {
	t.Helper()
	for _, s := range s4Planted {
		if strings.Contains(body, s) {
			t.Errorf("%s shows the planted value %q", name, s)
		}
	}
}

func goldenCompare(t *testing.T, name, body string) {
	t.Helper()
	path := filepath.Join("testdata", "golden-timeline", name)
	// the golden files end in exactly one newline (the page template ends in blank lines, which `git diff --check` rejects)
	body = strings.TrimRight(body, "\n") + "\n"
	if *s4Update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: no golden file (run with -update-golden-timeline): %v", name, err)
	}
	if string(want) != body {
		t.Errorf("%s differs from its golden file (run with -update-golden-timeline to accept an intended change)", name)
	}
}

const (
	s4Page   = "/session/opencode/ses_a/timeline"
	s4JSON   = "/api/session/opencode/ses_a/timeline"
	s4Expand = "/session/opencode/ses_a/timeline/item/msg_a2:prt_a2"
)

// golden HTML and JSON of the fixture with a planted secret in a message, in a tool command (title) and in a tool output:
// every planted value is replaced in both forms, and the output stays collapsed behind its expand link.
func TestS4GoldenTimelineHTMLAndJSON(t *testing.T) {
	h := s4Handler(s4Source(false), nil)
	code, html, hdr := v2Get(t, h, s4Page)
	if code != 200 || !strings.HasPrefix(hdr.Get("Content-Type"), "text/html") {
		t.Fatalf("page: %d %s", code, hdr.Get("Content-Type"))
	}
	s4Check(t, "the timeline page", html)
	code, js, hdr := v2Get(t, h, s4JSON)
	if code != 200 || !strings.HasPrefix(hdr.Get("Content-Type"), "application/json") {
		t.Fatalf("json: %d %s", code, hdr.Get("Content-Type"))
	}
	s4Check(t, "the timeline JSON", js)
	if !json.Valid([]byte(js)) {
		t.Fatal("the JSON twin is not valid JSON")
	}
	// the tool output is NOT on the page; it is behind the expand link
	if strings.Contains(html, "token=") || strings.Contains(js, "token=") {
		t.Error("a tool output is on the timeline page or in its JSON")
	}
	if !strings.Contains(html, `href="/session/opencode/ses_a/timeline/item/msg_a2:prt_a2"`) {
		t.Error("the page has no expand link for the tool output")
	}
	goldenCompare(t, "timeline.html", html)
	goldenCompare(t, "timeline.json", js)
	_, ex, _ := v2Get(t, h, s4Expand)
	s4Check(t, "the expand page", ex)
	if !strings.Contains(ex, "[redacted]") {
		t.Error("the expand page shows no redaction")
	}
	goldenCompare(t, "expand.html", ex)
}

// a Source that does not redact is still safe behind the handler: every text of the item is redacted again on the way out,
// in the page, the twin and the expand page alike.
func TestS4TheHandlerRedactsWhatASourceLeftUnredacted(t *testing.T) {
	h := s4Handler(s4Source(true), nil)
	for _, target := range []string{s4Page, s4JSON, s4Expand} {
		code, body, _ := v2Get(t, h, target)
		if code != 200 {
			t.Fatalf("%s: %d", target, code)
		}
		s4Check(t, target, body)
	}
}

// the redactor the handler was configured with (the default list plus the operator's patterns) is the one handed to the
// Source and the one applied on the way out.
func TestS4TheConfiguredRedactorIsUsed(t *testing.T) {
	red, err := NewRedactor([]string{`corp-[0-9a-f]{16}`})
	if err != nil {
		t.Fatal(err)
	}
	src := &tlSource{}
	src.build = func(p TimelinePage) (Timeline, error) {
		m := MessageItem{Role: "user", Parts: []PartLine{{ID: "p", Type: "text", Text: "operator secret corp-0123456789abcdef"}}}
		return Timeline{Items: []TimelineItem{{Source: SourceNative, Kind: "user_message", Time: s4At(1), TimeSource: "message_created", ID: "msg_1", Pos: "msg_1", Message: &m}}}, nil
	}
	h := s4Handler(src, red)
	for _, target := range []string{s4Page, s4JSON} {
		_, body, _ := v2Get(t, h, target)
		if strings.Contains(body, "corp-0123456789abcdef") {
			t.Errorf("%s shows the operator-pattern value", target)
		}
	}
	if len(src.pages) == 0 || src.pages[0].Redactor != red {
		t.Error("the Source was not handed the configured redactor")
	}
}

// every text is escaped: a <script> or <img onerror> in a message, a tool title, a file name or an expanded output is text.
func TestS4EveryTextIsEscaped(t *testing.T) {
	h := s4Handler(s4Source(false), nil)
	_, html, _ := v2Get(t, h, s4Page)
	_, js, _ := v2Get(t, h, s4JSON)
	_, ex, _ := v2Get(t, h, s4Expand)
	for name, body := range map[string]string{"page": html, "expand": ex} {
		for _, bad := range []string{"<script>alert", "<img src=x", "<b>.yaml", "<i>.md"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s: %q is rendered unescaped", name, bad)
			}
		}
	}
	if !strings.Contains(html, "&lt;script&gt;alert(1)&lt;/script&gt;") || !strings.Contains(ex, "&lt;script&gt;alert(2)&lt;/script&gt;") {
		t.Error("the escaped forms are missing")
	}
	if strings.Contains(js, "<script>") || strings.Contains(js, "<img") {
		t.Error("the JSON twin carries a raw < (it must be \\u003c)")
	}
}

// the A1.6 policy is kept: the CSP header verbatim, no inline script, no style attribute, no event handler, and the page
// loads the core script alone (plus the theme script in the head), each of them a script this server already serves.
func TestS4PageKeepsTheCSPAndLoadsNoNewScript(t *testing.T) {
	h := s4Handler(s4Source(false), nil)
	for _, target := range []string{s4Page, s4Expand, s4JSON} {
		code, body, hdr := v2Get(t, h, target)
		if code != 200 {
			t.Fatalf("%s: %d", target, code)
		}
		if hdr.Get("Content-Security-Policy") != contentSecurityPolicy || hdr.Get("X-Content-Type-Options") != "nosniff" || hdr.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: security headers %v", target, hdr)
		}
		if target == s4JSON {
			continue
		}
		var srcs []string
		for _, m := range regexp.MustCompile(`<script[^>]*>`).FindAllString(body, -1) {
			srcs = append(srcs, m)
			if !regexp.MustCompile(`^<script src="/(theme|dashboard)\.js">$`).MatchString(m) {
				t.Errorf("%s: a script tag outside the two known scripts: %s", target, m)
			}
		}
		if len(srcs) != 2 {
			t.Errorf("%s: %d script tags, want theme.js and dashboard.js only: %v", target, len(srcs), srcs)
		}
		// no real tag carries a style attribute or an event handler (escaped text can hold the words, a tag cannot)
		attr := regexp.MustCompile(`(?i)\s(style|on[a-z]+)\s*=`)
		for _, tag := range regexp.MustCompile(`<[a-zA-Z][^>]*>`).FindAllString(body, -1) {
			if attr.MatchString(tag) || strings.Contains(strings.ToLower(tag), "javascript:") {
				t.Errorf("%s: a tag with a style attribute, an event handler or a javascript: URL: %s", target, tag)
			}
		}
	}
}

// the two notes are on the page and in the twin.
func TestS4NotesArePresent(t *testing.T) {
	h := s4Handler(s4Source(false), nil)
	_, html, _ := v2Get(t, h, s4Page)
	_, js, _ := v2Get(t, h, s4JSON)
	for _, want := range []string{"Cirak does not see the chat text", "Redaction is a convenience: a secret that matches no pattern is still shown"} {
		if !strings.Contains(html, want) {
			t.Errorf("the page lacks %q", want)
		}
		if !strings.Contains(js, want) {
			t.Errorf("the JSON twin lacks %q", want)
		}
	}
	// the legend names the three sources
	for _, want := range []string{"MCP call from Chat", "User message", "Assistant message", "Execution"} {
		if !strings.Contains(html, want) {
			t.Errorf("the legend or items lack %q", want)
		}
	}
}

// the bash command line is collapsed by default (a closed <details>), and a non-bash title is not.
func TestS4BashTitleIsCollapsedOnThePage(t *testing.T) {
	_, html, _ := v2Get(t, s4Handler(s4Source(false), nil), s4Page)
	i := strings.Index(html, "curl -H")
	if i < 0 {
		t.Fatal("the redacted command line is not on the page")
	}
	head := html[:i]
	open := strings.LastIndex(head, "<details")
	if open < 0 || strings.Contains(head[open:], "</details>") || strings.Contains(head[open:], " open") {
		t.Errorf("the bash title is not inside a closed details element: ...%q", head[len(head)-120:])
	}
}

// the route table: both routes answer GET/HEAD only, an unlisted session is 404 before anything is read, a bad cursor or
// limit is 400, an expired cursor is 400 cursor_expired, a failing source is 503 with Retry-After.
func TestS4RouteErrors(t *testing.T) {
	src := s4Source(false)
	h := s4Handler(src, nil)
	for _, target := range []string{"/session/opencode/ses_zzz/timeline", "/api/session/opencode/ses_zzz/timeline", "/session/opencode/ses_zzz/timeline/item/msg_a2"} {
		if code, _, _ := v2Get(t, h, target); code != 404 {
			t.Errorf("%s: %d, want 404", target, code)
		}
	}
	for _, target := range []string{
		"/session/other/ses_a/timeline", "/session/opencode/ses_a/timeline/x", "/session/opencode/ses_a/timeline/item", "/session/opencode/ses_a/timeline/item/a/b",
		"/session/opencode/ses_a/timeline/item/..", "/session/opencode/ses_a/timeline/item/msg_a2:prt:x", "/session/opencode/ses_a/timeline/item/msg%20x",
		"/api/session/opencode/ses_a/timeline/more", "/api/session/opencode/ses_a", "/api/session/", "/api/session/opencode/ses_a/turn/msg_1",
	} {
		before := src.calls()
		if code, _, _ := v2Get(t, h, target); code != 404 {
			t.Errorf("%s: %d, want 404", target, code)
		}
		if src.calls() != before {
			t.Errorf("%s: the source was called for a malformed path", target)
		}
	}
	for _, q := range []string{"?before=" + strings.Repeat("a", TimelineMaxCursorBytes+1), "?before=a%20b", "?before=a$b", "?limit=abc", "?limit=-1", "?limit=1000000", "?limit=1.5"} {
		before := src.calls()
		if code, _, _ := v2Get(t, h, s4Page+q); code != 400 {
			t.Errorf("%s: %d, want 400", q, code)
		}
		if code, _, _ := v2Get(t, h, s4JSON+q); code != 400 {
			t.Errorf("json %s: %d, want 400", q, code)
		}
		if src.calls() != before {
			t.Errorf("%s: the source was called for a bad query", q)
		}
	}
	for method, want := range map[string]int{"POST": 405, "PUT": 405, "DELETE": 405} {
		for _, target := range []string{s4Page, s4JSON, s4Expand} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
			if rec.Code != want {
				t.Errorf("%s %s: %d, want %d", method, target, rec.Code, want)
			}
		}
	}
	for _, tc := range []struct {
		err  error
		code int
		body string
	}{{ErrBadCursor, 400, "bad cursor"}, {ErrCursorExpired, 400, "cursor_expired"}, {ErrNotFound, 404, ""}, {errors.New("native down"), 503, ""}} {
		src.build = func(TimelinePage) (Timeline, error) { return Timeline{}, tc.err }
		for _, target := range []string{s4Page, s4JSON, s4Expand} {
			code, body, hdr := v2Get(t, h, target)
			if code != tc.code || !strings.Contains(body, tc.body) {
				t.Errorf("%v on %s: %d %q, want %d %q", tc.err, target, code, body, tc.code, tc.body)
			}
			if tc.code == 503 && hdr.Get("Retry-After") == "" {
				t.Errorf("%s: a 503 without Retry-After", target)
			}
			if strings.Contains(body, "native down") {
				t.Errorf("%s: the error text reached the page", target)
			}
		}
	}
}

// the query reaches the Source as given: cursor, limit, and the archived filter.
func TestS4QueryReachesTheSource(t *testing.T) {
	src := s4Source(false)
	h := s4Handler(src, nil)
	v2Get(t, h, s4Page+"?before=eyJnIjoiMSJ9&limit=7&archived=1")
	v2Get(t, h, s4JSON)
	p := src.pages[0]
	if p.Before != "eyJnIjoiMSJ9" || p.Limit != 7 || !src.archived[0] || src.archived[1] {
		t.Errorf("page %+v archived %v", p, src.archived)
	}
	if src.pages[1].Before != "" || src.pages[1].Limit != 0 || src.pages[1].Expand != "" {
		t.Errorf("a plain request carried %+v", src.pages[1])
	}
	// the expand route asks for the item only
	v2Get(t, h, s4Expand)
	if got := src.pages[2]; got.Expand != "msg_a2:prt_a2" || got.Before != "" {
		t.Errorf("expand page %+v", got)
	}
	// the "older" link keeps the cursor and the archived filter
	_, html, _ := v2Get(t, h, s4Page+"?archived=1&limit=20")
	if !strings.Contains(html, `href="/session/opencode/ses_a/timeline?archived=1&amp;before=eyJnIjoiMSIsInMiOnt9fQ&amp;limit=20"`) {
		t.Errorf("the older-items link is missing or malformed")
	}
}

// the working-tree block is on the first page only and labelled; the unavailable and incomplete notes are shown.
func TestS4NotesForGapsAndSources(t *testing.T) {
	src := s4Source(false)
	src.build = func(p TimelinePage) (Timeline, error) {
		tl := s4Timeline(p.Redactor, false)
		tl.Unavailable = map[string]string{SourceNative: "native_unavailable"}
		tl.Incomplete = map[string]string{SourceNative: "history incomplete"}
		tl.NativeSkipped = 2
		if p.Before != "" {
			tl.WorkingTree = nil
		}
		return tl, nil
	}
	h := s4Handler(src, nil)
	_, first, _ := v2Get(t, h, s4Page)
	_, later, _ := v2Get(t, h, s4Page+"?before=eyJnIjoiMSJ9")
	if !strings.Contains(first, "working tree, not per turn") || strings.Contains(later, "working tree, not per turn") {
		t.Error("the working-tree block must be on the first page only")
	}
	for _, want := range []string{"native_unavailable", "history incomplete", "2 native messages"} {
		if !strings.Contains(first, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}

// a handler never writes into what a Source returned (a Source that caches its timeline would race otherwise), and the expand
// page caps and redacts an output whatever the Source did.
func TestS4HandlerDoesNotMutateTheSourcesTimelineAndCapsAnOutput(t *testing.T) {
	shared := s4Timeline(nil, true)
	before, _ := json.Marshal(shared)
	big := ExpandedItem{ID: "msg_a2", Role: "assistant", Parts: []ExpandedPart{{ID: "prt_a2", Type: "tool", Kind: "output", Tool: "bash",
		Text: strings.Repeat("x", 100_000) + plantedAnt}}}
	src := &tlSource{}
	src.build = func(p TimelinePage) (Timeline, error) {
		if p.Expand != "" {
			return Timeline{Expanded: &big}, nil
		}
		return shared, nil
	}
	h := s4Handler(src, nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v2Get(t, h, s4Page)
			v2Get(t, h, s4JSON)
		}()
	}
	wg.Wait()
	after, _ := json.Marshal(shared)
	if string(before) != string(after) {
		t.Error("the handler wrote into the timeline the Source returned")
	}
	_, ex, _ := v2Get(t, h, s4Expand)
	if len(ex) > 60_000 || strings.Count(ex, "xxxxxxxxxx") > TimelineTextBytes/10+1 {
		t.Errorf("the expand page is %d bytes: the output was not capped to %d", len(ex), TimelineTextBytes)
	}
	if !strings.Contains(ex, "truncated, ") {
		t.Error("the expand page does not say the output was truncated")
	}
}
