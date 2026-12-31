package dashboard

// ADR-023 Amendment A2 (console v3), slice S3: the session list at /sessions, grouped by repository (the session's root), status-first rows, the
// "Show archived" toggle that replaces the Catalog destination, and the four-destination nav (Overview, Sessions, Audit, Health). The old routes
// (/, /catalog, /executions and their JSON twins) keep answering; /api/state is unchanged. The page script groups the same model the same way, so
// the server's live region and the script's are compared.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

func v3Sessions() []Session {
	at := func(h, m int) time.Time { return time.Date(2026, 11, 21, h, m, 0, 0, time.UTC) }
	return []Session{
		{Harness: "opencode", ID: "ses_a1", Title: "A one", Root: "/srv/work/alpha", State: "idle", LastActivity: at(10, 0)},
		{Harness: "claudecode", ID: "4e59c1bd-4333-4a71-875d-cba9301bd4a9", Title: "A two", Root: "/srv/work/alpha", State: "running", LastActivity: at(12, 0),
			LifecycleRoot: "/srv/work", Guard: Guard{Held: true, State: "running"}, CurrentExecution: "exec_77"},
		{Harness: "opencode", ID: "ses_a3", Title: "A three", Root: "/srv/work/alpha", State: "waiting_for_permission", LastActivity: at(9, 0)},
		{Harness: "opencode", ID: "ses_b1", Title: "B one", Root: "/srv/work/beta", State: "running", LastActivity: at(13, 0)},
		{Harness: "opencode", ID: "ses_b2", Title: "B two", Root: "/srv/work/beta", State: "unknown", LastActivity: at(11, 0)},
		{Harness: "opencode", ID: "ses_c1", Title: "C one", Root: "", State: "idle", LastActivity: at(8, 0)},
		{Harness: "opencode", ID: "ses_old", Title: "Old", Root: "/srv/work/gamma", State: "idle", Archived: true, LastActivity: at(7, 0)},
	}
}

func v3ListPage(t *testing.T, path string, rows []Session) string {
	t.Helper()
	code, body, _ := v2Get(t, v2Handler(v2Src{&fakeSource{rows: rows}}), path)
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d", path, code)
	}
	return body
}

type v3Group struct {
	Heading, Count string
	IDs            []string
	Rows           []string
}

var (
	v3GroupThRe = regexp.MustCompile(`(?s)<tr class="group-row"[^>]*><th[^>]*>(.*?)</th></tr>`)
	v3CountRe   = regexp.MustCompile(`<span class="label">([^<]*)</span>`)
	v3RowRe     = regexp.MustCompile(`(?s)<tr data-harness.*?</tr>`)
)

// v3Groups parses the one-table sessions list: each group is a group-header row followed by its session rows (the
// rows until the next group header). The heading is the group label (with its title attribute when rooted, the
// "No repository path" text otherwise) and the count is the trailing label span.
func v3Groups(body string) []v3Group {
	var out []v3Group
	idxs := v3GroupThRe.FindAllStringSubmatchIndex(body, -1)
	for i, idx := range idxs {
		th := body[idx[2]:idx[3]]
		end := len(body)
		if i+1 < len(idxs) {
			end = idxs[i+1][0]
		} else if j := strings.Index(body[idx[1]:], "</tbody>"); j >= 0 {
			end = idx[1] + j
		}
		var g v3Group
		if m := v3CountRe.FindStringSubmatch(th); m != nil {
			g.Count = m[1]
		}
		g.Heading = strings.TrimSpace(v3CountRe.ReplaceAllString(th, ""))
		for _, r := range v3RowRe.FindAllString(body[idx[1]:end], -1) {
			g.Rows = append(g.Rows, r)
		}
		out = append(out, g)
	}
	return out
}

func rowTitle(row string) string {
	m := regexp.MustCompile(`<a href="/session/[^"]*">([^<]*)</a>`).FindStringSubmatch(row)
	if m == nil {
		return ""
	}
	return m[1]
}

// ---- routes and nav --------------------------------------------------------------------------------------------

func TestV3S3SessionsRouteAnswersAndTheOldRoutesKeepWorking(t *testing.T) {
	h := v2Handler(v2Src{&fakeSource{rows: v3Sessions()}})
	for _, p := range []string{"/sessions", "/sessions?archived=1", "/", "/catalog", "/executions", "/health", "/audit", "/api/state", "/api/state/catalog", "/api/state/executions"} {
		if code, _, _ := v2Get(t, h, p); code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", p, code)
		}
	}
	// the page is GET and HEAD only
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := doRequest(h, method, "/sessions")
		if rec != http.StatusMethodNotAllowed {
			t.Errorf("%s /sessions = %d, want 405", method, rec)
		}
	}
}

func doRequest(h http.Handler, method, target string) int {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec.Code
}

func TestV3S3NavHasFourDestinationsInOrder(t *testing.T) {
	nav := regexp.MustCompile(`<li><a href="([^"]*)"( aria-current="page")?>([^<]*)</a></li>`)
	pages := v2Pages(t)
	pages["sessions"] = v3ListPage(t, "/sessions", v3Sessions())
	for name, body := range pages {
		var got []string
		for _, m := range nav.FindAllStringSubmatch(oldNav(navOf(body)), -1) {
			got = append(got, m[1]+"="+m[3])
		}
		if strings.Join(got, "|") != "/=Home|/catalog=Projects|/history=History|/settings=Settings" {
			t.Errorf("page %s: nav is %v", name, got)
		}
	}
	current := func(body string) string {
		var cur []string
		for _, m := range nav.FindAllStringSubmatch(oldNav(navOf(body)), -1) {
			if m[2] != "" {
				cur = append(cur, m[3])
			}
		}
		return strings.Join(cur, ",")
	}
	if c := current(pages["sessions"]); c != "History" {
		t.Errorf("on /sessions the current destination is %q", c)
	}
	if c := current(pages["list"]); c != "History" {
		t.Errorf("on the list (now /sessions) the current destination is %q", c)
	}
	if c := current(pages["overview"]); c != "Home" {
		t.Errorf("on the Overview (/ after S4) the current destination is %q", c)
	}
	if c := current(pages["detail"]); c != "History" {
		t.Errorf("on a session page the current destination is %q", c)
	}
	if c := current(pages["audit"]); c != "History" {
		t.Errorf("on /audit the current destination is %q", c)
	}
}

// ---- grouping --------------------------------------------------------------------------------------------------

func TestV3S3SessionsAreGroupedByRepositoryEachOnce(t *testing.T) {
	groups := v3Groups(v3ListPage(t, "/sessions", v3Sessions()))
	if len(groups) != 3 {
		t.Fatalf("%d groups, want 3 (alpha, beta, and the session without a root); the archived gamma session is hidden", len(groups))
	}
	seen := map[string]int{}
	total := 0
	for _, g := range groups {
		for _, r := range g.Rows {
			total++
			seen[rowTitle(r)]++
		}
		if want := fmt.Sprintf("%d session", len(g.Rows)); !strings.HasPrefix(g.Count, want) {
			t.Errorf("group %q says %q but holds %d rows", g.Heading, g.Count, len(g.Rows))
		}
	}
	if total != 6 {
		t.Errorf("the groups hold %d rows, want 6", total)
	}
	for title, n := range seen {
		if n != 1 {
			t.Errorf("session %q is listed %d times", title, n)
		}
	}
}

func TestV3S3GroupsAreOrderedByNewestActivityAndRowsKeepTheirOrder(t *testing.T) {
	groups := v3Groups(v3ListPage(t, "/sessions", v3Sessions()))
	if len(groups) != 3 {
		t.Fatalf("%d groups", len(groups))
	}
	heads := []string{groups[0].Heading, groups[1].Heading, groups[2].Heading}
	if !strings.Contains(heads[0], "beta") || !strings.Contains(heads[1], "alpha") || strings.Contains(heads[2], "/srv") {
		t.Errorf("the group order is %v, want beta (13:00), alpha (12:00), then the session without a root (08:00)", heads)
	}
	var titles []string
	for _, r := range groups[1].Rows {
		titles = append(titles, rowTitle(r))
	}
	if strings.Join(titles, ",") != "A one,A two,A three" {
		t.Errorf("rows of alpha are %v, want the list's own order", titles)
	}
	// the heading names the repository path and carries the full root as its title
	if !strings.Contains(groups[1].Heading, `title="/srv/work/alpha"`) {
		t.Errorf("the alpha heading lacks its root: %s", groups[1].Heading)
	}
}

func TestV3S3ArchivedToggleShowsTheArchivedSessionInItsOwnGroup(t *testing.T) {
	body := v3ListPage(t, "/sessions?archived=1", v3Sessions())
	groups := v3Groups(body)
	if len(groups) != 4 {
		t.Fatalf("%d groups with ?archived=1, want 4", len(groups))
	}
	if !strings.Contains(body, `<span class="chip chip--outline">Archived</span>`) {
		t.Error("the archived session carries no Archived chip")
	}
	if !strings.Contains(body, `href="/sessions"`) || !strings.Contains(body, ">Hide archived<") {
		t.Error("with ?archived=1 the toggle must say Hide archived and point back to /sessions")
	}
	plain := v3ListPage(t, "/sessions", v3Sessions())
	if !strings.Contains(plain, `href="/sessions?archived=1"`) || !strings.Contains(plain, ">Show archived<") {
		t.Error("the toggle must say Show archived and point to /sessions?archived=1")
	}
	if strings.Contains(plain, "ses_old") {
		t.Error("an archived session is listed without the flag")
	}
	// / is the Overview now (ADR-023 A2 S4): no archived toggle, no list, but it still answers.
	root := v3ListPage(t, "/", v3Sessions())
	if strings.Contains(root, "Show archived") || strings.Contains(root, `<h1 id="h-main">Sessions</h1>`) {
		t.Error("the Overview still renders the sessions list or its archived toggle")
	}
}

func TestV3S3RowsAreStatusFirstWithoutEmptyColumns(t *testing.T) {
	body := v3ListPage(t, "/sessions", v3Sessions())
	if strings.Contains(body, ">None<") {
		t.Error(`a "None" cell is rendered`)
	}
	for _, th := range []string{"Lifecycle root", "Guard", "Current execution", "Repository and path", "Harness"} {
		if strings.Contains(body, `<th scope="col">`+th+`</th>`) {
			t.Errorf("the column %q is still rendered", th)
		}
	}
	heads := regexp.MustCompile(`<th scope="col">([^<]*)</th>`).FindAllStringSubmatch(body, -1)
	if len(heads) == 0 || heads[0][1] != "State" {
		t.Errorf("the first column is not State: %v", heads)
	}
	for _, g := range v3Groups(body) {
		for _, r := range g.Rows {
			tds := regexp.MustCompile(`(?s)<td[^>]*>(.*?)</td>`).FindAllStringSubmatch(r, -1)
			if len(tds) != 3 {
				t.Fatalf("a row has %d cells, want 3 (state, session, last activity): %s", len(tds), r)
			}
			if !regexp.MustCompile(`^<span class="chip[^"]*" title="[a-z_]+">[^<]+</span>$`).MatchString(tds[0][1]) {
				t.Errorf("the first cell is not the state chip: %s", tds[0][1])
			}
			if !strings.Contains(tds[1][1], `class="badge"`) || !strings.Contains(tds[2][1], "<time") {
				t.Errorf("the session or time cell is malformed: %s | %s", tds[1][1], tds[2][1])
			}
		}
	}
	// a non-empty lifecycle root, guard and current execution move into the session cell as text
	var two string
	for _, g := range v3Groups(body) {
		for _, r := range g.Rows {
			if rowTitle(r) == "A two" {
				two = r
			}
		}
	}
	for _, want := range []string{"Lifecycle root", "/srv/work", "Guard: Held, running", "Current execution", "exec_77"} {
		if !strings.Contains(two, want) {
			t.Errorf("the title line of A two lacks %q: %s", want, two)
		}
	}
}

func TestV3S3ListCapNoteAndGroupCountsSum(t *testing.T) {
	var rows []Session
	for i := 0; i < 250; i++ {
		rows = append(rows, Session{Harness: "opencode", ID: fmt.Sprintf("ses_cap%04d", i), Title: fmt.Sprintf("t%d", i), Root: fmt.Sprintf("/srv/r%d", i%7), State: "idle",
			LastActivity: time.Date(2026, 11, 21, 8, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Minute)})
	}
	body := v3ListPage(t, "/sessions", rows)
	groups := v3Groups(body)
	sum := 0
	for _, g := range groups {
		sum += len(g.Rows)
		n := 0
		fmt.Sscanf(g.Count, "%d", &n)
		if n != len(g.Rows) {
			t.Errorf("group %q says %q but holds %d rows", g.Heading, g.Count, len(g.Rows))
		}
	}
	if sum != 200 {
		t.Errorf("the groups hold %d rows, want the cap of 200", sum)
	}
	if !strings.Contains(body, "Showing the first 200 of 250 sessions.") {
		t.Error("the cap note is missing")
	}
}

func TestV3S3FilterAttributesStayOnTheRows(t *testing.T) {
	body := v3ListPage(t, "/sessions", v3Sessions())
	n := len(regexp.MustCompile(`<tr data-harness="[a-z]+" data-state="[a-z_]+" data-group="grp-[0-9]+">`).FindAllString(body, -1))
	if n != 6 {
		t.Errorf("%d rows carry data-harness, data-state and data-group, want 6", n)
	}
	for _, id := range []string{`id="f-q"`, `id="f-state"`, `id="f-harness"`} {
		if !strings.Contains(body, id) {
			t.Errorf("the filter control %s is missing", id)
		}
	}
}

func TestV3S3ApiStateIsUnchanged(t *testing.T) {
	_, js, _ := v2Get(t, v2Handler(v2Src{&fakeSource{rows: v3Sessions()}}), "/api/state")
	var m struct {
		Kind     string `json:"kind"`
		Count    int    `json:"count"`
		Sessions []struct {
			ID string `json:"id"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(js), &m); err != nil {
		t.Fatal(err)
	}
	if m.Kind != "list" || m.Count != 6 || len(m.Sessions) != 6 {
		t.Errorf("/api/state changed: kind %q count %d sessions %d", m.Kind, m.Count, len(m.Sessions))
	}
	if strings.Contains(js, `"groups"`) {
		t.Error("/api/state gained a groups field: the script groups the flat model itself")
	}
}

// ---- the script ------------------------------------------------------------------------------------------------

func TestV3S3ScriptRendersTheGroupsTheServerRenders(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		rows         []Session
	}{
		{"grouped", "/sessions", v3Sessions()},
		{"archived", "/sessions?archived=1", v3Sessions()},
		{"single", "/sessions", v3Sessions()[:1]},
		{"empty", "/sessions", []Session{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := v2Handler(v2Src{&fakeSource{rows: tc.rows}})
			live, _, model, etag := serverLive(t, h, tc.target)
			var body any
			if err := json.Unmarshal(model, &body); err != nil {
				t.Fatal(err)
			}
			search := ""
			if strings.Contains(tc.target, "archived=1") {
				search = "?archived=1"
			}
			res := runJS(t, map[string]any{"dom": listDOM(), "now": v2Now.Add(-5 * time.Second).Format(time.RFC3339), "search": search, "pathname": "/sessions",
				"responses": []any{map[string]any{"status": 200, "body": body, "headers": map[string]string{"ETag": etag}}},
				"steps":     []any{map[string]any{"advance": 5000}}})
			if normHTML(res.Live) != live {
				t.Errorf("the script's live region differs from the server's.\nscript: %s\nserver: %s", normHTML(res.Live), live)
			}
		})
	}
}

// A group none of whose rows matches the filters is hidden with them, so no empty heading stays on the page.
func TestV3S3ScriptHidesAGroupWithNoMatchingRow(t *testing.T) {
	h := v2Handler(v2Src{&fakeSource{rows: v3Sessions()}})
	_, _, model, etag := serverLive(t, h, "/sessions")
	var body any
	if err := json.Unmarshal(model, &body); err != nil {
		t.Fatal(err)
	}
	res := runJS(t, map[string]any{"dom": listDOM(), "now": v2Now.Add(-5 * time.Second).Format(time.RFC3339), "search": "?q=b+one", "pathname": "/sessions",
		"responses": []any{map[string]any{"status": 200, "body": body, "headers": map[string]string{"ETag": etag}}},
		"steps":     []any{map[string]any{"advance": 5000}}})
	sections := regexp.MustCompile(`<tr class="group-row"[^>]*>`).FindAllString(res.Live, -1)
	if len(sections) != 3 {
		t.Fatalf("%d groups rendered, want 3:\n%s", len(sections), res.Live)
	}
	hidden := 0
	for _, s := range sections {
		if strings.Contains(s, "hidden") {
			hidden++
		}
	}
	if hidden != 2 {
		t.Errorf("%d groups hidden for q=b+one, want 2 (only the beta group has a matching row): %v", hidden, sections)
	}
	if strings.Contains(sections[0], "hidden") {
		t.Errorf("the beta group (first by newest activity) must stay visible: %s", sections[0])
	}
}
