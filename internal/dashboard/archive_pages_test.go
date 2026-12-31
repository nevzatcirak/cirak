package dashboard

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/i18n"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ARCHIVE-PAGES (task #2722 items 2 to 4, D213): G-Archive from an agent's page, G-Cleanup from the project, G-Archived; nothing is typed, the page is the second yes.

type fakeArchived struct {
	fakeProjectPages
	list map[string][]ArchivedAgent
	err  error
}

func (f fakeArchived) ArchivedAgents(_ context.Context, project string) ([]ArchivedAgent, error) {
	return f.list[project], f.err
}

func apSource(on bool) fakeArchived {
	m := gpModel()
	m.ArchiveOn = on
	return fakeArchived{fakeProjectPages: fakeProjectPages{m: m}, list: map[string][]ArchivedAgent{"api": {
		{Name: "sinan", Workspace: "old-tests", At: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC), Bytes: 3 << 20},
		{Name: "bir", Workspace: "main", At: time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC), Bytes: 1 << 20},
	}}}
}

func apGet(t *testing.T, src ProjectPagesSource, path, lang string) (int, string) {
	t.Helper()
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: src, Now: func() time.Time { return gpNow }})
	req := httptest.NewRequest("GET", path, nil)
	if lang != "" {
		req.Header.Set(langHeader, lang)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

const (
	apKept = "Its commits, its changes and new files, and what it said (its transcripts), in an export on this server, until it is deleted by hand."
	apGone = "Files that git ignores, such as .env, downloads and build outputs; linked worktrees, hooks, the reflog and the repository&#39;s own settings."
)

func TestTheArchivePageOfOneAgentAsksNothingTyped(t *testing.T) {
	code, b := apGet(t, apSource(true), "/projects/api/old-tests/hopper/archive", "")
	if code != 200 {
		t.Fatalf("%d", code)
	}
	wantAll(t, "G-Archive", b, `<h1 id="h-main">Archive Hopper?</h1>`, `<span class="sname">Last job</span><span class="sval">Fixed the menu on small phones</span>`,
		`<span class="sname">Worked</span><span class="sval">28 Dec</span>`, apKept, apGone,
		`<li data-arch-row data-ws="ws_bbbbbbbbbbbbbbbbbbbbbbbbbb" data-agent="hopper">`, `<button class="btn btn--primary" type="button" data-arch-go`, `>Archive Hopper</button>`,
		`<a class="btn" href="/projects/api/old-tests/hopper">Cancel</a>`, `src="/dashboard-agents.js"`)
	wantNone(t, "G-Archive", b, "<input", "Type hopper")
	// a running workspace: the reason, no button
	_, b = apGet(t, apSource(true), "/projects/api/redesign-home/nightingale/archive", "")
	wantAll(t, "G-Archive of a running workspace", b, "Stop the workspace first.")
	wantNone(t, "G-Archive of a running workspace", b, "data-arch-go")
	// archiving off: said, no button
	_, b = apGet(t, apSource(false), "/projects/api/old-tests/hopper/archive", "")
	wantAll(t, "G-Archive off", b, "Archiving is not switched on")
	wantNone(t, "G-Archive off", b, "data-arch-go")
	for _, p := range []string{"/projects/api/old-tests/nobody/archive", "/projects/nope/old-tests/hopper/archive"} {
		if code, _ := apGet(t, apSource(true), p, ""); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
}

func TestTheCleanupPageArchivesSeveralOneAfterAnother(t *testing.T) {
	_, b := apGet(t, apWork(), "/projects/api/cleanup", "") // FIX-2847: bir changed nothing (ticked), iki has files not committed (not ticked)
	wantAll(t, "G-Cleanup", b, `<h1 id="h-main">Clean up</h1>`, "These agents have not worked for 7 days. Tick the ones you are done with: one whose work is not saved on GitHub, or not known, is not ticked.",
		`<li data-arch-row data-ws="ws_bbbbbbbbbbbbbbbbbbbbbbbbbb" data-agent="bir">`, `<li data-arch-row data-ws="ws_bbbbbbbbbbbbbbbbbbbbbbbbbb" data-agent="iki">`,
		`<span class="label">No job yet, 20 Dec</span>`, ">Archive 1 agent</button>", `<a class="btn" href="/projects/api">Cancel</a>`,
		"Their commits, their changes and new files, and what they said (their transcripts), in an export on this server, until it is deleted by hand.",
		"You may leave this page: nothing is lost. The agent being archived is either archived or left as it was; the ones after it are not started.")
	wantNone(t, "G-Cleanup", b, `data-agent="hopper"`, `data-agent="kindi"`, `type="text"`)
	m := gpModel()
	m.ArchiveOn = true
	m.Rows[0].Workspaces[1].Agents = m.Rows[0].Workspaces[1].Agents[:1]
	if _, b := apGet(t, fakeProjectPages{m: m}, "/projects/api/cleanup", ""); !strings.Contains(b, "No agent of this project has gone 7 days without work.") || strings.Contains(b, "data-arch-go") {
		t.Error("an empty clean-up page")
	}
}

func TestTheArchivedPageListsDateAndSizeWithoutAButton(t *testing.T) {
	_, b := apGet(t, apSource(true), "/projects/api/archived", "")
	wantAll(t, "G-Archived", b, `<h1 id="h-main">Archived agents</h1>`, "2 agents, 4 MB on this server.",
		`<span class="sname">Bir</span><span class="akind">Agent</span><span class="label">Archived 29 Dec, 1 MB</span>`,
		`<span class="sname">Sinan</span><span class="akind" lang="en">Architecture</span><span class="label">Archived 20 Dec, 3 MB</span>`,
		`<span class="sname">Delete by itself</span><span class="sval">Never</span>`)
	wantNone(t, "G-Archived", b, "Download", "<button")
	if b := strings.Index(b, ">Bir<"); b < 0 || b > strings.Index(apBody(t), ">Sinan<") {
		t.Error("the newest archive does not stand first")
	}
	if code, _ := apGet(t, fakeProjectPages{m: gpModel()}, "/projects/api/archived", ""); code != 404 {
		t.Error("a source without archives has an archived page")
	}
}

func apBody(t *testing.T) string {
	_, b := apGet(t, apSource(true), "/projects/api/archived", "")
	return b
}

func TestTheProjectPageLinksItsCleanupAndArchivedAndNoLongerAsksANameTyped(t *testing.T) {
	_, b := apGet(t, apSource(true), "/projects/api", "")
	wantAll(t, "G-Project", b, `<li><a class="srow pj-cleanup" href="/projects/api/cleanup"><span class="sname">Clean up</span>`,
		`<li><a class="srow pj-archived" href="/projects/api/archived"><span class="sname">Archived agents</span><span class="sval">2</span>`)
	wantNone(t, "G-Project", b, "data-arch-in", "Type hopper", "<input id=\"ar-")
	// the agent's page offers the archive page
	_, b = apGet(t, apSource(true), "/projects/api/old-tests/hopper", "")
	wantAll(t, "the agent's page", b, `href="/projects/api/old-tests/hopper/archive"`)
}

func TestTheArchivePagesInTurkish(t *testing.T) {
	_, b := apGet(t, apSource(true), "/projects/api/old-tests/hopper/archive", "tr")
	wantAll(t, "G-Archive tr", b, "Hopper arşivlensin mi?", ">Arşivle: Hopper</button>", ">Vazgeç</a>", "Son iş", "Çalıştı")
	wantNone(t, "G-Archive tr", b, "Archive Hopper", "Last job", "Kept", "Gone")
	_, b = apGet(t, apWork(), "/projects/api/cleanup", "tr")
	wantAll(t, "G-Cleanup tr", b, "Temizlik", ">1 ajanı arşivle</button>", "İşi: hiçbir şey değiştirmedi.", "İşi: 2 dosya commit edilmedi", `aria-label="Arşivle: Bir" checked`)
	_, b = apGet(t, apSource(true), "/projects/api/archived", "tr")
	wantAll(t, "G-Archived tr", b, "Arşivlenen ajanlar", "Kendiliğinden silinir", "Asla")
}

// A Bridge without archives (no artifact directory) has no G-Archived page and no row; one whose archives cannot be read says so on the page and draws no link.
func TestNoArchivesNoPageAndAnUnreadableListIsSaid(t *testing.T) {
	src := apSource(true)
	src.err = ErrNoArchives
	if code, _ := apGet(t, src, "/projects/api/archived", ""); code != 404 {
		t.Errorf("no archives: %d", code)
	}
	if _, b := apGet(t, src, "/projects/api", ""); strings.Contains(b, "pj-archived") {
		t.Error("no archives, yet a row")
	}
	src.err = context.DeadlineExceeded
	if _, b := apGet(t, src, "/projects/api/archived", ""); !strings.Contains(b, "The archives could not be read just now.") {
		t.Error("an unreadable list is not said")
	}
	if _, b := apGet(t, src, "/projects/api", ""); strings.Contains(b, `href="/projects/api/archived"`) {
		t.Error("an unreadable list has a link")
	}
}

// Mutants of review: the bounds of the clean-up list, of a size and of the count, and the agent page's link only where archiving is on.
func TestTheArchivePagesBounds(t *testing.T) {
	src := apWork()
	m := &src.m
	m.Rows[0].Workspaces[1].Agents[2].Work = &AgentWork{Changed: true} // iki's work is on GitHub too: two ticked
	m.Rows[0].Workspaces[1].Agents = append(m.Rows[0].Workspaces[1].Agents, ProjectAgentRow{Name: "popper", Directory: "/work/popper", LastRun: gpNow.Add(-5 * 24 * time.Hour)})
	m.Rows[0].Workspaces[0].Agents[0].LastRun = gpNow.Add(-10 * 24 * time.Hour) // kindi works now, with an old last run
	m.Rows[0].Workspaces[0].Agents[1].LastRun = gpNow.Add(-9 * 24 * time.Hour)  // nightingale: old, in a running workspace
	_, b := apGet(t, src, "/projects/api/cleanup", "")
	wantAll(t, "G-Cleanup", b, `<span class="sname">Nightingale</span>`, "Stop the workspace first.", ">Archive 2 agents</button>")
	wantNone(t, "G-Cleanup", b, `data-agent="popper"`, `<span class="sname">Kindi</span>`, `data-agent="nightingale"`)
	for in, want := range map[int64]string{1 << 10: "1 MB", 3<<20 - 1<<18: "3 MB", 3<<20 - 3<<18: "2 MB", 5 << 30: "5.0 GB"} {
		if got := archSize(i18n.EN, in); got != want {
			t.Errorf("archSize(%d) = %q, want %q", in, got, want)
		}
	}
	empty := apSource(true)
	empty.list = map[string][]ArchivedAgent{}
	if _, b := apGet(t, empty, "/projects/api", ""); strings.Contains(b, "pj-archived") {
		t.Error("no archived agent, yet a row")
	}
	if _, b := apGet(t, apSource(false), "/projects/api/old-tests/hopper", ""); strings.Contains(b, "/archive\"") {
		t.Error("an archive link where archiving is off")
	}
}
