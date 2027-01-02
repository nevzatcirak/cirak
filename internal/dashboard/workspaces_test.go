package dashboard

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A6 TF1b: the workspace list and page, read-only. No script, no write surface, a 404 without the docker provider, the reasons in plain words, a redaction test.

const (
	wsA = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	wsB = "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
	wsC = "ws_cccccccccccccccccccccccccc"
)

var wsNow = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

type fakeWorkspaces struct {
	model WorkspacesModel
	err   error
	calls int
}

func (f *fakeWorkspaces) Workspaces(context.Context) (WorkspacesModel, error) {
	f.calls++
	m := f.model
	m.Now = wsNow
	return m, f.err
}

func wsModel() WorkspacesModel {
	return WorkspacesModel{Rows: []WorkspaceRow{
		{ID: wsA, Name: "acme-api", Template: "standard", Record: "running", Daemon: "running", DaemonKnown: true, LastUse: wsNow.Add(-3 * time.Hour), SessionsKnown: true, Sessions: 2, SessionsRunning: 1,
			Profile: "default", ProfileVersion: 3, ProfileStale: true, ProfileFiles: []string{"claude_oauth_token", "github_token"}},
		{ID: wsB, Name: "notes", Template: "standard", Record: "stopped", Daemon: "stopped", DaemonKnown: true, LastUse: wsNow.Add(-26 * time.Hour), SessionsKnown: true},
		{ID: wsC, Name: "broken", Template: "big", Record: "failed", Daemon: "unknown", Reason: "workspace_image", LastUse: wsNow.Add(-5 * time.Minute)},
	}}
}

func wsGet(t *testing.T, src WorkspacesSource, target string) *httptest.ResponseRecorder {
	t.Helper()
	h := NewHandlerOptions(NullSource{}, nil, Options{Workspaces: src, Label: "box"})
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestTheWorkspacesSourceIsOneRead(t *testing.T) {
	typ := reflect.TypeOf((*WorkspacesSource)(nil)).Elem()
	if typ.NumMethod() != 1 || typ.Method(0).Name != "Workspaces" {
		t.Fatalf("method set: %d", typ.NumMethod())
	}
}

func TestWithoutTheDockerProviderTheWorkspacePagesAre404AndTheMenuHasNoEntry(t *testing.T) {
	for _, target := range []string{"/workspaces", "/workspaces/" + wsA} {
		h := NewHandlerOptions(NullSource{}, nil, Options{Label: "box"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != 404 {
			t.Errorf("%s: %d", target, rec.Code)
		}
	}
	h := NewHandlerOptions(NullSource{}, nil, Options{Label: "box"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions", nil))
	if strings.Contains(rec.Body.String(), "/workspaces") {
		t.Error("the menu names the workspace pages without the provider")
	}
}

func TestTheMenuHasTheWorkspacesEntryWhenTheSourceIsThere(t *testing.T) {
	h := NewHandlerOptions(NullSource{}, nil, Options{Workspaces: &fakeWorkspaces{}, Label: "box"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sessions", nil))
	if !strings.Contains(oldNav(rec.Body.String()), `<li><a href="/workspaces">Projects</a></li>`) {
		t.Errorf("no menu entry (Projects lands on the workspaces when they are the first page of it):\n%s", rec.Body.String())
	}
	body := wsGet(t, &fakeWorkspaces{model: wsModel()}, "/workspaces").Body.String()
	// the Catalog tab went (CONSOLE-S3b), so a place with the workspaces only has one page and no row under the header: the place itself is marked
	if !strings.Contains(oldNav(body), `<a href="/workspaces" aria-current="page">Projects</a>`) {
		t.Error("the list page does not mark its place current")
	}
}

func TestTheListSaysWhichWorkspacesExistWhatEachIsDoingAndWhyOneDidNotStart(t *testing.T) {
	rec := wsGet(t, &fakeWorkspaces{model: wsModel()}, "/workspaces")
	if rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<h1 id="h-main">Workspaces</h1>`,
		`<a href="/workspaces/` + wsA + `"><strong>acme-api</strong></a>`,
		`Working`, `Asleep`, `Failed`, `The worker image, or the egress proxy image, is not in the container daemon`,
		`Used 3 h ago`, `Used 1 d ago`, `Used 5 min ago`,
		`The profile changed after this workspace started. Restart it to apply.`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the list lacks %q\n%s", want, body)
		}
	}
	if strings.Contains(visibleText(body), "ws_") {
		t.Error("a workspace ID is on the list page (D212)")
	}
	if strings.Contains(body, "workspace_image") {
		t.Error("the closed word is shown where its sentence is")
	}
	if i, j := strings.Index(body, "acme-api"), strings.Index(body, "notes"); i < 0 || j < i {
		t.Error("the order of the source is not kept (newest use first is the source's)")
	}
}

func TestAWorkspaceTheDaemonDoesNotKnowOrDisagreesAboutIsSaidAndNeverGuessedAway(t *testing.T) {
	m := WorkspacesModel{Rows: []WorkspaceRow{
		{ID: wsA, Name: "a", Record: "running", Daemon: "unknown", DaemonKnown: false},
		{ID: wsB, Name: "b", Record: "running", Daemon: "stopped", DaemonKnown: true, Drift: true},
		{ID: wsC, Name: "c", Record: "dormant", Daemon: "stopped", DaemonKnown: true},
	}}
	body := wsGet(t, &fakeWorkspaces{model: m}, "/workspaces").Body.String()
	for _, want := range []string{"Not found in the daemon", "The record says running but the daemon says stopped.", "Asleep"} {
		if !strings.Contains(body, want) {
			t.Errorf("lacks %q\n%s", want, body)
		}
	}
}

func TestWithNoWorkspaceThePanelReplacesTheListAndNamesTheNextStep(t *testing.T) {
	body := wsGet(t, &fakeWorkspaces{}, "/workspaces").Body.String()
	for _, want := range []string{"No workspace yet.", "A workspace is a container where an agent works on one repository.", "ask Chat to open a repository"} {
		if !strings.Contains(body, want) {
			t.Errorf("the panel lacks %q\n%s", want, body)
		}
	}
	if strings.Contains(body, `class="card ws-card"`) {
		t.Error("the panel shows a card")
	}
	if strings.Contains(body, "<form") || strings.Contains(body, `method="post"`) {
		t.Error("a write surface on a read page")
	}
}

func TestThePageSaysTheStateTheNextStepAndLeavesTheSlotsForPortsAndVSCode(t *testing.T) {
	src := &fakeWorkspaces{model: wsModel()}
	body := wsGet(t, src, "/workspaces/"+wsA).Body.String()
	for _, want := range []string{
		`<h1 id="h-main">acme-api</h1>`, `<span class="wst-st wst-st--work">Working</span>`,
		`The workspace is running.`, `Template`, `standard`,
		`Disk`, `not measured`,
		`2 sessions, 1 running`,
		`<h2>Open ports</h2>`, `Not available yet`,
		`<h2>VS Code</h2>`, `id="ws-vscode"`,
		`<h2>Profile</h2>`, `<a href="/profiles/default">default</a>`, `version 3`, `claude_oauth_token`, `github_token`,
		`The profile changed after this workspace started. Restart it to apply.`,
		`Start and stop from the console are not switched on (set console.workspaces_socket). Removing the workspace is the Remove card below.`,
		`<a href="/workspaces">All workspaces</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q\n%s", want, body)
		}
	}
	if strings.Contains(visibleText(body), "ws_") {
		t.Error("the ID is shown on the page of one workspace (D212: only the removal asks for it)")
	}
	failed := wsGet(t, src, "/workspaces/"+wsC).Body.String()
	for _, want := range []string{"The workspace could not start.", "The worker image, or the egress proxy image, is not in the container daemon, and Cirak never pulls one."} {
		if !strings.Contains(failed, want) {
			t.Errorf("the failed page lacks %q\n%s", want, failed)
		}
	}
	stopped := wsGet(t, src, "/workspaces/"+wsB).Body.String()
	if !strings.Contains(stopped, "The workspace is stopped.") || !strings.Contains(stopped, "No profile was applied") {
		t.Errorf("stopped page:\n%s", stopped)
	}
}

func TestAnUnknownOrMalformedIDIs404(t *testing.T) {
	src := &fakeWorkspaces{model: wsModel()}
	for _, target := range []string{"/workspaces/ws_dddddddddddddddddddddddddd", "/workspaces/x", "/workspaces/" + wsA + "/", "/workspaces/" + wsA + "/start", "/workspaces/../profiles", "/workspaces/WS_AAAAAAAAAAAAAAAAAAAAAAAAAA", "/workspaces/ws_" + strings.Repeat("a", 27)} {
		if rec := wsGet(t, src, target); rec.Code != 404 {
			t.Errorf("%s: %d", target, rec.Code)
		}
	}
}

func TestTheWorkspacePagesCarryNoScriptOfTheirOwnNoFormAndNoWriteControl(t *testing.T) {
	src := &fakeWorkspaces{model: wsModel()}
	scriptRe := regexp.MustCompile(`(?i)<script[^>]*>`)
	for _, target := range []string{"/workspaces", "/workspaces/" + wsA, "/workspaces/" + wsC, "/workspaces/" + wsB} {
		body := wsGet(t, src, target).Body.String()
		for _, s := range scriptRe.FindAllString(body, -1) {
			if s != `<script src="/theme.js">` {
				t.Errorf("%s: a script other than the theme: %s", target, s)
			}
		}
		body = regexp.MustCompile(`<button class="btn" type="button" id="theme"[^>]*>Theme</button>`).ReplaceAllString(body, "") // the shared header's theme switch is the one control, and it writes nothing
		for _, bad := range []string{"<form", "<button", `method="post"`, "onclick", "style=", "javascript:", "dashboard-workspaces.js", "dashboard-profiles.js"} {
			if strings.Contains(strings.ToLower(body), bad) {
				t.Errorf("%s contains %q", target, bad)
			}
		}
	}
}

func TestAnUnreadableSourceIs503AndShowsNothingOfTheError(t *testing.T) {
	rec := wsGet(t, &fakeWorkspaces{err: errors.New("dial unix /run/cirak-ws-sock/docker.sock: secret-canary-1")}, "/workspaces")
	if rec.Code != 503 {
		t.Fatalf("%d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "canary") || strings.Contains(body, "docker.sock") {
		t.Errorf("the error leaked:\n%s", body)
	}
	if !strings.Contains(body, "The workspaces could not be read just now.") {
		t.Errorf("no sentence:\n%s", body)
	}
}

// Redaction: a canary in every field of the model; markup is escaped, a closed field shows only what its closed set allows, and no field the page does not design for appears.
func TestACanaryInEveryFieldIsEscapedOrNotShown(t *testing.T) {
	c := `<b>canary</b>`
	m := WorkspacesModel{Rows: []WorkspaceRow{{
		ID: wsA, Name: c, Template: c, Record: c, Daemon: c, DaemonKnown: true, Reason: "image pull failed: /var/lib/cirak/ws-state token=canary-secret",
		LastUse: wsNow, SessionsKnown: true, Sessions: 1, Profile: c, ProfileVersion: 1, ProfileFiles: []string{c, "/etc/shadow", "ok_name"},
	}}}
	for _, target := range []string{"/workspaces", "/workspaces/" + wsA} {
		body := wsGet(t, &fakeWorkspaces{model: m}, target).Body.String()
		if strings.Contains(body, "<b>canary</b>") {
			t.Errorf("%s: markup reached the page", target)
		}
		for _, leak := range []string{"canary-secret", "/var/lib/cirak", "/etc/shadow", "image pull failed"} {
			if strings.Contains(body, leak) {
				t.Errorf("%s: %q reached the page", target, leak)
			}
		}
	}
	// a word outside the closed shapes is not echoed: the state falls back to the plain "unknown" sentence
	body := wsGet(t, &fakeWorkspaces{model: m}, "/workspaces/"+wsA).Body.String()
	if !strings.Contains(body, "The workspace could not start. Reason not recorded.") && !strings.Contains(body, "The state of this workspace is not known.") {
		t.Errorf("a hostile state got no plain sentence:\n%s", body)
	}
}

func TestAnAbsurdNumberOfRowsAndOverlongFieldsAreBounded(t *testing.T) {
	m := WorkspacesModel{}
	for i := 0; i < 500; i++ {
		m.Rows = append(m.Rows, WorkspaceRow{ID: wsA, Name: strings.Repeat("n", 500), Record: "running", Daemon: "running", DaemonKnown: true})
	}
	body := wsGet(t, &fakeWorkspaces{model: m}, "/workspaces").Body.String()
	if n := strings.Count(body, "<tbody>"); n > maxWorkspaceRows || n == 0 {
		t.Errorf("%d rows", n)
	}
	if strings.Contains(body, strings.Repeat("n", 100)) {
		t.Error("an overlong name was printed whole")
	}
	if len(body) > 400<<10 {
		t.Errorf("%d bytes", len(body))
	}
}

// The words of A6 5.2: every reason a start or a delete can answer has a sentence with what happened and what to do; the list is named here, not read from the package, so a new
// reason is a change of this list (the test is the reminder).
func TestEveryReasonAStartOrADeleteCanAnswerHasASentence(t *testing.T) {
	reasons := []string{
		workspace.ReasonImage, workspace.ReasonImageRoot, workspace.ReasonFilterRefused, workspace.ReasonAppsVolume, workspace.ReasonDaemonSocket, workspace.ReasonDaemonNotRootless, workspace.ReasonDaemonUnreachable, workspace.ReasonProfileMissing, workspace.ReasonSecretExpired,
		workspace.ReasonSecretMissing, workspace.ReasonProfileUntrusted, workspace.ReasonProfileSecrets, workspace.ReasonClaudeAuthDefault, workspace.ReasonQuota, workspace.ReasonBusy,
		workspace.ReasonOwnership, workspace.ReasonAppCannotRun, workspace.ReasonContainerExited, workspace.ReasonWrapperOld, workspace.ReasonProfileInvalid, workspace.ReasonStashes, workspace.ReasonExportUnverified, workspace.ReasonSessionsNotArchived,
		workspace.ReasonProxy, workspace.ReasonNoModelHost, workspace.ReasonCacheFull, workspace.ReasonWorkBody, workspace.ReasonWorkOld,
	}
	seen := map[string]string{}
	for _, r := range reasons {
		s, ok := workspaceReasonSentences[r]
		if !ok || s == "" {
			t.Errorf("no sentence for %s", r)
			continue
		}
		if strings.Contains(strings.ReplaceAll(s, "workspace.profile_secrets", ""), r) { // the config key names the setting, it is not the word
			t.Errorf("the sentence for %s shows the word", r)
		}
		seen[r] = s
	}
	if len(reasons) != 28 {
		t.Errorf("the list holds %d reasons", len(reasons))
	}
	for r := range workspaceReasonSentences {
		found := false
		for _, x := range reasons {
			found = found || x == r
		}
		if !found {
			t.Errorf("a sentence for %s that this test does not list", r)
		}
	}
	for _, r := range []string{workspace.ReasonSessionUnknown, workspace.ReasonRelayBusy, workspace.ReasonPath} {
		if _, ok := workspaceReasonSentences[r]; ok {
			t.Errorf("%s is the answer of another path and shows the generic line", r)
		}
	}
	// WS-CLEAN-2 (ADR-038 A12 section 4): the full cache names the button and the command that clear it (workspaces_clear_test.go pins the words)
	if c := seen[workspace.ReasonCacheFull]; !strings.Contains(c, "Clear downloads") || !strings.Contains(c, "cirak workspace cache clear") {
		t.Errorf("the full cache sentence does not name the button and the command: %q", c)
	}
	// the version of the ownership word that A6 asks for: made before CONTAINER-UID
	if !strings.Contains(seen[workspace.ReasonOwnership], "delete it and create it again") {
		t.Error("the ownership sentence does not say what to do for a workspace made before CONTAINER-UID")
	}
	if !strings.Contains(seen[workspace.ReasonProxy], "The network proxy is not running. The operator restarts Cirak.") {
		t.Error("the proxy sentence")
	}
	// an unknown, but well-formed, word: the generic line with the closed word and nothing else
	m := WorkspacesModel{Rows: []WorkspaceRow{{ID: wsA, Name: "a", Record: "failed", Daemon: "unknown", Reason: "some_new_reason"}}}
	body := wsGet(t, &fakeWorkspaces{model: m}, "/workspaces/"+wsA).Body.String()
	if !strings.Contains(body, "The workspace could not start. Reason: some_new_reason") {
		t.Errorf("the generic line:\n%s", body)
	}
}

func TestTheWorkspacePagesKeepTheCSSUnderItsCapAndFitAPhone(t *testing.T) {
	if n := len(v3CSS(t)); n > 62*1024 { // AGENT-WIDE (#2844, D234): 58 -> 62 KiB, the frame of the agent, projects and history pages. HOME-LIST (#2843) 52 -> 54 KiB on main, with PHONE-BAR 54 -> 58 KiB together: SETTINGS-FRAME (#2845) 50 -> 52 KiB and PHONE-BAR (#2867) 52 -> 56 KiB together: PUBLISH-PAGE-2 (#2748): 48 -> 50 KiB; HOME-ACCOUNT (task #2659): 46 -> 48 KiB, the name and initials in the header, the account page and the Chat sentence (about 1 KiB) on top of the machine pages; // CONSOLE-FIT-8 (D194, task #2579): 40 -> 44 KiB; FIX-2578 (task #2587): 44 -> 46 KiB, the machine pages (about 1.5 KiB) on top of main, which had 0.7 KiB left
		t.Errorf("dashboard.css is %d bytes, over the 62 KiB cap (D104)", n)
	}
	css := v3CSS(t)
	i := strings.Index(css, ".ws-")
	if i < 0 {
		t.Fatal("no workspace rules")
	}
	for _, r := range regexp.MustCompile(`\.ws-[^{]*\{[^}]*\}`).FindAllString(css, -1) {
		if regexp.MustCompile(`(?:^|[^-a-z])(?:width|min-width)\s*:\s*[0-9.]+px`).MatchString(r) {
			t.Errorf("a fixed pixel width in %s", r)
		}
	}
	body := wsGet(t, &fakeWorkspaces{model: wsModel()}, "/workspaces").Body.String()
	if !strings.Contains(body, `name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover"`) {
		t.Error("no viewport")
	}
}

func TestAProfileNameOutsideItsShapeIsNeverALinkAndADaemonWordWithoutAnAnswerIsNotUsed(t *testing.T) {
	m := WorkspacesModel{Rows: []WorkspaceRow{
		{ID: wsA, Name: "a", Record: "running", Daemon: "running", DaemonKnown: true, Profile: "../../etc/passwd", ProfileVersion: 2},
		{ID: wsB, Name: "b", Record: "running", Daemon: "running", DaemonKnown: false}, // a stale word from a source that could not ask
	}}
	page := wsGet(t, &fakeWorkspaces{model: m}, "/workspaces/"+wsA).Body.String()
	if strings.Contains(page, "/profiles/..") || strings.Contains(page, "etc/passwd") {
		t.Errorf("a profile name outside its shape reached the page:\n%s", page)
	}
	if !strings.Contains(page, "a name this page does not show") {
		t.Errorf("no plain sentence for it:\n%s", page)
	}
	b := wsGet(t, &fakeWorkspaces{model: m}, "/workspaces/"+wsB).Body.String()
	if strings.Contains(b, ">Running<") || !strings.Contains(b, "Not found in the daemon") {
		t.Errorf("the daemon's word was used without an answer:\n%s", b)
	}
}

func TestTheWorkspacePagesAreNotCachedAndAreHTML(t *testing.T) {
	rec := wsGet(t, &fakeWorkspaces{model: wsModel()}, "/workspaces")
	if rec.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Errorf("headers: %v", rec.Header())
	}
}

func TestARowWithAMalformedIDIsNotListedAndHasNoPage(t *testing.T) {
	m := WorkspacesModel{Rows: []WorkspaceRow{{ID: `<script>x</script>`, Name: "evil", Record: "running"}, {ID: wsA, Name: "fine", Record: "running", Daemon: "running", DaemonKnown: true}}}
	body := wsGet(t, &fakeWorkspaces{model: m}, "/workspaces").Body.String()
	if strings.Contains(body, "evil") || strings.Contains(body, "<script>x") || !strings.Contains(body, "fine") {
		t.Errorf("the list:\n%s", body)
	}
	if rec := wsGet(t, &fakeWorkspaces{model: m}, "/workspaces/ws_zzzzzzzzzzzzzzzzzzzzzzzzzz"); rec.Code != 404 {
		t.Errorf("a page for an ID that is no workspace: %d", rec.Code)
	}
}

// The two fields the canary test cannot reach through a hostile state: a failed workspace's reason, and the file names of a valid profile.
func TestAHostileReasonAndHostileFileNamesAreNotPrinted(t *testing.T) {
	m := WorkspacesModel{Rows: []WorkspaceRow{
		{ID: wsA, Name: "a", Record: "failed", Daemon: "unknown", Reason: "image pull failed: /var/lib/cirak/ws-state token=canary-secret"},
		{ID: wsB, Name: "b", Record: "running", Daemon: "running", DaemonKnown: true, Profile: "default", ProfileVersion: 1, ProfileFiles: []string{"/etc/shadow", "<i>x</i>", "ok_name", "a b", strings.Repeat("n", 200)}},
	}}
	for _, target := range []string{"/workspaces", "/workspaces/" + wsA, "/workspaces/" + wsB} {
		body := wsGet(t, &fakeWorkspaces{model: m}, target).Body.String()
		for _, leak := range []string{"canary-secret", "/var/lib/cirak", "image pull failed", "/etc/shadow", "<i>x", "a b", strings.Repeat("n", 100)} {
			if strings.Contains(body, leak) {
				t.Errorf("%s: %q reached the page", target, leak)
			}
		}
	}
	if b := wsGet(t, &fakeWorkspaces{model: m}, "/workspaces/"+wsA).Body.String(); !strings.Contains(b, "Reason not recorded.") {
		t.Errorf("no plain line for a reason that is no closed word:\n%s", b)
	}
	if b := wsGet(t, &fakeWorkspaces{model: m}, "/workspaces/"+wsB).Body.String(); !strings.Contains(b, "<code>ok_name</code>") {
		t.Errorf("the one good name is gone:\n%s", b)
	}
}

func TestAWorkspaceTheDaemonCallsFailedIsFailedWhateverTheRecordSays(t *testing.T) {
	m := WorkspacesModel{Rows: []WorkspaceRow{{ID: wsA, Name: "a", Record: "running", Daemon: "failed", DaemonKnown: true, Reason: "workspace_busy"}}}
	b := wsGet(t, &fakeWorkspaces{model: m}, "/workspaces/"+wsA).Body.String()
	if !strings.Contains(b, "Failed") || !strings.Contains(b, "An agent is still working in it.") || strings.Contains(b, "Not found in the daemon") {
		t.Errorf("page:\n%s", b)
	}
}

// IDLE-MAIN (R1849-D P2-1): the sentence of `container_exited` does not only say to stop and start again: it leads to the act that works for a workspace made with the old body.
func TestTheSentenceOfAContainerThatEndedLeadsToDeletingAnOldWorkspace(t *testing.T) {
	s := workspaceReasonSentences["container_exited"]
	for _, w := range []string{"start it again once", "deleted and made again", "cannot be changed"} {
		if !strings.Contains(s, w) {
			t.Errorf("the sentence of container_exited lacks %q: %s", w, s)
		}
	}
}

// FIX-1945 (review #1952 P2-1): the console's sentence for workspace_work_body is the one the MCP answer of the refused run carries, tells the person what to do, and does not show the word.
func TestTheWorkBodySentenceIsTheRunnersAndSaysWhatToDo(t *testing.T) {
	s := workspaceReasonText(workspace.ReasonWorkBody)
	if s != runner.WorkBodySentence {
		t.Fatalf("the console says %q, the MCP answer says %q", s, runner.WorkBodySentence)
	}
	if !strings.Contains(s, "Delete the workspace and create it again") || !strings.Contains(s, "/tmp") || strings.Contains(s, workspace.ReasonWorkBody) {
		t.Errorf("the sentence: %q", s)
	}
}

// WS-UPGRADE slice 1: the console's sentence for workspace_work_old is the runner's, says whose container it is, and does not show the word.
func TestTheWorkOldSentenceIsTheRunnersAndSaysWhoseContainerItIs(t *testing.T) {
	s := workspaceReasonText(workspace.ReasonWorkOld)
	if s != runner.WorkOldSentence {
		t.Fatalf("the console says %q, the MCP answer says %q", s, runner.WorkOldSentence)
	}
	if !strings.Contains(s, "another release of Cirak") || strings.Contains(s, workspace.ReasonWorkOld) || s == workspaceReasonText(workspace.ReasonWorkBody) {
		t.Errorf("the sentence: %q", s)
	}
}

// TOOLCHAIN-3 (task #2050, ADR-038 A11 slice 2 (b)): a running workspace whose installer runs is `Preparing`; one that is not running never is.
func TestAPreparingWorkspaceIsSaidSoAndOnlyWhileItRuns(t *testing.T) {
	run := WorkspaceRow{Record: "running", Daemon: "running", DaemonKnown: true, Preparing: true}
	if st, _ := workspaceStateOf(run); st.Label != "Preparing" || !strings.Contains(st.Sentence, "first prompt waits") {
		t.Errorf("%+v", st)
	}
	run.Preparing = false
	if st, _ := workspaceStateOf(run); st.Label != "Running" {
		t.Errorf("%+v", st)
	}
	for _, d := range []string{"stopped", "failed"} {
		if st, _ := workspaceStateOf(WorkspaceRow{Record: "running", Daemon: d, DaemonKnown: true, Preparing: true}); st.Label == "Preparing" {
			t.Errorf("a %s workspace is preparing", d)
		}
	}
}
