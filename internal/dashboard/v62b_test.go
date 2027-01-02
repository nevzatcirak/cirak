package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// V6-2b (#3225): times of the steps are written one way.
func TestV62bAStepsTimeIsTheClockOfTodayOrTheDayAndTheClock(t *testing.T) {
	now := time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		l    i18n.Lang
		at   time.Time
		want string
	}{
		{i18n.EN, now.Add(-12 * time.Minute), "17:48"},
		{i18n.EN, now.Add(-24 * time.Hour), "yesterday 18:00"},
		{i18n.EN, time.Date(2026, 12, 28, 9, 5, 0, 0, time.UTC), "28 Dec 09:05"},
		{i18n.EN, time.Date(2025, 12, 28, 9, 5, 0, 0, time.UTC), "28 Dec 2025 09:05"},
		{i18n.TR, now.Add(-24 * time.Hour), "dün 18:00"},
	} {
		if got := stepWhen(c.l, c.at, now); got != c.want {
			t.Errorf("%s %v: %q, want %q", c.l, c.at, got, c.want)
		}
	}
	if strings.Contains(stepWhen(i18n.EN, now.Add(-72*time.Hour), now), "ago") {
		t.Error("never \"3 days ago\"")
	}
}

// the script writes the same in the reader's zone: mode "st" of the time script
func TestV62bTheTimeScriptWritesTheClockOrTheDayAndTheClock(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	src, err := assets.ReadFile("assets/dashboard-time.js")
	if err != nil {
		t.Fatal(err)
	}
	js := `const src=process.argv[1];const now=Date.now();
const mk=ms=>({textContent:'',at:new Date(ms).toISOString(),getAttribute(n){return n==='data-loc'?'st':n==='datetime'?this.at:null},closest:()=>({lang:''})});
const els=[mk(now-60000),mk(now-26*3600000)];
const document={getElementById:i=>i==='i18n-words'?{textContent:'{"today":"today","yesterday":"yesterday"}'}:null,querySelectorAll:s=>s==='time[data-loc]'?els:[],querySelector:()=>null};
new Function('document','location',src)(document,{search:'',replace(){}});
console.log(JSON.stringify(els.map(e=>e.textContent)));`
	cmd := exec.Command("node", "-e", js, string(src))
	cmd.Env = append(os.Environ(), "TZ=UTC")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var got []string
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &got); err != nil {
		t.Fatalf("%s", out)
	}
	clock := func(s string) bool { return len(s) == 5 && s[2] == ':' }
	if len(got) != 2 || !clock(got[0]) || !strings.HasPrefix(got[1], "yesterday ") || !clock(strings.TrimPrefix(got[1], "yesterday ")) || strings.Contains(got[1], ",") {
		t.Errorf("times: %q", got)
	}
}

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
