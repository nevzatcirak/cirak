package dashboard

import (
	"strings"
	"testing"
	"time"
)

// FIX-2689 (task #2708, A's P2-1 of #2700): the quiet Home's agent words go through the same cleaning and redaction as the agent's own page.

func homeWithLast(t *testing.T, answer string, opts Options) string {
	t.Helper()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	m := stoppedAgentModel("stopped", &AgentLast{Answer: answer})
	m.Rows[0].Workspaces[0].Agents[0].LastRun = now.Add(-30 * time.Hour)
	opts.Now = func() time.Time { return now }
	opts.Projects = fakeProjectPages{m: m}
	return fitGet(NewHandlerOptions(&fakeSource{}, nil, opts), "/")
}

func lastRow(b string) string {
	i := strings.Index(b, `id="h-last"`)
	if i < 0 {
		return ""
	}
	e := b[i:]
	return e[:strings.Index(e, "</ul>")]
}

func TestTheQuietHomeHidesASecretInTheFirstSentence(t *testing.T) {
	r := lastRow(homeWithLast(t, "I used ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ123456 to push. Done.", Options{}))
	if r == "" || strings.Contains(r, "ghp_") || strings.Contains(r, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		t.Errorf("a token reaches Home: %s", r)
	}
}

// A token that the cut at 80 characters would split in two is hidden whole first.
func TestACutThroughATokenCannotLetItsStartThrough(t *testing.T) {
	r := lastRow(homeWithLast(t, strings.Repeat("a", 68)+" ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ123456 pushed.", Options{}))
	if r == "" || strings.Contains(r, "ghp_") {
		t.Errorf("the start of a token reaches Home: %s", r)
	}
}

func TestTheQuietHomeStripsEscapesOverridesAndBells(t *testing.T) {
	for name, in := range map[string]string{"escape": "Fixed \x1b[31mred\x1b[0m text.", "override": "Fixed \u202egnp.exe text.", "bell": "Fixed\x07 text."} {
		r := lastRow(homeWithLast(t, in, Options{}))
		if r == "" || strings.ContainsAny(r, "\x1b\x07\u202e") || strings.Contains(r, "[31m") && strings.Contains(r, "\x1b") {
			t.Errorf("%s reaches Home: %q", name, r)
		}
	}
}

func TestTheQuietHomeHidesAnOperatorsExtraWord(t *testing.T) {
	red, err := RedactorFromEnv(func(k string) string {
		if k == EnvRedactExtra {
			return `["corp-[0-9a-f]{8}"]`
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	r := lastRow(homeWithLast(t, "Deployed corp-0123abcd today. More.", Options{Redactor: red}))
	if r == "" || strings.Contains(r, "corp-0123abcd") {
		t.Errorf("the operator's extra word reaches Home: %s", r)
	}
}

// A's P3-3: the sentence is not cut at an abbreviation.
func TestTheFirstSentenceIsNotCutAtAnAbbreviation(t *testing.T) {
	d := &dash{red: testRedactor()}
	for in, want := range map[string]string{
		"Use a token, e.g. a short one. Then more.": "Use a token, e.g. a short one.",
		"Fixed the build i.e. the cache. Next.":     "Fixed the build i.e. the cache.",
		"Ran the tests, etc. All passed. Next.":     "Ran the tests, etc. All passed.",
		"Done. More.":                               "Done.",
	} {
		if got := d.agentDid(ProjectAgentRow{Last: &AgentLast{Answer: in}}, "p, main"); got != want {
			t.Errorf("agentDid(%q) = %q, want %q", in, got, want)
		}
	}
}

// A's P3-2: Ready to go on is cut at three and says how many more are ready.
func TestReadyToGoOnSaysHowManyMoreAreReady(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	q := quietFixture(now)
	var as []ProjectAgentRow
	for _, n := range []string{"alpha", "bravo", "charlie", "delta", "echo"} {
		as = append(as, ProjectAgentRow{Name: n, Directory: "/work/" + n, Branch: "x"})
	}
	q.one.Rows[0].Workspaces[0].Agents = as
	q.one.Rows[0].Workspaces[1].Agents = nil
	b := homeOf(t, &countingOne{quietPages: q})
	if !strings.Contains(b, `<p class="label home-more">2 more are ready.</p>`) {
		t.Error("no count of the agents that are not listed")
	}
	q.one.Rows[0].Workspaces[0].Agents = as[:4] // RC29-EYES (#2813): one more is "1 more is ready."
	if b := homeOf(t, &countingOne{quietPages: q}); !strings.Contains(b, `<p class="label home-more">1 more is ready.</p>`) || strings.Contains(b, "1 more are") {
		t.Error("the count of one is not said in the singular")
	}
	q.one.Rows[0].Workspaces[0].Agents = as[:3]
	if b := homeOf(t, &countingOne{quietPages: q}); strings.Contains(b, "home-more") {
		t.Error("a count with nothing more")
	}
}

func testRedactor() *Redactor {
	r, _ := RedactorFromEnv(func(string) string { return "" })
	return r
}

// RC29-EYES (#2813) item 3: the second line of an agent under "Finished last" says the job, never a path ("/work/shannon" was seen on the live console).
func TestAPathIsNeverTheSecondLineOfAnAgentAndTheJobStandsInItsPlace(t *testing.T) {
	d := &dash{red: testRedactor()}
	for name, c := range map[string]struct {
		a    ProjectAgentRow
		want string
	}{
		"the title is the folder":         {ProjectAgentRow{Name: "shannon", Title: "/work/shannon"}, "cirak, main"},
		"the answer is one path":          {ProjectAgentRow{Name: "shannon", Last: &AgentLast{Answer: "/work/shannon"}}, "cirak, main"},
		"the answer starts with a path":   {ProjectAgentRow{Name: "shannon", Last: &AgentLast{Answer: "/work/shannon\nFixed the login test."}}, "Fixed the login test."},
		"a home path and a title":         {ProjectAgentRow{Name: "shannon", Last: &AgentLast{Answer: "~/src/app"}, Title: "Write the docs"}, "Write the docs"},
		"a relative path":                 {ProjectAgentRow{Name: "shannon", Title: "../cirak"}, "cirak, main"},
		"a drive path":                    {ProjectAgentRow{Name: "shannon", Title: `C:\work\shannon`}, "cirak, main"},
		"a sentence that holds a path":    {ProjectAgentRow{Name: "shannon", Title: "Fix /work/shannon/login.go"}, "Fix /work/shannon/login.go"},
		"a sentence that starts with one": {ProjectAgentRow{Name: "shannon", Title: "/work/shannon fixed the login"}, "/work/shannon fixed the login"},
		"a real job":                      {ProjectAgentRow{Name: "shannon", Title: "Test the sign-in"}, "Test the sign-in"},
		"nothing at all is empty":         {ProjectAgentRow{Name: "shannon"}, ""}, // LANG-ONTO-MAIN: the kind stands beside the name (D212), not under it
	} {
		if got := d.agentDid(c.a, "cirak, main"); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestFinishedLastNeverShowsAFolderOnTheSecondLine(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	q := quietFixture(now)
	q.one.Rows[0].Workspaces[0].Agents = []ProjectAgentRow{{Name: "shannon", Directory: "/work/shannon", Title: "/work/shannon", LastRun: now.Add(-30 * time.Hour)}}
	q.one.Rows[0].Workspaces[1].Agents = nil
	b := homeOf(t, &countingOne{quietPages: q})
	if strings.Contains(b, ">/work/shannon<") {
		t.Error("a path is the second line of an agent")
	}
	if !strings.Contains(b, "cirak, main") {
		t.Error("the job's name is not said")
	}
}
