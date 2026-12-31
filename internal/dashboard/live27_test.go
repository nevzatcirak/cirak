package dashboard

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// CONSOLE-LIVE-27 (task #2506): what the desk saw on the real console with rc.27.

// Item 1: the registry's words are not shown; a ready project says nothing.
func TestLive27AProjectsStateIsAPlainWordOrNothing(t *testing.T) {
	for in, want := range map[string]string{"session_ready": "", "cloned": "", "registered": "Not cloned yet", "cloning": "Being cloned", "clone_failed": "The clone failed", "paused": "Paused", "removing": "Being removed", "": "", "weird_new_state": ""} {
		if got := projectStateText(i18n.EN, in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	m := projectModel()
	m.Rows[0].State = "session_ready"
	for _, path := range []string{"/projects", "/projects/api"} {
		_, body := getProjects(t, m, path)
		if strings.Contains(body, "session_ready") || strings.Contains(body, "session ready") {
			t.Errorf("%s shows the raw word", path)
		}
		if strings.Contains(body, " ·  · ") || strings.Contains(body, "· </") {
			t.Errorf("%s has an empty place between two dots", path)
		}
	}
	m.Rows[0].State = "clone_failed"
	if _, body := getProjects(t, m, "/projects/api"); !strings.Contains(body, "The clone failed") {
		t.Error("a failed clone is not said")
	}
}

// Item 4 (CONSOLE-FIT-4: one closed row for each workspace): the archive forms stand inside the workspace's row "Archive an agent", closed, and not on the agents' rows; the sentence of a workspace made before agents is gone.
func TestLive27TheArchiveFormIsInsideTheWorkspacesOneClosedRow(t *testing.T) {
	_, body := getProjects(t, archModel(true,
		ProjectWorkspaceRow{Name: "main", State: "stopped", ID: archWS, Agents: []ProjectAgentRow{{Name: "a1", Directory: "/work/a1"}, {Name: "bir", Directory: "/work/bir"}}},
		ProjectWorkspaceRow{Name: "b", State: "running", ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Agents: []ProjectAgentRow{{Name: "a2", Directory: "/work/a2"}}},
		ProjectWorkspaceRow{Name: "c", State: "stopped", ID: "ws_cccccccccccccccccccccccccc", Agents: []ProjectAgentRow{{Name: "main", Directory: "/work"}}},
	), "/projects/api")
	// ARCHIVE-PAGES (#2722, D213): the project's page has no archive row any more; an agent's archive is its own page (G-Archive), the project's several its "Clean up" (G-Cleanup)
	if strings.Contains(body, `class="drow aarch"`) || strings.Contains(body, "data-arch") {
		t.Fatal("the project's page still has an archive row")
	}
	for _, li := range strings.Split(body, `<li><a class="arow`)[1:] {
		li = li[:strings.Index(li, "</li>")+5]
		if strings.Contains(li, "data-arch") || strings.Contains(li, "aarch") {
			t.Errorf("an archive part is on an agent's row: %q", li)
		}
	}
	for _, part := range strings.Split(body, `<details class="drow aarch">`)[1:] {
		end := strings.Index(part, "\n</section>")
		if end < 0 {
			t.Fatal("the archive row is not the last of its workspace")
		}
		if strings.Contains(part[:end], `<details class="drow`) {
			t.Error("a row is inside the archive row")
		}
	}
	if strings.Contains(body, `<details class="drow aarch" open`) {
		t.Error("the archive row is open")
	}
}

// Item 5: the last publishes are rows (never a table), the time reads as a time and is written in the reader's zone, "Forget this branch" is a line of its own, the long texts are behind a summary.
func TestLive27TheLastPublishesAreRowsWithTimesAndTheLongTextsAreFolded(t *testing.T) {
	rows := []PublishedRow{{Workspace: "main", Agent: "a1", Commit: "0123456789abcdef", At: "2026-12-28T17:08:31Z", Branch: "feat/cirak-main-a1"}}
	_, body := getProjects(t, withRow(pubModel(), "api", &ProjectPublish{On: true, Published: rows}), "/projects/api")
	if strings.Contains(body, "<table") && strings.Contains(body[strings.Index(body, "Last publishes"):], "<table") {
		t.Error("the last publishes are a table")
	}
	if strings.Contains(body, "2026-12-28T17:08:31Z</") || strings.Contains(body, ">2026-12-28T") {
		t.Error("a raw RFC 3339 time is shown")
	}
	for _, want := range []string{`<time datetime="2026-12-28T17:08:31Z" data-loc="dt">2026-12-28 17:08 UTC</time>`, `class="prow-act"`, `<details class="rest"><summary>How publishing works</summary>`, `src="/dashboard-time.js"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// the long paragraphs sit inside the folded part, not before it
	d := strings.Index(body, `<summary>How publishing works</summary>`)
	if d < 0 || strings.Index(body, "Publishing lets Chat publish") < d || strings.Index(body, "Forget this branch: the Bridge stops") < d {
		t.Error("a long paragraph is in the open")
	}
	if i, j := strings.Index(body, `id="pub-forget-0"`), strings.Index(body, "</code>"); i < j {
		t.Error("the forget button is before the branch")
	}
	_ = regexp.MustCompile
	_ = time.Now
}

// Items 2 and 3: Signing in says what is true, Machines is not listed.
func TestLive27SigningInIsByYourProxyWithoutALoginOfItsOwn(t *testing.T) {
	for name, c := range map[string]struct {
		m    LoginPageModel
		want string
	}{
		"off":    {LoginPageModel{Mode: "proxy"}, "By your proxy"},
		"setup":  {LoginPageModel{Mode: "proxy", Setup: true}, "By your proxy"},
		"on":     {LoginPageModel{Mode: "both", State: "on", SignIn: true, Issuer: "id.example.org"}, "id.example.org"}, // CONSOLE-FIT-6: the provider, not "On, …"
		"onOnly": {LoginPageModel{Mode: "oidc", ReadAs: "oidc", State: "on", SignIn: true}, "On"},
	} {
		h := NewHandlerOptions(NullSource{}, nil, Options{Signin: fakeSignin{m: c.m}})
		w := httptestGet(h, "/settings")
		if !strings.Contains(w, `<span class="sval">`+c.want+`</span>`) {
			t.Errorf("%s: the row does not say %q", name, c.want)
		}
		if name == "off" && strings.Contains(w, `<span class="sname">Signing in</span><span class="sval">Off</span>`) {
			t.Error("Off is back")
		}
		if strings.Contains(w, `id="set-machines"`) || strings.Contains(w, "cirak machine join") {
			t.Errorf("%s: Machines is listed", name)
		}
	}
}

func TestLive27SigninSaysWhoGuardsTheConsoleFirst(t *testing.T) {
	for name, c := range map[string]struct {
		m    LoginPageModel
		want string
	}{
		"proxy":   {LoginPageModel{Mode: "proxy", Setup: true}, "The console is guarded by your proxy. It has no sign-in of its own yet"},
		"both":    {LoginPageModel{Mode: "both", ReadAs: "both", State: "on", SignIn: true}, "guarded by your proxy, and by the sign-in with your provider"},
		"only":    {LoginPageModel{Mode: "oidc", ReadAs: "oidc", State: "on", SignIn: true}, "The way in through your proxy is closed"},
		"missing": {LoginPageModel{Mode: "proxy", Missing: []string{"console.login_providers"}}, "guarded by your proxy"},
	} {
		body := httptestGet(NewHandlerOptions(NullSource{}, nil, Options{Signin: fakeSignin{m: c.m}}), "/signin")
		i, j := strings.Index(body, "Who guards the console now"), strings.Index(body, `id="si-state"`)
		if i < 0 || j < 0 || i > j || !strings.Contains(body, c.want) {
			t.Errorf("%s: the page does not say it first (%d, %d) or lacks %q", name, i, j, c.want)
		}
	}
}

func httptestGet(h http.Handler, path string) string {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Body.String()
}

// Item 8: "Not a project yet" lists repositories only: neither the folder that holds the repositories nor the folder of a workspace.
func TestLive27NotAProjectYetListsRepositoriesOnly(t *testing.T) {
	src := &fakeSource{rows: []Session{
		{Harness: "claudecode", ID: "s1", Title: "t", Root: "/srv/clones/scratch", LifecycleRoot: "/srv/clones/scratch", State: "idle"},
		{Harness: "claudecode", ID: "s2", Title: "t", Root: "/srv/workspace", LifecycleRoot: "/srv/workspace", State: "idle"},
		{Harness: "claudecode", ID: "s3", Title: "t", Root: "/srv/workspace/ana2", LifecycleRoot: "/srv/workspace/ana2", State: "idle"},
		{Harness: "claudecode", ID: "s4", Title: "t", Root: "/srv/workspace/other", LifecycleRoot: "/srv/workspace/other", State: "idle"},
	}}
	ws := &fakeWorkspaces{model: WorkspacesModel{Rows: []WorkspaceRow{{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "ana2", Record: "running"}}}}
	body := httptestGet(NewHandlerOptions(src, nil, Options{Projects: fakeProjectPages{m: projectModel()}, Workspaces: ws}), "/projects")
	i := strings.Index(body, `id="pj-notyet"`)
	if i < 0 {
		t.Fatal("no Not a project yet list")
	}
	list := body[i : i+strings.Index(body[i:], "</ul>")]
	for _, want := range []string{`sname">scratch<`, `sname">other<`} {
		if !strings.Contains(list, want) {
			t.Errorf("a repository is missing: %s", want)
		}
	}
	for _, bad := range []string{`sname">workspace<`, `sname">ana2<`} {
		if strings.Contains(list, bad) {
			t.Errorf("not a repository, yet listed: %s", bad)
		}
	}
}

// Item 6: two workspaces of one project are called by their own names, the project beside; a stopped one with no session count says nothing of it.
func TestLive27WorkspacesAreCalledByTheirOwnNames(t *testing.T) {
	ws := &fakeWorkspaces{model: WorkspacesModel{Rows: []WorkspaceRow{
		{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "cirak", WorkspaceName: "main", Project: "cirak", Record: "stopped", Template: "go"},
		{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "cirak", WorkspaceName: "b", Project: "cirak", Record: "stopped", Template: "go"},
		{ID: "ws_cccccccccccccccccccccccccc", Name: "loose", Record: "stopped", Template: "go"},
	}}}
	body := httptestGet(NewHandlerOptions(NullSource{}, nil, Options{Workspaces: ws}), "/workspaces")
	for _, want := range []string{`<strong>main</strong></a>`, `<strong>b</strong></a>`, `class="home-h">cirak <span class="label">2 workspaces</span>`, `<strong>loose</strong></a>`, `<details class="wsg"><summary>1 old workspace without a project</summary>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(body, "<strong>cirak</strong>") || strings.Contains(visibleText(body), "ws_") || strings.Contains(body, "Sessions not known") {
		t.Error("the folder name stands for the workspace, or the empty phrase is back")
	}
	if strings.Contains(body, "· </p>") || strings.Contains(body, "go ·") && strings.Contains(body, "· <") {
		t.Error("a dangling dot")
	}
}

// Item 7: the profile pages are rows, not tables; one name for the page.
func TestLive27ProfilesAreRowsAndOneName(t *testing.T) {
	for _, p := range []string{"/profiles", "/profiles/default"} {
		body := pfGet(t, &fakeProfiles{model: pfWithWorkspaces()}, p).Body.String()
		if strings.Contains(body, "<table") || strings.Contains(body, "Harness profiles") {
			t.Errorf("%s: a table or the old name", p)
		}
		if !strings.Contains(body, "Accounts for agents") && p == "/profiles" {
			t.Error("the page is not called Accounts for agents")
		}
	}
}

// Item 8, last part: no row of Home, Projects or the old catalog is without a name, also for a session that has no root.
func TestLive27NoRowIsWithoutAName(t *testing.T) {
	src := &fakeSource{rows: []Session{{Harness: "claudecode", ID: "s9", Title: "t", State: "idle"}, {Harness: "claudecode", ID: "s1", Title: "t", Root: "/srv/clones/scratch", LifecycleRoot: "/srv/clones/scratch", State: "idle"}}}
	h := NewHandlerOptions(src, nil, Options{Projects: fakeProjectPages{m: s3bModel()}})
	empty := regexp.MustCompile(`<(span class="sname"|h2[^>]*|code|strong)></`)
	for _, p := range []string{"/", "/projects", "/catalog", "/sessions", "/projects/api"} {
		body := httptestGet(h, p)
		if empty.MatchString(body) {
			t.Errorf("%s: a row or heading has no name: %q", p, empty.FindString(body))
		}
	}
}

// Item 8, the part that waited for History: no lane and no event of the History, and no row of Home, is without a name (a job with no title, a session this Bridge no longer lists, a title of nothing but control bytes).
func TestLive27HistoryAndHomeHaveNoRowWithoutAName(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 12, 29, h, m, 0, 0, time.UTC) }
	read := HistoryRead{Since: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC), Entries: []HistoryEntry{
		{T: at(8, 0), Session: "opencode:ses_gone", State: "running"},
		{T: at(8, 5), Session: "opencode:ses_blank", Title: "\x00\x1b ", State: "running"},
		{T: at(8, 9), Session: "opencode:ses_blank", Title: "\x00\x1b ", State: "completed"},
		{T: at(9, 0), Session: "", State: "running"},
		{T: at(9, 5), Session: "opencode:ses_a", Title: "Testing sign-in", State: "running"},
	}}
	empty := regexp.MustCompile(`<(span class="(?:sname|hlane-name|hev-what)"|h2[^>]*|code|strong|a [^>]*)></`)
	code, body := histGet(t, &fakeHistory{read: read}, histRows, "/history")
	if code != 200 {
		t.Fatalf("%d", code)
	}
	if empty.MatchString(body) {
		t.Errorf("History: a row has no name: %q", empty.FindString(body))
	}
	for _, li := range regexp.MustCompile(`(?s)<li class="hlane">.*?</li>`).FindAllString(body, -1) {
		if strings.TrimSpace(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(li, "")) == "" {
			t.Errorf("a lane with no text: %s", li)
		}
	}
	src := &fakeSource{rows: histRows}
	h := NewHandlerOptions(src, nil, Options{Projects: fakeProjectPages{m: s3bModel()}, History: &fakeHistory{read: read}, Now: func() time.Time { return histNow }})
	if home := httptestGet(h, "/"); empty.MatchString(home) {
		t.Errorf("Home: a row has no name: %q", empty.FindString(home))
	}
}
