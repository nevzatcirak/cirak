package dashboard

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// CONSOLE-FIT-7 (D190): the last differences on Home and a project.

func TestFit7TheMergeCardSaysOneSentenceAndFoldsTheRest(t *testing.T) {
	b := fitGet(fitHandler(), "/")
	i := strings.Index(b, `<h2 class="need-title">Hopper fixed the stuck worker</h2>`)
	if i < 0 {
		t.Fatal("no merge card")
	}
	card := b[i:]
	card = card[:strings.Index(card, "</li>")]
	for _, want := range []string{
		`<p class="need-sub">All checks passed. The pull request changes 3 files in cirak.</p>`,
		`>Merge</button> <a class="btn" href="https://github.com/acme/cirak/pull/7/files" rel="noopener noreferrer">See 3 files</a></p>`,
		`<p class="decline"><button class="btn-quiet" type="button" data-merge="decline"`,
		`<details class="rest need-checks"><summary>What Cirak checks</summary><p class="label">All the checks Cirak can read passed. Cirak checks it all again when you press Merge. Commit <code>0123456</code></p></details>`,
	} {
		if !strings.Contains(card, want) {
			t.Errorf("the card lacks %q", want)
		}
	}
	// the long sentence and the commit are only inside the closed piece
	out := strings.Replace(card, card[strings.Index(card, `<details class="rest need-checks">`):strings.Index(card, "</details>")], "", 1)
	if strings.Contains(out, "Cirak checks it all again") || strings.Contains(out, "Commit <code>") || strings.Contains(card, `need-checks" open`) {
		t.Error("the long sentence or the commit is outside the closed piece, or it is open")
	}
}

func TestFit7AProjectsWaitingRequestIsTheYellowRowWithMergeAtTheRight(t *testing.T) {
	b := fitGet(fitHandler(), "/projects/cirak")
	if !strings.Contains(b, `<a class="arow arow--ask" href="/projects/cirak/stuck-worker/hopper?tab=changes">`) || !strings.Contains(b, `<span class="sname">Hopper</span><span class="akind" lang="en">Fixes</span><span class="label">Pull request, all checks passed</span></span><span class="sval">Merge</span></a>`) {
		t.Error("Hopper's row is not the one that opens the Changes tab with Merge at the right")
	}
	if strings.Count(b, "arow--ask") != 1 {
		t.Error("another row is marked as waiting")
	}
	if !strings.Contains(readCSS(t, embeddedCSS), ".arow--ask .face { background: var(--attention); }") {
		t.Error("the round of that row is not yellow")
	}
}

func TestFit7TheLineUnderTheProjectsNameIsCloseAndHasNoRunningAndOnlyADifferentRepository(t *testing.T) {
	b := fitGet(fitHandler(), "/projects/cirak")
	if !strings.Contains(b, `<p class="label pj-sub">2 workspaces, 4 agents</p>`) {
		t.Errorf("the line under the name: %s", b[strings.Index(b, `class="label pj-sub"`):][:120])
	}
	if !strings.Contains(readCSS(t, embeddedCSS), ".pj-sub { margin-top: calc(-1 * var(--space-2)); }") {
		t.Error("the line is not close to the name")
	}
	if r := remoteNotName("cirak", "acme/cirak"); r != "" {
		t.Errorf("the repository with the project's own name is said: %q", r)
	}
	if r := remoteNotName("cirak", "acme/other"); r != "acme/other" {
		t.Errorf("another repository is not said: %q", r)
	}
	m := fitProjects(time.Date(2026, 12, 29, 21, 0, 0, 0, time.UTC))
	m.Rows[0].Remote = "acme/other"
	w := httptest.NewRecorder()
	NewHandlerOptions(&fakeSource{rows: fitSessions()}, nil, Options{Projects: fakeProjectPages{m: m}}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects/cirak", nil))
	if !strings.Contains(w.Body.String(), `2 workspaces, 4 agents · acme/other</p>`) {
		t.Error("a repository of another name is not said")
	}
}

func TestFit7WorkspacesIsAtTheFootOfTheListPageOnly(t *testing.T) {
	h := fitHandler()
	for p, want := range map[string]bool{"/projects": true, "/projects/cirak": false, "/projects/cirak/stuck-worker/hopper": false, "/settings/publishing": false} {
		if got := strings.Contains(fitGet(h, p), `id="projects-foot"`); got != want {
			t.Errorf("%s: foot = %v, want %v", p, got, want)
		}
	}
}

func TestFit7AProjectRowSaysMinutesWhereTheStartIsKnown(t *testing.T) {
	b := fitGet(fitHandler(), "/projects/cirak")
	rows := b[strings.Index(b, `<ul class="arows"`):]
	if n := len(regexp.MustCompile(`<span class="sval">\d+ min</span>`).FindAllString(rows, -1)); n != 1 || !strings.Contains(rows, `<span class="sval">14 min</span>`) {
		t.Errorf("%d rows say minutes, want 1 (Kindi's 14 min)", n)
	}
}

// FIT-FINAL: the merge card's "What Cirak checks" and its Decline are ONE piece on Home and on an agent's Changes tab: the same markup, the same words, and Decline is the quiet text button
// that starts at the left edge (no padding of a framed button) in both.
func TestFitFinalTheMergeCardPiecesAreTheSameOnHomeAndOnChanges(t *testing.T) {
	home := fitGet(fitHandler(), "/")
	o := Options{}
	changes := fit2Get(t, fit2Source(fit2Model()), fit3Model(fit3Ask("pending")), o, "/projects/login-keycloak/main/kindi?tab=changes")
	piece := func(b, from, to string) string {
		i := strings.Index(b, from)
		if i < 0 {
			return ""
		}
		j := strings.Index(b[i:], to)
		if j < 0 {
			return ""
		}
		return b[i : i+j+len(to)]
	}
	for name, p := range map[string][2]string{"What Cirak checks": {`<details class="rest need-checks">`, `</details>`}, "Decline": {`<p class="decline">`, `</p>`}} {
		h, c := piece(home, p[0], p[1]), piece(changes, p[0], p[1])
		if h == "" || c == "" {
			t.Fatalf("%s: home %q changes %q", name, h, c)
		}
		// the pieces differ only in the request they name (the commit and the ids), never in shape
		norm := func(s string) string {
			for _, id := range []string{"0123456789abcdef0123456789abcdef", askID} {
				s = strings.ReplaceAll(s, id, "ID")
			}
			return regexp.MustCompile(`data-project="[^"]*"`).ReplaceAllString(s, `data-project="P"`)
		}
		if norm(h) != norm(c) {
			t.Errorf("%s is not one piece:\nhome    %s\nchanges %s", name, h, c)
		}
	}
	css := readCSS(t, embeddedCSS)
	if strings.Contains(css, ".btn--quiet") || strings.Contains(css, ".merge-why") {
		t.Error("a second Decline or checks style is back in the stylesheet")
	}
	if !strings.Contains(css, ".btn-quiet { min-height: var(--hit); border: 0; background: none;") {
		t.Error("Decline is not the unframed text button")
	}
}

// FIT-FINAL: a bar too short for its words shows none. The server cannot know the width of the lane, so every word of a bar starts hidden (no script: no words, never cut ones, the
// list below has them) and the script shows exactly those whose whole text fits the segment, again on a resize and when the font has loaded.
func TestFitFinalTheWordsOfABarStartHiddenAndTheScriptShowsOnlyWholeOnes(t *testing.T) {
	body := fitGet(fitHandler(), "/history")
	n := strings.Count(body, `<text class="hseg-words"`)
	if n == 0 || n != strings.Count(body, `<text class="hseg-words" visibility="hidden" `) {
		t.Errorf("%d bar words, %d of them hidden at the start", n, strings.Count(body, `visibility="hidden" x="6"`))
	}
	js := mustAsset(t, "assets/dashboard-time.js")
	for _, want := range []string{"getComputedTextLength()+12>", "getBoundingClientRect().width", "'hidden':'visible'", "addEventListener('resize',b)", "fonts.ready.then(b)"} {
		if !strings.Contains(js, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	// the day line and "Another day" are one row; the open picker takes its own row
	if !strings.Contains(body, `<div class="hist-meta"><p class="label hist-date"`) || !strings.Contains(body, `</form></details></div>`) {
		t.Error("the day and Another day are not one row")
	}
	css := mustAsset(t, "assets/dashboard.css")
	for _, want := range []string{".hist-meta { display: flex; flex-wrap: wrap; align-items: baseline;", ".hist-pick[open] { flex-basis: 100%; }", "font: inherit; padding: 0 var(--space-3); cursor: pointer; border-radius: var(--space-2); }"} {
		if !strings.Contains(css, want) {
			t.Errorf("the stylesheet lacks %q", want)
		}
	}
}

// FIT-FINAL: an agent's page has no white strip: the tinted block starts right under the header (the main's top padding goes) and runs to the page's side margins, which are 6 % of the
// width (at least 1 rem) like the frame's.
func TestFitFinalTheAgentsTintedBlockHasNoWhiteStripAroundIt(t *testing.T) {
	css := mustAsset(t, "assets/dashboard.css")
	for _, want := range []string{
		".agent-top { margin-inline: calc(-1 * var(--side)); padding: 0 var(--side) 18px; background: var(--tint-info); }",
		"main:has(.agent-top) { padding-top: 0; }",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("the stylesheet lacks %q", want)
		}
	}
}
