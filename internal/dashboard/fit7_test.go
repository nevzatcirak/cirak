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
		`>Merge</button> <a class="btn" href="https://github.com/acme/cirak/pull/7/files" rel="noopener noreferrer">See 3 files</a> <button class="btn btn--quiet" type="button" data-merge="decline"`,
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
	if !strings.Contains(b, `<a class="arow arow--ask" href="/projects/cirak/stuck-worker/hopper?tab=changes">`) || !strings.Contains(b, `<span class="sname">Hopper</span><span class="label">Pull request, all checks passed</span></span><span class="sval">Merge</span></a>`) {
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

func TestFit7WhereTheStartOfARunIsNotKnownNoMinutesAreWritten(t *testing.T) {
	b := fitGet(fitHandler(), "/projects/cirak")
	if regexp.MustCompile(`\d+ min`).MatchString(b[strings.Index(b, `<ul class="arows"`):]) || !strings.Contains(b, `<span class="sval">Working</span>`) {
		t.Error("a project row says minutes, or not Working")
	}
	if h := fitGet(fitHandler(), "/"); regexp.MustCompile(`\d+ min`).MatchString(h) {
		t.Error("Home says minutes")
	}
}
