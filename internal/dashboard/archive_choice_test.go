package dashboard

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/owner"
)

// FIX-2847 (task #2863, D235 on E's P2-1 and P2-2 of #2851): the clean-up page lets the person choose, a box for each agent, ticked for those whose work is on GitHub or who changed
// nothing, not ticked for those with work that is not saved there or whose work is not known; the yes covers exactly the ticked ones; each archive page says "its work" before the yes;
// who may not archive sees no button.

// apWork gives the old agents of old-tests what their work is: bir changed nothing, iki has two files not committed, hopper's work is on GitHub; the rest is not known.
func apWork() fakeArchived {
	src := apSource(true)
	ag := src.m.Rows[0].Workspaces[1].Agents
	ag[0].Work = &AgentWork{Changed: true}           // hopper: everything on GitHub
	ag[1].Work = &AgentWork{}                        // bir: changed nothing
	ag[2].Work = &AgentWork{Changed: true, Files: 2} // iki: 2 files not committed
	return src
}

func TestTheCleanupPageTicksOnlyTheAgentsWhoseWorkIsSaved(t *testing.T) {
	_, b := apGet(t, apWork(), "/projects/api/cleanup", "")
	wantAll(t, "G-Cleanup with a choice", b,
		`<input type="checkbox" data-arch-tick aria-label="Archive Bir" checked>`,
		`<input type="checkbox" data-arch-tick aria-label="Archive Iki">`,
		`<span class="label">Its work: it changed nothing.</span>`, `<span class="label">Its work: 2 files not committed</span>`,
		">Archive 1 agent</button>", `&#34;go1&#34;:&#34;Archive 1 agent&#34;`, `&#34;goN&#34;:&#34;Archive {n} agents&#34;`, `&#34;go0&#34;:&#34;Tick the agents to archive&#34;`)
	wantNone(t, "G-Cleanup with a choice", b, `aria-label="Archive Iki" checked`)
	// nothing known of the work: not ticked, and said
	_, b = apGet(t, apSource(true), "/projects/api/cleanup", "")
	wantAll(t, "G-Cleanup, work not known", b, `aria-label="Archive Bir">`, `aria-label="Archive Iki">`,
		"Its work: not known: the console cannot see yet whether it has files not committed.",
		`type="button" data-arch-go disabled>Tick the agents to archive</button>`)
	wantNone(t, "G-Cleanup, work not known", b, " checked>")
}

func TestTheArchivePageOfOneAgentSaysItsWorkBeforeTheYes(t *testing.T) {
	for agent, want := range map[string]string{"hopper": "Everything is on GitHub.", "bir": "It changed nothing.", "iki": "2 files not committed"} {
		_, b := apGet(t, apWork(), "/projects/api/old-tests/"+agent+"/archive", "")
		wantAll(t, "G-Archive of "+agent, b, `<span class="sname">Its work</span><span class="sval">`+want+`</span>`)
		if strings.Index(b, "Its work") > strings.Index(b, "data-arch-go") {
			t.Errorf("%s: its work is said after the yes", agent)
		}
	}
	src := apWork()
	src.m.Rows[0].Workspaces[1].Agents[2].Work = &AgentWork{Changed: true, Files: 1, Unpublished: 3}
	_, b := apGet(t, src, "/projects/api/old-tests/iki/archive", "")
	wantAll(t, "files and commits", b, `<span class="sval">1 file not committed, 3 commits not on GitHub</span>`)
	_, b = apGet(t, apSource(true), "/projects/api/old-tests/hopper/archive", "")
	wantAll(t, "work not known", b, `<span class="sname">Its work</span><span class="sval">Not known: the console cannot see yet whether it has files not committed.</span>`)
	_, b = apGet(t, apWork(), "/projects/api/old-tests/iki/archive", "tr")
	wantAll(t, "the Turkish work", b, `<span class="sname">İşi</span><span class="sval">2 dosya commit edilmedi</span>`)
}

// A person who may see the project's state but may not archive (the access table's archive write) sees no button and no box, and is told why.
func TestWhoMayNotArchiveSeesNoButton(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(operator string) string { return operator }
	get := func(op, path string) string {
		h := NewHandlerOptions(NullSource{}, nil, Options{Projects: apWork(), Now: func() time.Time { return gpNow }})
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set(operatorHeader, op)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req.WithContext(context.Background()))
		return w.Body.String()
	}
	for _, path := range []string{"/projects/api/cleanup", "/projects/api/old-tests/iki/archive"} {
		if b := get(owner.Fixed, path); !strings.Contains(b, "data-arch-go") {
			t.Errorf("%s: the owner has no button", path)
		}
		b := get("bob", path)
		wantNone(t, "bob's "+path, b, "data-arch-go", "data-arch-tick", "data-arch-row", "dashboard-agents.js")
		wantAll(t, "bob's "+path, b, "You may see these agents, not archive them.")
	}
}

// E's P3-1 of #2851: the surviving mutants M5 to M8.
func TestTheArchivePagesNameShapesCapAndOwnDirectory(t *testing.T) {
	// M5: a workspace named like a project write word is never an archive page
	for _, w := range []string{"onboard", "limits", "publish"} {
		if _, _, _, _, ok := archivePath("api/" + w + "/kindi/archive"); ok {
			t.Errorf("%s read as a workspace of an archive page", w)
		}
	}
	if k, p, ws, a, ok := archivePath("api/old-tests/iki/archive"); !ok || k != archKindOne || p != "api" || ws != "old-tests" || a != "iki" {
		t.Error("the archive page of one agent")
	}
	// M6: an archived entry whose name is not an agent's is not listed; M7: at most 200 rows
	src := apSource(true)
	list := []ArchivedAgent{{Name: "../etc", At: gpNow, Bytes: 1}, {Name: "Bad", At: gpNow, Bytes: 1}, {Name: "<b>x</b>", At: gpNow, Bytes: 1}}
	for i := 0; i < maxArchivedRows+5; i++ {
		list = append(list, ArchivedAgent{Name: "a" + strings.Repeat("b", i%10), At: gpNow.Add(-time.Duration(i) * time.Minute), Bytes: 1 << 20})
	}
	src.list = map[string][]ArchivedAgent{"api": list}
	_, b := apGet(t, src, "/projects/api/archived", "")
	if n := strings.Count(b, `<li><div class="arow">`); n != maxArchivedRows {
		t.Errorf("%d archived rows, want the cap %d", n, maxArchivedRows)
	}
	wantNone(t, "the archived list", b, "../etc", ">Bad<", "&lt;b&gt;")
	// M8: an agent without a directory of its own (the one agent of a workspace made before agents) is never offered by the clean-up page
	src = apSource(true)
	src.m.Rows[0].Workspaces[1].Agents = append(src.m.Rows[0].Workspaces[1].Agents, ProjectAgentRow{Name: "eski", Directory: "/work", LastRun: gpNow.Add(-30 * 24 * time.Hour)})
	_, b = apGet(t, src, "/projects/api/cleanup", "")
	wantNone(t, "the clean-up page", b, `>Eski<`, `data-agent="eski"`)
}

// E's P3-3 of #2851: an agent's job title is the agent's text; the archive pages escape it.
func TestTheArchivePagesEscapeAnAgentsText(t *testing.T) {
	src := apWork()
	for i := range src.m.Rows[0].Workspaces[1].Agents {
		src.m.Rows[0].Workspaces[1].Agents[i].Title = `"><script>alert(1)</script><img src=x onerror=alert(2)>`
	}
	for _, path := range []string{"/projects/api/cleanup", "/projects/api/old-tests/iki/archive"} {
		_, b := apGet(t, src, path, "")
		wantNone(t, path, b, "<script>alert", "<img src=x")
	}
}

// Committed work that is not on GitHub is not saved: its box is not ticked, and the page says how many commits.
func TestCommitsNotOnGitHubAreNotSaved(t *testing.T) {
	src := apWork()
	src.m.Rows[0].Workspaces[1].Agents[1].Work = &AgentWork{Changed: true, Unpublished: 1} // bir: one commit not on GitHub
	_, b := apGet(t, src, "/projects/api/cleanup", "")
	wantAll(t, "a commit not on GitHub", b, `aria-label="Archive Bir">`, "Its work: 1 commit not on GitHub", `data-arch-go disabled>Tick the agents to archive</button>`)
	wantNone(t, "a commit not on GitHub", b, `aria-label="Archive Bir" checked`)
}
