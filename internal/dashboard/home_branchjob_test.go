package dashboard

import (
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// FIX-REMOVE-PAGE part 3 (#2949): on Home the job of an agent was its branch name ("cirak/shannon"). A branch is never a job: the title, else what the agent last said, else "No job yet" / its place.
func TestABranchNameIsNeverTheJobOfAnAgentOnHome(t *testing.T) {
	for _, title := range []string{"cirak/shannon", "cirak/main/shannon"} {
		a := ProjectAgentRow{Name: "shannon", Directory: "/work/shannon", Branch: "cirak/shannon", Title: title, LastRun: hlNow}
		m := ProjectPagesModel{}
		r := projectRow("portal")
		r.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "stopped", Agents: []ProjectAgentRow{a}}}
		m.Rows = append(m.Rows, r)
		rows, _, _, _, _ := homeTable(i18n.EN, m, hlNow, homeQuery{})
		if len(rows) != 1 || rows[0].Job != "No job yet" || !rows[0].NoJob {
			t.Errorf("table, title %q: %+v", title, rows)
		}
		d := &dash{red: testRedactor()}
		if got := d.agentDid(a, "portal, main"); got != "portal, main" {
			t.Errorf("Finished last, title %q: %q", title, got)
		}
		a.Last = &AgentLast{Answer: "cirak/shannon\nFixed the sign-in."}
		if got := d.agentDid(a, "portal, main"); got != "Fixed the sign-in." {
			t.Errorf("Finished last, answer %q: %q", a.Last.Answer, got)
		}
		m.Rows[0].Workspaces[0].Agents[0].Running = false
		m.Rows[0].Workspaces[0].State = "running"
		l := i18n.EN
		working, finished := d.homeAgents(l, m, hlNow)
		for _, v := range append(working, finished...) {
			if v.Quiet == "cirak/shannon" || v.Quiet == title {
				t.Errorf("Finished today, title %q: %q", title, v.Quiet)
			}
		}
	}
	// a title that is a sentence, or a branch the person really wrote about, stays
	a := ProjectAgentRow{Name: "shannon", Directory: "/work/shannon", Branch: "cirak/shannon", Title: "Rebase cirak/shannon onto main"}
	if got := (&dash{red: testRedactor()}).agentDid(a, "portal, main"); got != "Rebase cirak/shannon onto main" {
		t.Errorf("a sentence: %q", got)
	}
}

// FIX-2979 (D's P3 of #2971): a branch that does not start with "cirak/" is a branch when it is the agent's own; a sentence that starts with a branch is still a job.
func TestAnAgentsOwnBranchIsNoJobWhateverItStartsWithAndASentenceThatStartsWithOneIs(t *testing.T) {
	d := &dash{red: testRedactor()}
	own := ProjectAgentRow{Name: "hopper", Directory: "/work/hopper", Branch: "feat/cirak-main-hopper", Title: "feat/cirak-main-hopper"}
	if got := d.agentDid(own, "portal, main"); got != "portal, main" {
		t.Errorf("own branch as the title: %q", got)
	}
	r := projectRow("portal")
	r.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "stopped", Agents: []ProjectAgentRow{own}}}
	rows, _, _, _, _ := homeTable(i18n.EN, ProjectPagesModel{Rows: []ProjectPageRow{r}}, hlNow, homeQuery{})
	if len(rows) != 1 || !rows[0].NoJob {
		t.Errorf("table: %+v", rows)
	}
	// a title that is another branch-looking word, that is not the agent's own and does not start with cirak/, is what the person wrote
	other := ProjectAgentRow{Name: "hopper", Directory: "/work/hopper", Branch: "feat/cirak-main-hopper", Title: "feat/other"}
	if got := d.agentDid(other, "portal, main"); got != "feat/other" {
		t.Errorf("another word: %q", got)
	}
	for _, title := range []string{"cirak/shannon fixed the login", "cirak/shannon: next"} {
		a := ProjectAgentRow{Name: "shannon", Directory: "/work/shannon", Branch: "cirak/shannon", Title: title}
		if got := d.agentDid(a, "portal, main"); got != title {
			t.Errorf("a sentence %q: %q", title, got)
		}
	}
}
