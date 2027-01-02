package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// ONE-AGENT-2 (#3257): the page of an OpenCode agent, built from the session's row and its timeline.

type ocAgentSource struct {
	NullSource
	rows    []Session
	tl      map[string]Timeline
	tlErr   error
	tlCalls int
}

func (s *ocAgentSource) Sessions(ctx context.Context) ([]Session, error) { return s.rows, nil }
func (s *ocAgentSource) SessionDetail(ctx context.Context, harness, id string) (SessionDetail, error) {
	for _, r := range s.rows {
		if r.Harness == harness && r.ID == id {
			return SessionDetail{Session: r}, nil
		}
	}
	return SessionDetail{}, ErrNotFound
}
func (s *ocAgentSource) SessionTimeline(ctx context.Context, harness, id string, p TimelinePage) (Timeline, error) {
	s.tlCalls++
	if s.tlErr != nil {
		return Timeline{}, s.tlErr
	}
	return s.tl[id], nil
}

func ocMsg(role string, at time.Time, id string, parts ...PartLine) TimelineItem {
	return TimelineItem{Source: SourceNative, Kind: role + "_message", Time: at, ID: id, Pos: id, Message: &MessageItem{Role: role, Parts: parts}}
}

// the fixture: a session that works (a job, reads, a failed command, a plan, a sentence) and one that sleeps; newest message first, as the timeline is
func ocAgentFixture() *ocAgentSource {
	t0 := v6Clock.Add(-30 * time.Minute)
	work := Timeline{Items: []TimelineItem{
		ocMsg("assistant", t0.Add(9*time.Minute), "m6", PartLine{Type: "text", Text: "I am adding the cart total now."}, PartLine{Type: "tool", Tool: "edit", Title: "src/cart.go", Status: "completed"}),
		ocMsg("assistant", t0.Add(6*time.Minute), "m5", PartLine{Type: "tool", Tool: "bash", Title: "go test ./...", Status: "error"}, PartLine{Type: "tool", Tool: "todowrite", Status: "completed"}),
		ocMsg("assistant", t0.Add(3*time.Minute), "m4", PartLine{Type: "tool", Tool: "read", Title: "src/cart.go", Status: "completed"}, PartLine{Type: "tool", Tool: "grep", Status: "completed"}),
		ocMsg("user", t0, "m3", PartLine{Type: "text", Text: "Fix the cart total"}),
	}}
	return &ocAgentSource{
		rows: []Session{
			{Harness: "opencode", ID: "ses_w", Title: "Fix the cart total", Root: "/srv/shop/cart-api", State: "running", LastActivity: v6Clock, Created: t0},
			{Harness: "opencode", ID: "ses_s", Title: "Old chore", Root: "/srv/shop/cart-api", State: "idle", LastActivity: v6Clock.Add(-72 * time.Hour), Created: t0.Add(-100 * time.Hour)},
		},
		tl: map[string]Timeline{"ses_w": work, "ses_s": {Items: []TimelineItem{ocMsg("user", v6Clock.Add(-73*time.Hour), "s1", PartLine{Type: "text", Text: "Tidy the logs"})}}},
	}
}

func ocAgentGet(t *testing.T, src Source, target, lang string) (int, string) {
	t.Helper()
	h := NewHandlerOptions(src, nil, Options{Now: func() time.Time { return v6Clock }, Projects: quietPages{list: v6Model(), one: v6Model()}})
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if lang != "" {
		req.Header.Set(langHeader, lang)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func TestAnOpenCodeAgentHasTheAgentsPageWithItsStepsInOurWords(t *testing.T) {
	code, b := ocAgentGet(t, ocAgentFixture(), "/session/opencode/ses_w", "")
	if code != 200 {
		t.Fatalf("%d: %s", code, b)
	}
	wantAll(t, "the agent's page", b, `<h1 id="h-main">`, `class="face face--big"`, `<p class="agent-state">Working`, `id="as-list"`, `data-st="files"`, `data-st="command"`, `data-st="think"`,
		"Read 2 files", "Ran a command, it did not work", "Made a plan", "Wrote cart.go", "I am adding the cart total now.", "Fix the cart total", "OpenCode", `href="/session/opencode/ses_w/details"`, `id="agent-live"`, `data-href="/session/opencode/ses_w"`)
	// the name is of the list, and the place is the folder
	name := regexp.MustCompile(`<h1 id="h-main">([^<]*)</h1>`).FindStringSubmatch(b)
	if name == nil || strings.Contains(name[1], "Fix") || strings.HasPrefix(name[1], "ses_") || name[1] == "OpenCode" {
		t.Errorf("the name: %v", name)
	}
	wantAll(t, "the place", b, `<a href="/">cart-api</a>`)
	// nothing of the session's own words: no id, no "Unknown"; what only the session page holds is under Technical details
	outside := regexp.MustCompile(`(?s)<script[^>]*>.*?</script>`).ReplaceAllString(b[:strings.Index(b, `<details class="atech">`)], "")
	for _, bad := range []string{"ses_w", "Unknown", "unknown", "turn list"} {
		if strings.Contains(strings.ReplaceAll(strings.ReplaceAll(outside, `/session/opencode/ses_w`, ""), `ses_w"`, ""), bad) {
			t.Errorf("the open page has %q", bad)
		}
	}
	if strings.Contains(b, "go test ./...") {
		t.Error("a command is in the page's own answer")
	}
}

func TestAnOpenCodeAgentThatSleepsSaysSoInOurWords(t *testing.T) {
	_, b := ocAgentGet(t, ocAgentFixture(), "/session/opencode/ses_s", "")
	wantAll(t, "the sleeping agent", b, `<p class="agent-state">Asleep`, `<time datetime="2026-12-28T12:00:00Z"`, "Tidy the logs")
	wantNone(t, "the sleeping agent", b, "Working", "Unknown")
}

func TestAnOpenCodeAgentsPageIsInTurkishToo(t *testing.T) {
	_, b := ocAgentGet(t, ocAgentFixture(), "/session/opencode/ses_w", "tr")
	wantAll(t, "the Turkish page", b, `<html lang="tr">`, "Çalışıyor", "Adım adım", "Komut çalıştırdı, olmadı", "Teknik ayrıntılar", "Oturumun kendi sayfası")
	wantNone(t, "the Turkish page", b, "Step by step", "Ran a command", "Technical details")
}

func TestTheOldSessionPageOfAnOpenCodeAgentIsItsTechnicalDetails(t *testing.T) {
	src := ocAgentFixture()
	code, b := ocAgentGet(t, src, "/session/opencode/ses_w/details", "")
	if code != 200 || strings.Contains(b, `id="as-list"`) {
		t.Errorf("the session's own page: %d, the agent's page: %v", code, strings.Contains(b, `id="as-list"`))
	}
	// an archived session keeps the old page; an unknown one is a 404; a timeline that cannot be read is no reason to refuse the page
	if code, b := ocAgentGet(t, src, "/session/opencode/ses_w?archived=1", ""); code != 200 || strings.Contains(b, `id="as-list"`) {
		t.Errorf("archived: %d", code)
	}
	if code, _ := ocAgentGet(t, src, "/session/opencode/ses_none", ""); code != 404 {
		t.Errorf("unknown: %d", code)
	}
	src.tlErr = context.DeadlineExceeded
	code, b = ocAgentGet(t, src, "/session/opencode/ses_w", "")
	wantAll(t, "a page whose timeline could not be read", b, `<h1 id="h-main">`, "Nothing is recorded")
	if code != 200 {
		t.Errorf("unreadable timeline: %d", code)
	}
}

func TestTheTimelineBecomesRunsOfTheAgentsModel(t *testing.T) {
	src := ocAgentFixture()
	m := transcriptFromTimeline(src.tl["ses_w"].Items, false)
	if len(m.Runs) != 1 || m.Runs[0].Prompt != "Fix the cart total" || len(m.Runs[0].Items) != 6 || m.Partial {
		t.Fatalf("model: %+v", m)
	}
	if !m.Runs[0].Ended.Equal(src.tl["ses_w"].Items[0].Time) || !m.Runs[0].Started.Equal(src.tl["ses_w"].Items[3].Time) {
		t.Errorf("the run's start and end: %v %v", m.Runs[0].Started, m.Runs[0].Ended)
	}
	want := []struct{ kind, tool, path, outcome string }{{ItemTool, "Read", "src/cart.go", ""}, {ItemTool, "Glob", "", ""}, {ItemTool, "Bash", "", OutcomeError}, {ItemTool, "TodoWrite", "", ""}, {ItemProse, "", "", ""}, {ItemTool, "Edit", "src/cart.go", ""}}
	for i, w := range want {
		if it := m.Runs[0].Items[i]; it.Kind != w.kind || it.Tool != w.tool || it.Path != w.path || it.Outcome != w.outcome {
			t.Errorf("item %d: %+v, want %+v", i, it, w)
		}
	}
	// a window that begins in the middle of a turn: its steps have a run of no known start, and the model says it is partial
	mid := transcriptFromTimeline(src.tl["ses_w"].Items[:2], true)
	if len(mid.Runs) != 1 || !mid.Partial || !mid.Runs[0].Started.IsZero() {
		t.Errorf("a partial window: %+v", mid)
	}
}

var visibleScripts = regexp.MustCompile(`(?s)<script[^>]*>.*?</script>`)

// D267 point 6: the test that walks every page. Every page that names an OpenCode agent is followed from Home, and every row of the source is walked too (History and the Sessions list are V6-4), in both languages: each link answers, the agent's page is the one
// page (the steps list, the four states' words, the session's own page only under Technical details), and no visible text says "Unknown".
func TestEveryPageOfAnOpenCodeAgentIsWalkedInBothLanguages(t *testing.T) {
	states := map[string][]string{"en": {"Working", "Waiting for you", "Finished", "Asleep"}, "tr": {"Çalışıyor", "Sizi bekliyor", "Bitti", "Uykuda"}}
	bad := map[string][]string{"en": {"Unknown", "unknown"}, "tr": {"Bilinmiyor", "bilinmiyor", "Unknown"}}
	href := regexp.MustCompile(`href="(/session/opencode/[A-Za-z0-9_]+)"`)
	for _, lang := range []string{"en", "tr"} {
		src := ocAgentFixture()
		seen := map[string]bool{}
		for _, start := range []string{"/"} {
			code, b := ocAgentGet(t, src, start, lang)
			if code != 200 {
				t.Fatalf("%s %s: %d", lang, start, code)
			}
			for _, m := range href.FindAllStringSubmatch(b, -1) {
				seen[m[1]] = true
			}
			text := visibleScripts.ReplaceAllString(b, "")
			for _, w := range bad[lang] {
				if strings.Contains(text, w) {
					t.Errorf("%s %s says %q", lang, start, w)
				}
			}
		}
		if len(seen) == 0 {
			t.Fatalf("%s: Home links no OpenCode agent", lang)
		}
		for _, r := range src.rows {
			seen["/session/opencode/"+r.ID] = true
		}
		for h := range seen {
			code, b := ocAgentGet(t, src, h, lang)
			text := visibleScripts.ReplaceAllString(b, "")
			if code != 200 || !strings.Contains(b, `id="as-list"`) && !strings.Contains(b, `id="asteps"`) || !strings.Contains(b, h+"/details") || !strings.Contains(b, `<html lang="`+lang+`">`) {
				t.Errorf("%s %s: %d, not the agent's page", lang, h, code)
			}
			st := regexp.MustCompile(`<p class="agent-state">([^<.]*)`).FindStringSubmatch(text)
			ok := false
			for _, w := range states[lang] {
				ok = ok || st != nil && strings.HasPrefix(st[1], w)
			}
			if !ok {
				t.Errorf("%s %s: the state %q is not one of the four", lang, h, st)
			}
			for _, w := range bad[lang] {
				if strings.Contains(text, w) {
					t.Errorf("%s %s says %q", lang, h, w)
				}
			}
			if dc, db := ocAgentGet(t, src, h+"/details", lang); dc != 200 || strings.Contains(db, `id="as-list"`) {
				t.Errorf("%s %s/details: %d", lang, h, dc)
			}
		}
	}
}
