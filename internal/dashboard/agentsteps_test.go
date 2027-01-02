package dashboard

import (
	"regexp"
	"strings"
	"testing"
)

// withoutStory cuts the list of steps (V6-2) out of a page, for the tests of the blocks that stood before it.
func withoutStory(b string) string {
	return regexp.MustCompile(`(?s)<section class="asteps".*?</section>`).ReplaceAllString(b, "")
}

func storyPage(t *testing.T) string {
	t.Helper()
	m := fit2Model()
	for ri := range m.Runs {
		if m.Runs[ri].ExecutionID == "" {
			m.Runs[ri].ExecutionID = "ex" + string(rune('a'+ri))
		}
		for i := range m.Runs[ri].Items {
			m.Runs[ri].Items[i].Seq = int64(i + 1)
		}
	}
	return fit2Get(t, fit2Source(m), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi")
}

func TestV62TheStepsAreListedNewestFirstWithTheAgentsOwnSentences(t *testing.T) {
	b := storyPage(t)
	wantAll(t, "the steps", b, `<section class="asteps" id="asteps"`, `<ol id="as-list"`, `data-st="think"`, "class=\"as-say\">Sign-in works.\nA second person is refused, as it should be.</p>", "Read 7 files", "Wrote refusal.go", `data-item="s1-11"`, `class="bad">`, "Ran a command, it did not work")
	if i, j := strings.Index(b, "Sign-in works.\nA second"), strings.Index(b, "Looking at the sign-in first"); i < 0 || j < 0 || i > j {
		t.Errorf("the newest sentence must come before the oldest (%d, %d)", i, j)
	}
	if n := strings.Count(b, `<li data-st=`); n > 30 {
		t.Errorf("%d steps, at most 30", n)
	}
}

// ADR-041 invariant 8, D260: what a tool was given or gave back is never in the page's own answer; a step carries only the addresses of the existing per-item route, which is read on request.
func TestV62AStepsInputAndOutputAreNeverInThePagesOwnAnswer(t *testing.T) {
	b := storyPage(t)
	in := regexp.MustCompile(`class="as-io" href="(/session/claudecode/[^"]+/transcript/output/[^"/]+/both)" data-sheet=`).FindAllStringSubmatch(b, -1)
	if len(in) == 0 {
		t.Fatal("no step opens its input and output through the per-item route")
	}
	if n := strings.Count(b, `class="as-io"`); n != len(in) || n > 30 {
		t.Errorf("one word per step: %d links, %d of the route", n, len(in))
	}
	wantNone(t, "the page's own answer", b, "<pre", "tr-part-text", "fetch(")
}

func TestV62ReadsBesideEachOtherAreOneStep(t *testing.T) {
	b := storyPage(t)
	if n := strings.Count(b, "Read 7 files"); n != 1 {
		t.Errorf("the six reads are %d steps, want one", n)
	}
}

func TestV62AnAgentWithoutARecordSaysSoInOneLine(t *testing.T) {
	m := fit2Model()
	m.Runs = m.Runs[:0]
	b := fit2Get(t, fit2Source(m), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi")
	if strings.Contains(b, `id="as-list"`) {
		t.Error("a list of steps for a record that holds none")
	}
}

func TestV62ThirtyStepsThenTheWholeConversation(t *testing.T) {
	m := fit2Model()
	run := &m.Runs[len(m.Runs)-1]
	run.Items = nil
	for i := 0; i < 80; i++ {
		tool := []string{"Bash", "Edit", "Read"}[i%3]
		run.Items = append(run.Items, TranscriptItem{Kind: ItemTool, Tool: tool, Path: "/work/kindi/f" + string(rune('a'+i%20)) + ".go", Seq: int64(i + 1), At: run.Started})
	}
	b := fit2Get(t, fit2Source(m), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi")
	if n := strings.Count(b, `<li data-st=`); n != 30 {
		t.Errorf("%d steps, want exactly 30", n)
	}
	wantAll(t, "the older steps", b, `<a class="act" href="/session/claudecode/`, `/transcript">The whole conversation</a>`)
}

// fit2Closed is the model of fit2Model whose newest run has ended: "What it said last" is shown for a finished agent only (V6-2b).
func fit2Closed() TranscriptModel {
	m := fit2Model()
	m.Runs[len(m.Runs)-1].Ended, m.Runs[len(m.Runs)-1].State = v2Now, "completed"
	return m
}
