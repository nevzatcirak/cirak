package dashboard

import (
	"strings"
	"testing"
)

// Task #1099 findings 2, 4 and 5 (rc.7 live): a repository whose sessions have no recorded activity (Claude sessions run in a terminal) still gets its
// "Open in VS Code" link; the OpenCode terminal hint shows the per-session form; the Claude diff and executions lines say why they differ from OpenCode's.

func TestARepositoryWithoutAnyRecordedActivityStillGetsItsCodeLink(t *testing.T) {
	rows := []sessionRow{
		{ID: "claudecode:aaaa", Root: "/srv/work/a", RootLabel: "workers/a", State: "idle"},
		{ID: "claudecode:bbbb", Root: "/srv/work/b", RootLabel: "workers/b", State: "idle"},
	}
	link := func(admitted []string, root string) (string, bool) {
		for _, r := range admitted {
			if r == root {
				return "https://code.example.test/?folder=" + root, true
			}
		}
		return "", false
	}
	repos := buildRepos(rows, link, false)
	if len(repos) != 2 {
		t.Fatalf("%d repositories", len(repos))
	}
	for _, r := range repos {
		if r.CodeHref != "https://code.example.test/?folder="+r.Root {
			t.Errorf("%s has no code link without activity: %q", r.Root, r.CodeHref)
		}
		if r.LastISO != "" {
			t.Errorf("%s: an activity time was invented: %q", r.Root, r.LastISO)
		}
	}
	// a group where one row has activity keeps using that row (unchanged behaviour)
	rows2 := []sessionRow{
		{ID: "opencode:ses_a", Root: "/srv/work/a", RootLabel: "workers/a", State: "idle", LastISO: "2026-12-10T21:00:00Z", LastActivity: "21:00"},
		{ID: "claudecode:aaaa", Root: "/srv/work/a", RootLabel: "workers/a", State: "idle"},
	}
	if r := buildRepos(rows2, link, false); len(r) != 1 || r[0].CodeHref == "" || r[0].LastISO != "2026-12-10T21:00:00Z" {
		t.Fatalf("%+v", r)
	}
	// no link configured: none, with or without activity
	if r := buildRepos(rows, nil, false); r[0].CodeHref != "" {
		t.Fatalf("a link without a builder: %q", r[0].CodeHref)
	}
}

func TestTheOpenCodeTerminalHintIsThePerSessionForm(t *testing.T) {
	lines := terminalLines(harnessOpenCode, "ses_0123456789abcdef")
	if len(lines) != 1 || lines[0].Line != "opencode attach <harness.opencode.url> --session ses_0123456789abcdef" {
		t.Fatalf("%+v", lines)
	}
	n := lines[0].Note
	for _, want := range []string{"UNVERIFIED", "v1.19.6", "opencode attach --help", "harness.opencode.url"} {
		if !strings.Contains(n, want) {
			t.Errorf("the note lacks %q: %s", want, n)
		}
	}
	if strings.Contains(lines[0].Line, "4196") || strings.Contains(lines[0].Line, "127.0.0.1") {
		t.Fatalf("a literal port or host in the hint: %s", lines[0].Line)
	}
}

func TestTheNoGitReasonSaysWhyClaudeDiffersFromOpenCode(t *testing.T) {
	got := unavailableReason(ErrNoGit)
	for _, want := range []string{"the Bridge runs no git (ADR-023 section 1.3)", "no native diff", "OpenCode"} {
		if !strings.Contains(got, want) {
			t.Errorf("the reason lacks %q: %s", want, got)
		}
	}
}

// Finding 5: the empty executions line of a Claude session says why (a session run in a terminal has none), an OpenCode session's line is unchanged.
func TestTheEmptyExecutionsLineOfAClaudeSessionExplainsItself(t *testing.T) {
	var calls s5Calls
	_, cl := s5Page(t, s5Source(), calls.link, "/session/claudecode/"+s5Claude)
	for _, want := range []string{"No executions recorded by this Bridge process.", "run in a terminal", "modification time", "never its content", "ADR-021"} {
		if !strings.Contains(cl, want) {
			t.Errorf("the Claude detail page lacks %q", want)
		}
	}
	_, oc := s5Page(t, s5Source(), calls.link, "/session/opencode/"+s5OC+"/details")
	if !strings.Contains(oc, "No executions recorded by this Bridge process.") || strings.Contains(oc, "run in a terminal") {
		t.Errorf("the OpenCode detail page changed")
	}
}
