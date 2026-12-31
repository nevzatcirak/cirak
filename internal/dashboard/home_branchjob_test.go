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
