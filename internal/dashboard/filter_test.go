package dashboard

import (
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

// The rc.6 hotfix (D68): the Sessions page filters by repository key and state word, and the Overview's numbers and names link to it.

func TestRepoKeyIsStableShortAndNeverThePath(t *testing.T) {
	a, b := RepoKey("/srv/work/alpha"), RepoKey("/srv/work/beta")
	if a == b || a != RepoKey("/srv/work/alpha") || !ValidRepoKey(a) || len(a) != 12 {
		t.Fatalf("keys: %q %q", a, b)
	}
	if strings.Contains(a, "alpha") || strings.Contains(a, "srv") {
		t.Fatalf("the key carries the path: %q", a)
	}
	if !ValidRepoKey(RepoKey("")) {
		t.Error("the unrooted group has no key")
	}
	for _, bad := range []string{"", "ABCDEF012345", "0123456789a", "0123456789abc", "0123456789g1", "../etc/passwd", "0123456789ab\n"} {
		if ValidRepoKey(bad) {
			t.Errorf("%q accepted as a repository key", bad)
		}
	}
}

func TestStateFilterWordsAreClosed(t *testing.T) {
	for in, want := range map[string]string{"idle": "idle", "running": "running", "waiting": "waiting_for_permission",
		"waiting_for_permission": "waiting_for_permission", "unknown": "unknown", "stalled": "stalled"} {
		if got, ok := CanonicalStateFilter(in); !ok || got != want {
			t.Errorf("%q -> %q %v, want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "Running", "completed", "failed", "running ", "idle;x", "*", "submitting"} {
		if _, ok := CanonicalStateFilter(bad); ok {
			t.Errorf("%q accepted as a state filter", bad)
		}
	}
}

func TestParseSessionFilterIgnoresEverythingOutsideTheClosedShapes(t *testing.T) {
	key := RepoKey("/srv/x")
	f := parseSessionFilter(url.Values{"repo": {key}, "state": {"waiting"}})
	if f.repo != key || f.state != "waiting_for_permission" || !f.active() {
		t.Fatalf("filter: %+v", f)
	}
	if g := parseSessionFilter(url.Values{"repo": {"/srv/x"}, "state": {"bogus"}}); g.active() {
		t.Fatalf("a value outside its shape filtered: %+v", g)
	}
	if g := parseSessionFilter(url.Values{}); g.active() {
		t.Fatal("an empty query filters")
	}
}

func TestSessionFilterMatchesRepositoryAndState(t *testing.T) {
	stall := &Liveness{StallReason: "no_progress"}
	rows := []sessionRow{
		{ID: "a", Root: "/srv/a", State: "idle"},
		{ID: "b", Root: "/srv/a", State: "running"},
		{ID: "c", Root: "/srv/a", State: "running", Liveness: stall},
		{ID: "d", Root: "/srv/b", State: "waiting_for_permission"},
		{ID: "e", Root: "", State: "unknown"},
	}
	ids := func(f sessionFilter) string {
		out, _ := f.apply(rows, "/sessions")
		var s []string
		for _, r := range out {
			s = append(s, r.ID)
		}
		return strings.Join(s, "")
	}
	for name, tc := range map[string]struct {
		f    sessionFilter
		want string
	}{
		"repo":             {sessionFilter{repo: RepoKey("/srv/a")}, "abc"},
		"state running":    {sessionFilter{state: "running"}, "bc"}, // a stalled session is a running one
		"state stalled":    {sessionFilter{state: "stalled"}, "c"},
		"repo and state":   {sessionFilter{repo: RepoKey("/srv/a"), state: "idle"}, "a"},
		"waiting":          {sessionFilter{state: "waiting_for_permission"}, "d"},
		"the unrooted":     {sessionFilter{repo: RepoKey("")}, "e"},
		"no such repo":     {sessionFilter{repo: RepoKey("/srv/none")}, ""},
		"no filter at all": {sessionFilter{}, "abcde"},
	} {
		if got := ids(tc.f); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestSessionsHrefIsClosedAndSorted(t *testing.T) {
	k := RepoKey("/srv/a")
	for _, tc := range []struct {
		repo, state string
		archived    bool
		want        string
	}{
		{"", "", false, "/sessions"},
		{"", "running", false, "/sessions?state=running"},
		{k, "", false, "/sessions?repo=" + k},
		{k, "idle", true, "/sessions?archived=1&repo=" + k + "&state=idle"},
		{"nonsense", "bogus", false, "/sessions"}, // a value outside its shape never reaches a link
	} {
		if got := sessionsHref(tc.repo, tc.state, tc.archived); got != tc.want {
			t.Errorf("(%q,%q,%v) = %q, want %q", tc.repo, tc.state, tc.archived, got, tc.want)
		}
	}
}

func TestTheSessionsPageFiltersAndSaysSo(t *testing.T) {
	now := time.Now()
	src := &fakeSource{rows: []Session{
		{Harness: "opencode", ID: "ses_a", Title: "alpha one", Root: "/srv/a", State: "idle", LastActivity: now},
		{Harness: "opencode", ID: "ses_b", Title: "beta one", Root: "/srv/b", State: "running", LastActivity: now},
	}}
	h := NewHandler(src, nil)
	code, body, _ := fetch(h, "/sessions?repo="+RepoKey("/srv/a"))
	if code != 200 || !strings.Contains(body, "alpha one") || strings.Contains(body, "beta one") || !strings.Contains(body, "Clear filter") ||
		!strings.Contains(body, "1 of 2 sessions") || strings.Contains(body, `data-poll=`) {
		t.Fatalf("repository filter: %d\n%s", code, body)
	}
	code, body, _ = fetch(h, "/sessions?repo="+RepoKey("/srv/none"))
	if code != 200 || !strings.Contains(body, "No matching sessions") || !strings.Contains(body, "repository no matching repository") {
		t.Fatalf("an unknown repository key: %d\n%s", code, body)
	}
	// a value outside its closed shape is ignored: the whole list, with its poll
	code, body, _ = fetch(h, "/sessions?repo=../etc&state=bogus")
	if code != 200 || !strings.Contains(body, "alpha one") || !strings.Contains(body, "beta one") || strings.Contains(body, "Clear filter") || !strings.Contains(body, `data-poll="list"`) {
		t.Fatalf("a malformed filter: %d", code)
	}
	// the toggle and Refresh keep the filter
	_, body, _ = fetch(h, "/sessions?repo="+RepoKey("/srv/a"))
	if !strings.Contains(body, `href="/sessions?archived=1&amp;repo=`+RepoKey("/srv/a")+`"`) {
		t.Errorf("the archived toggle dropped the filter:\n%s", body)
	}
}

func TestTheOverviewLinksCarryTheArchivedFlagAndOnlyRealTargets(t *testing.T) {
	now := time.Now()
	end := now.Add(-time.Minute)
	src := &fakeSource{
		rows: []Session{{Harness: "opencode", ID: "ses_a", Title: "alpha", Root: "/srv/a", State: "running", LastActivity: now}},
		execs: []Execution{
			{ID: "e1", State: "running", Started: now.Add(-time.Minute), Updated: now, Current: true, SessionID: "opencode:ses_a"},
			{ID: "e2", State: "completed", Started: now.Add(-3 * time.Minute), Updated: end, Ended: &end, SessionID: "opencode:ses_a"},
		},
	}
	h := NewHandler(src, nil)
	_, plain, _ := fetch(h, "/history")
	_, arch, _ := fetch(h, "/history?archived=1")
	k := RepoKey("/srv/a")
	for _, want := range []string{`href="/sessions?state=running"`, `href="/sessions?repo=` + k + `"`, `href="/sessions?repo=` + k + `&amp;state=running"`, `href="/executions"`} {
		if !strings.Contains(plain, want) {
			t.Errorf("the Overview has no %s", want)
		}
	}
	for _, want := range []string{`href="/sessions?archived=1&amp;state=running"`, `href="/sessions?archived=1&amp;repo=` + k + `"`, `href="/executions?archived=1"`} {
		if !strings.Contains(arch, want) {
			t.Errorf("the archived Overview has no %s", want)
		}
	}
	// a legend item with no executions is not a link (nothing to open)
	if strings.Contains(plain, `ob-swatch ob-failed`) && strings.Contains(plain, `<a class="ob-link" href="/executions"><span class="ob-swatch ob-failed"`) {
		t.Error("a legend item with a zero count is a link")
	}
	// the JSON twin does not carry the links
	_, js, _ := fetch(h, "/api/state/overview")
	if strings.Contains(js, "/sessions?") {
		t.Errorf("the overview JSON twin carries a filter link: %s", js)
	}
}

func TestAChipOfAWordThatIsNotAStateFilterIsNotALink(t *testing.T) {
	k := RepoKey("/srv/a")
	for _, w := range []string{"completed", "failed", "submitting", "archived", "interrupted", ""} {
		if got := stateHref(k, w, false); got != "" {
			t.Errorf("stateHref(%q) = %q: a link that would show every session", w, got)
		}
	}
	if got := stateHref(k, "idle", true); got != "/sessions?archived=1&repo="+k+"&state=idle" {
		t.Errorf("stateHref idle = %q", got)
	}
}

func TestTheClearFilterLinkLeadsToTheUnfilteredList(t *testing.T) {
	now := time.Now()
	src := &fakeSource{rows: []Session{{Harness: "opencode", ID: "ses_a", Title: "alpha one", Root: "/srv/a", State: "idle", LastActivity: now}}}
	h := NewHandler(src, nil)
	k := RepoKey("/srv/a")
	_, body, _ := fetch(h, "/sessions?repo="+k+"&state=idle")
	if !strings.Contains(body, `<a class="btn" href="/sessions">Clear filter</a>`) {
		t.Errorf("the clear link keeps the filter:\n%s", body)
	}
	_, body, _ = fetch(h, "/sessions?archived=1&repo="+k)
	if !strings.Contains(body, `<a class="btn" href="/sessions?archived=1">Clear filter</a>`) {
		t.Errorf("the clear link of an archived view drops the archived flag:\n%s", body)
	}
	_, body, _ = fetch(h, "/sessions?repo="+RepoKey("/srv/none"))
	if !strings.Contains(body, `href="/sessions">Clear filter</a>`) {
		t.Errorf("the empty-result state has no clear link:\n%s", body)
	}
}

// Review #1065 P2-1 (rc.6 hotfix): the list script rewrites the address bar after it loads (JS-4). On a page the SERVER filtered it must keep
// the server's values: the repository key and any state word the server accepts, including the ones the state select has no option for
// (`stalled`, the short `waiting`). Without that, reload, share or copy of a filtered page lost its filter.
func TestTheListScriptKeepsTheServerFilterInTheAddressBar(t *testing.T) {
	rows := []map[string]any{
		sessionTR("opencode", "running", "Fix flaky retry test ses_demo0001 /srv/work/payments-api/services/billing"),
		sessionTR("opencode", "idle", "Spike cache ses_demo0003 /srv/work/spikes/cache"),
	}
	key := RepoKey("/srv/work/spikes/cache")
	for name, tc := range map[string]struct{ search, want string }{
		"repository":              {"?repo=" + key, "/sessions?repo=" + key},
		"stalled has no option":   {"?state=stalled", "/sessions?state=stalled"},
		"waiting has no option":   {"?state=waiting", "/sessions?state=waiting"},
		"archived repo and state": {"?archived=1&repo=" + key + "&state=idle", "/sessions?archived=1&repo=" + key + "&state=idle"},
		"a state the select has":  {"?state=running", "/sessions?state=running"},
	} {
		res := runJS(t, map[string]any{"dom": listDOM(rows...), "pathname": "/sessions", "search": tc.search,
			"steps": []any{map[string]any{"read": []string{"f-state"}}}})
		if len(res.Log.ReplaceState) == 0 {
			t.Errorf("%s: the script never wrote the address bar", name)
			continue
		}
		for _, got := range res.Log.ReplaceState {
			if got != tc.want {
				t.Errorf("%s: replaceState %q, want %q (the server filter was dropped)", name, got, tc.want)
			}
		}
	}
	// a value that is not a server filter value is not kept (the address bar never echoes arbitrary text)
	res := runJS(t, map[string]any{"dom": listDOM(rows...), "pathname": "/sessions", "search": "?repo=../etc&state=bogus",
		"steps": []any{map[string]any{"read": []string{"f-state"}}}})
	for _, got := range res.Log.ReplaceState {
		if got != "/sessions" {
			t.Errorf("a malformed server filter was echoed: %q", got)
		}
	}
}

// The word list of the list script is the server's: a new state word in one place and not the other would drop that filter from the address bar.
func TestTheListScriptKnowsTheSameStateWordsAsTheServer(t *testing.T) {
	b, err := os.ReadFile("assets/dashboard.js")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`var serverStates = \[([^\]]*)\]`).FindSubmatch(b)
	if m == nil {
		t.Fatal("dashboard.js has no serverStates list")
	}
	var js []string
	for _, w := range regexp.MustCompile(`'([a-z_]+)'`).FindAllSubmatch(m[1], -1) {
		js = append(js, string(w[1]))
	}
	var go_ []string
	for w := range stateFilterWords {
		go_ = append(go_, w)
	}
	sort.Strings(js)
	sort.Strings(go_)
	if strings.Join(js, ",") != strings.Join(go_, ",") {
		t.Fatalf("the script's state words %v differ from the server's %v", js, go_)
	}
}
