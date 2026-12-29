package publish

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// MRG-2 (task #2476): the request of level "ask" and the person's decision. The fake GitHub is MRG-1's.

func (r *mrig) ask() AskResult { return r.m.Ask(context.Background(), r.req) }

func (r *mrig) decide(id, action string) DecideResult {
	return r.m.Decide(context.Background(), mProject, id, action, "operator", projects.Remote{Org: "org", Repo: "repo"}, "squash")
}

func (r *mrig) asks(t *testing.T) []AskRecord {
	t.Helper()
	a, err := Asks(r.dir, mProject, r.m.Now())
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (r *mrig) redChecks() {
	r.f.over["GET /repos/org/repo/commits/"+mHead+"/check-runs"] = mresp{body: map[string]any{"total_count": 2, "check_runs": []map[string]any{
		{"name": "Go checks", "status": "completed", "conclusion": "failure"}, {"name": "GoReleaser snapshot", "status": "completed", "conclusion": "success"}}}}
}

func TestARequestWaitsForAPersonAndMergesNothing(t *testing.T) {
	r := newMRig(t)
	a := r.ask()
	if a.Word != "" || len(a.ID) != 32 || a.Existing {
		t.Fatalf("%+v", a)
	}
	r.noPut(t)
	got := r.asks(t)
	if len(got) != 1 || got[0].State != "pending" || got[0].Head != mHead || got[0].PR != 7 || got[0].Files != 2 {
		t.Fatalf("%+v", got)
	}
	if got[0].Title != "<script>alert(1)</script>" { // GitHub's text, kept as text; the page escapes it
		t.Errorf("title %q", got[0].Title)
	}
	fi, err := os.Stat(filepath.Join(r.dir, mProject, "merge_asks.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the file: %v %v", fi, err)
	}
	if !strings.Contains(r.logs.String(), "workspace_merge") || !strings.Contains(r.logs.String(), "outcome=requested") || !strings.Contains(r.logs.String(), "level=ask") {
		t.Errorf("the audit: %q", r.logs.String())
	}
	if e := r.entry(t); e.Merge != nil {
		t.Errorf("a request marked the record: %+v", e.Merge)
	}
}

func TestTheSameRequestAgainIsTheSameRequest(t *testing.T) {
	r := newMRig(t)
	a := r.ask()
	b := r.ask()
	if b.ID != a.ID || !b.Existing || len(r.asks(t)) != 1 {
		t.Fatalf("%+v %+v", a, b)
	}
}

func TestARequestThatWouldBeRefusedIsRefusedToChatAndShownToNobody(t *testing.T) {
	r := newMRig(t)
	r.redChecks()
	a := r.ask()
	if a.Word != WordMergeChecksFailed || a.ID != "" {
		t.Fatalf("%+v", a)
	}
	if len(r.asks(t)) != 0 {
		t.Error("a refused request is on the card")
	}
	r.noPut(t)
	if !strings.Contains(r.logs.String(), "word=merge_checks_failed") {
		t.Errorf("the refusal is not audited: %q", r.logs.String())
	}
}

func TestTheClickMergesAfterEveryRuleRanAgainAndOnlyOnce(t *testing.T) {
	r := newMRig(t)
	a := r.ask()
	d := r.decide(a.ID, "merge")
	if d.Word != "" || !d.Merged || d.MergeCommit != mOther {
		t.Fatalf("%+v", d)
	}
	if r.f.count("PUT ") != 1 {
		t.Fatalf("%d merges", r.f.count("PUT "))
	}
	if p := r.f.puts[0]; p["sha"] != mHead || p["merge_method"] != "squash" {
		t.Errorf("the merge body: %v", p)
	}
	if got := r.asks(t); got[0].State != "merged" || got[0].By != "operator" || got[0].Commit != mOther {
		t.Errorf("%+v", got[0])
	}
	if !strings.Contains(r.logs.String(), "decider=console") {
		t.Errorf("the audit does not say who decided: %q", r.logs.String())
	}
	if d2 := r.decide(a.ID, "merge"); d2.Word != WordMergeRequestDone || d2.Merged || r.f.count("PUT ") != 1 {
		t.Errorf("a second click: %+v, %d merges", d2, r.f.count("PUT "))
	}
}

func TestTheClickDoesNotSkipARuleTheChecksWentRedSinceTheRequest(t *testing.T) {
	r := newMRig(t)
	a := r.ask()
	r.redChecks()
	d := r.decide(a.ID, "merge")
	if d.Merged || d.Word != WordMergeChecksFailed {
		t.Fatalf("%+v", d)
	}
	r.noPut(t)
	if got := r.asks(t); got[0].State != "failed" || got[0].Word != WordMergeChecksFailed {
		t.Errorf("%+v", got[0])
	}
}

func TestARequestExpiresAfterThirtyMinutes(t *testing.T) {
	r := newMRig(t)
	a := r.ask()
	now := r.m.Now()
	r.m.Now = func() time.Time { return now.Add(29*time.Minute + 59*time.Second) }
	if got := r.asks(t); got[0].State != "pending" {
		t.Errorf("at 29:59 %+v", got[0])
	}
	r.m.Now = func() time.Time { return now.Add(30 * time.Minute) }
	if d := r.decide(a.ID, "merge"); d.Word != WordMergeRequestExpired || d.Merged {
		t.Errorf("%+v", d)
	}
	r.noPut(t)
	if got := r.asks(t); got[0].State != "expired" {
		t.Errorf("%+v", got[0])
	}
}

func TestDecliningBlocksTheHeadForAnHourAndMergesNothing(t *testing.T) {
	r := newMRig(t)
	a := r.ask()
	if d := r.decide(a.ID, "decline"); !d.Declined || d.Word != "" {
		t.Fatalf("%+v", d)
	}
	r.noPut(t)
	if got := r.asks(t); got[0].State != "declined" {
		t.Errorf("%+v", got[0])
	}
	if b := r.ask(); b.Word != WordMergeLimit || b.ID != "" {
		t.Errorf("the declined head asked again: %+v", b)
	}
	if !strings.Contains(r.logs.String(), "outcome=declined") {
		t.Errorf("not audited: %q", r.logs.String())
	}
}

func TestADecisionNeedsARequestOfThisProjectInItsShape(t *testing.T) {
	r := newMRig(t)
	a := r.ask()
	for name, c := range map[string][2]string{"no id": {"", "merge"}, "a short id": {"abc", "merge"}, "an upper-case id": {strings.ToUpper(a.ID), "merge"}, "an unknown id": {strings.Repeat("0", 32), "merge"},
		"a word for an action": {a.ID, "approve"}, "an empty action": {a.ID, ""}} {
		if d := r.decide(c[0], c[1]); d.Word != WordMergeRequestUnknown || d.Merged || d.Declined {
			t.Errorf("%s: %+v", name, d)
		}
	}
	if d := r.m.Decide(context.Background(), "other", a.ID, "merge", "operator", projects.Remote{Org: "org", Repo: "repo"}, "squash"); d.Word != WordMergeRequestUnknown {
		t.Errorf("another project's request: %+v", d)
	}
	if d := r.m.Decide(context.Background(), mProject, a.ID, "merge", "Bad Name!", projects.Remote{Org: "org", Repo: "repo"}, "squash"); d.Word != WordMergeRequestUnknown {
		t.Errorf("an operator that is not a word: %+v", d)
	}
	r.noPut(t)
}

func TestARequestIsNotCarriedOutForAnotherRepository(t *testing.T) {
	r := newMRig(t)
	a := r.ask()
	d := r.m.Decide(context.Background(), mProject, a.ID, "merge", "operator", projects.Remote{Org: "org", Repo: "other"}, "squash")
	if d.Merged || d.Word != WordMergeNotOurs {
		t.Fatalf("%+v", d)
	}
	r.noPut(t)
}

func TestTwoClicksAtOnceMergeOnce(t *testing.T) {
	r := newMRig(t)
	a := r.ask()
	var wg sync.WaitGroup
	res := make([]DecideResult, 6)
	for i := range res {
		wg.Add(1)
		go func(i int) { defer wg.Done(); res[i] = r.decide(a.ID, "merge") }(i)
	}
	wg.Wait()
	merged := 0
	for _, d := range res {
		if d.Merged {
			merged++
		} else if d.Word != WordMergeRequestDone {
			t.Errorf("%+v", d)
		}
	}
	if merged != 1 || r.f.count("PUT ") != 1 {
		t.Errorf("%d merged, %d merge calls", merged, r.f.count("PUT "))
	}
}

func TestAProjectHoldsAtMostTenPendingRequests(t *testing.T) {
	r := newMRig(t)
	file := askFile{V: 1}
	for i := 0; i < maxPendingAsk; i++ {
		file.Entries = append(file.Entries, AskRecord{ID: fmt.Sprintf("%032x", i+1), WorkspaceID: "ws-x", Name: "x", Agent: "a" + string(rune('0'+i)), Org: "org", Repo: "repo", PR: 100 + i,
			Head: mOther, At: r.now.Format(time.RFC3339), Expires: r.now.Add(time.Minute).Format(time.RFC3339), State: "pending"})
	}
	if err := saveAsks(r.dir, mProject, file); err != nil {
		t.Fatal(err)
	}
	if a := r.ask(); a.Word != WordMergeLimit {
		t.Errorf("%+v", a)
	}
}

func TestADamagedRequestsFileIsNeverRepairedOrTrusted(t *testing.T) {
	for name, content := range map[string]string{"not json": "{", "an unknown field": `{"v":1,"entries":[],"x":1}`, "a bad id": `{"v":1,"entries":[{"id":"zz","workspace_id":"w","agent":"a","org":"org","repo":"repo","pr":1,"head":"` + mHead + `","at":"2026-12-29T10:00:00Z","expires":"2026-12-29T10:30:00Z","state":"pending"}]}`,
		"a state of nobody's": `{"v":1,"entries":[{"id":"` + strings.Repeat("a", 32) + `","workspace_id":"w","agent":"a","org":"org","repo":"repo","pr":1,"head":"` + mHead + `","at":"2026-12-29T10:00:00Z","expires":"2026-12-29T10:30:00Z","state":"maybe"}]}`} {
		r := newMRig(t)
		p := filepath.Join(r.dir, mProject, "merge_asks.json")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if a := r.ask(); a.Word != WordMergeUnavailable || a.ID != "" {
			t.Errorf("%s: ask %+v", name, a)
		}
		if d := r.decide(strings.Repeat("a", 32), "merge"); d.Word != WordMergeUnavailable || d.Merged {
			t.Errorf("%s: decide %+v", name, d)
		}
		if b, _ := os.ReadFile(p); string(b) != content {
			t.Errorf("%s: the file was changed", name)
		}
		r.noPut(t)
	}
}

func TestTheTitleOfACardIsPlainTextOfOneLine(t *testing.T) {
	for in, want := range map[string]string{"a  b\n\tc": "a b c", "\x00x\x1b[31my": "x [31my", "  ": "", strings.Repeat("é", 300): strings.Repeat("é", maxAskTitle), "a b": "a b"} {
		if got := cleanTitle(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
