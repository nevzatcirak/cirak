package dashboard

import (
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// each thing once: the page says "Step by step", "Latest", the state, the job and the said-last once (or not at all)
func TestV62bTheAgentsPageSaysEachThingOnce(t *testing.T) {
	b := fit2Get(t, fit2Source(fit2Closed()), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi")
	for _, c := range []struct {
		word string
		n    int
	}{{"Step by step", 1}, {"What it said last", 1}, {"Earlier jobs", 1}, {"Technical details", 1}, {"Result", 1}, {"Its job, from Chat", 1}} {
		if n := strings.Count(b, c.word); n != c.n {
			t.Errorf("%q stands %d times, want %d", c.word, n, c.n)
		}
	}
	wantNone(t, "the page", b, "Latest", `id="al-count"`, "What it did", `class="agent-now"`, `class="agent-did"`)
	if strings.Count(b, "Sign-in works.") != 2 { // the step and what it said last: the closing answer is the page's one answer
		t.Errorf("the closing sentence stands %d times", strings.Count(b, "Sign-in works."))
	}
	open := fit2Get(t, fit2Source(fit2Model()), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi")
	if strings.Contains(open, "What it said last") {
		t.Error("what it said last is for an agent that is finished")
	}
}

// B's P3-1 of #3215: the names of files and the words of the person go through the redaction; the list carries no token.
func TestV62bTheStepsNamesAndPromptAreRedacted(t *testing.T) {
	m := fit2Closed()
	run := &m.Runs[len(m.Runs)-1]
	run.Prompt = "fix it with " + plantedGhp
	run.Items = append(run.Items, TranscriptItem{Kind: ItemTool, Tool: "Read", Path: "/work/kindi/" + plantedGhp + ".txt", Seq: 90, At: run.Started}, TranscriptItem{Kind: ItemTool, Tool: "Write", Path: "/work/kindi/" + plantedAKIA + ".txt", Seq: 91, At: run.Started})
	b := fit2Get(t, fit2Source(m), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi")
	for _, bad := range []string{plantedGhp, plantedAKIA} {
		if strings.Contains(b, bad) {
			t.Errorf("the page carries %q", bad)
		}
	}
	if !strings.Contains(b, "[redacted]") {
		t.Error("the redaction leaves no sign")
	}
}

// B's P3-5: a partial record says so; a session of another harness has no link; a failed read is a step of its own.
func TestV62bPartialRecordNoLinkForOtherHarnessAndAFailedReadIsNotFolded(t *testing.T) {
	m := fit2Closed()
	m.Partial = true
	if b := fit2Get(t, fit2Source(m), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi"); !strings.Contains(b, "The record begins in the middle: older steps are not in it.") {
		t.Error("a partial record does not say so")
	}
	d := fit2Dash(t)
	m2 := fit2Closed()
	for ri := range m2.Runs {
		for i := range m2.Runs[ri].Items {
			m2.Runs[ri].Items[i].Seq = int64(i + 1)
		}
		m2.Runs[ri].ExecutionID = "ex"
	}
	if st := d.agentStoryOf(i18n.EN, m2, "opencode", "ses_x"); st.Whole != "" {
		t.Error("a link for a session of another harness")
	} else {
		for _, s := range st.Steps {
			if s.OpenHref != "" {
				t.Errorf("a step of another harness opens %q", s.OpenHref)
			}
		}
	}
	f := TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{{ExecutionID: "e", Items: []TranscriptItem{
		{Kind: ItemTool, Tool: "Read", Path: "/work/a.go", Seq: 1}, {Kind: ItemTool, Tool: "Read", Path: "/work/b.go", Seq: 2, Outcome: OutcomeError}, {Kind: ItemTool, Tool: "Read", Path: "/work/c.go", Seq: 3}}}}}
	st := d.agentStoryOf(i18n.EN, f, "claudecode", "ses_x")
	if len(st.Steps) != 3 || !st.Steps[1].Failed {
		t.Errorf("a failed read folds into its neighbours: %+v", st.Steps)
	}
}
