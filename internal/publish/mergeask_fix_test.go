package publish

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// FIX-2498 (task #2507, the findings of review #2499 on PR #2498).

func (r *mrig) calls(t *testing.T) int {
	t.Helper()
	l, err := loadLedger(r.dir, mProject)
	if err != nil {
		t.Fatal(err)
	}
	return l.within(r.m.Now(), kindCall, "")
}

func (r *mrig) spend(t *testing.T, n int) {
	t.Helper()
	l, err := loadLedger(r.dir, mProject)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		l = l.add(r.m.Now(), kindCall, "")
	}
	if err := saveLedger(r.dir, mProject, l); err != nil {
		t.Fatal(err)
	}
}

// P2-1: the same request asked again is found before rule 9's count, so it costs nothing and asks GitHub nothing.
func TestTheSameRequestAgainCostsNoCall(t *testing.T) {
	r := newMRig(t)
	a := r.ask()
	gets := r.f.count("GET ")
	for i := 0; i < 8; i++ {
		if b := r.ask(); b.ID != a.ID || !b.Existing {
			t.Fatalf("ask %d: %+v", i+2, b)
		}
	}
	if n := r.calls(t); n != 1 {
		t.Errorf("rule 9 counts %d calls for one request asked nine times", n)
	}
	if r.f.count("GET ") != gets {
		t.Errorf("the same request again asked GitHub: %d calls, %d before", r.f.count("GET "), gets)
	}
	if d := r.decide(a.ID, "merge"); !d.Merged {
		t.Errorf("the person's click after Chat's repeats: %+v", d)
	}
}

// P2-1: Chat's asking leaves the person's click a share of the hourly count.
func TestChatsAskingCannotUseUpThePersonsClick(t *testing.T) {
	r := newMRig(t)
	a := r.ask()
	r.spend(t, r.m.MaxPerHour-clickShare-1) // with the request's own call: all of Chat's share is spent
	other := r.req
	other.ExpectedHead = mOther
	if b := r.ask(); b.ID != a.ID { // the same request is still found
		t.Fatalf("%+v", b)
	}
	r.req = other
	if b := r.ask(); b.Word != WordMergeLimit || b.ID != "" {
		t.Fatalf("Chat asked past its share: %+v", b)
	}
	if d := r.decide(a.ID, "merge"); !d.Merged || d.Word != "" {
		t.Errorf("the person's click was used up by Chat: %+v", d)
	}
}

// P2-1, P3-2: a click that meets the limit, checks still running or GitHub out of reach does not spend the request: it waits, and a later click merges.
func TestATransientRefusalAtTheClickLeavesTheRequestWaiting(t *testing.T) {
	for _, c := range []struct {
		name string
		word string
		set  func(r *mrig, t *testing.T)
	}{
		{"the limit", WordMergeLimit, func(r *mrig, t *testing.T) { r.spend(t, r.m.MaxPerHour) }},
		{"checks pending", WordMergeChecksPending, func(r *mrig, t *testing.T) {
			r.f.over["GET /repos/org/repo/commits/"+mHead+"/check-runs"] = mresp{body: map[string]any{"total_count": 2, "check_runs": []map[string]any{
				{"name": "Go checks", "status": "in_progress"}, {"name": "GoReleaser snapshot", "status": "completed", "conclusion": "success"}}}}
		}},
		{"unavailable", WordMergeUnavailable, func(r *mrig, t *testing.T) {
			r.f.over["GET /repos/org/repo/pulls/7"] = mresp{status: 502, raw: "bad gateway"}
		}},
	} {
		r := newMRig(t)
		a := r.ask()
		c.set(r, t)
		if d := r.decide(a.ID, "merge"); d.Merged || d.Word != c.word {
			t.Fatalf("%s: %+v", c.name, d)
		}
		r.noPut(t)
		if got := r.asks(t); got[0].State != "pending" || got[0].Word != "" || got[0].By != "" {
			t.Errorf("%s: the request was spent: %+v", c.name, got[0])
		}
		r.f.over = map[string]mresp{}
		r.m.MaxPerHour = 100
		if d := r.decide(a.ID, "merge"); !d.Merged {
			t.Errorf("%s: the next click: %+v", c.name, d)
		}
	}
}

// P3-2: the other refusals at the click end the request.
func TestARefusalAboutTheRequestAtTheClickEndsIt(t *testing.T) {
	r := newMRig(t)
	a := r.ask()
	r.f.over["GET /repos/org/repo/pulls/7"] = mresp{body: r.f.pullJSON(mHead, map[string]any{"draft": true})}
	if d := r.decide(a.ID, "merge"); d.Merged || d.Word != WordMergeDraft {
		t.Fatalf("%+v", d)
	}
	if got := r.asks(t); got[0].State != "failed" || got[0].Word != WordMergeDraft {
		t.Errorf("%+v", got[0])
	}
}

// P3-A of review #2515 (task #2519): an answer that was lost (merge_unknown) and a refusal GitHub gives for a reason Cirak does not read (merge_refused) end the request too. The card
// must never offer the click again after a lost answer: a second click would send the merge again.
func TestALostAnswerOrAnUnreadRefusalAtTheClickEndsTheRequest(t *testing.T) {
	for _, c := range []struct {
		word string
		put  mresp
	}{
		{WordMergeUnknown, mresp{status: 502, raw: "bad gateway"}},
		{WordMergeRefused, mresp{status: 422, body: map[string]any{"message": "something new"}}},
	} {
		r := newMRig(t)
		a := r.ask()
		r.f.over["PUT /repos/org/repo/pulls/7/merge"] = c.put
		if d := r.decide(a.ID, "merge"); d.Merged || d.Word != c.word {
			t.Fatalf("%s: %+v", c.word, d)
		}
		if got := r.asks(t); got[0].State != "failed" || got[0].Word != c.word {
			t.Errorf("%s: the request still waits: %+v", c.word, got[0])
		}
		if d := r.decide(a.ID, "merge"); d.Word != WordMergeRequestDone || r.f.count("PUT ") != 1 {
			t.Errorf("%s: a second click: %+v, %d merge calls", c.word, d, r.f.count("PUT "))
		}
	}
}

// P3-1: a click carried out when the process stopped leaves "deciding": after decidingLimit it is "unknown" (look at the pull request on GitHub), and it never blocks the file.
func TestADecidingLeftByAStopBecomesUnknownAndNeverBlocksTheFile(t *testing.T) {
	r := newMRig(t)
	file := askFile{V: 1}
	for i := 0; i < maxAsks; i++ {
		at := r.now.Add(-decidingLimit - time.Minute)
		file.Entries = append(file.Entries, AskRecord{ID: fmt.Sprintf("%032x", i+1), WorkspaceID: "ws-x", Name: "x", Agent: "a1", Org: "org", Repo: "repo", PR: 100 + i, Head: mOther,
			At: at.Format(time.RFC3339), Expires: at.Add(askExpiry).Format(time.RFC3339), State: askDeciding, By: "operator", Decided: at.Format(time.RFC3339)})
	}
	young := file.Entries[maxAsks-1]
	young.Decided = r.now.Add(-time.Minute).Format(time.RFC3339)
	file.Entries[maxAsks-1] = young
	if err := saveAsks(r.dir, mProject, file); err != nil {
		t.Fatal(err)
	}
	got := r.asks(t)
	unknown, deciding := 0, 0
	for _, x := range got {
		switch {
		case x.State == askUnknown && x.Word == WordMergeUnknown:
			unknown++
		case x.State == askDeciding:
			deciding++
		}
	}
	if unknown != maxAsks-1 || deciding != 1 {
		t.Errorf("%d unknown, %d deciding", unknown, deciding)
	}
	if !strings.Contains(MergeSentence(WordMergeUnknown), "look at it on GitHub") {
		t.Error("the word does not send the person to GitHub")
	}
	if d := r.decide(fmt.Sprintf("%032x", 1), "merge"); d.Word != WordMergeUnknown || d.Merged {
		t.Errorf("a click on an unknown one: %+v", d)
	}
	if a := r.ask(); a.Word != "" || a.ID == "" { // the file is not refused: an unknown one makes room
		t.Errorf("a new request after the stopped clicks: %+v", a)
	}
	r.noPut(t)
}

// P3-1: a "deciding" of a file written before this change has no decided time: its request time counts.
func TestADecidingWithoutItsTimeCountsFromTheRequest(t *testing.T) {
	r := newMRig(t)
	at := r.now.Add(-askExpiry - decidingLimit)
	file := askFile{V: 1, Entries: []AskRecord{{ID: strings.Repeat("a", 32), WorkspaceID: "ws-x", Name: "x", Agent: "a1", Org: "org", Repo: "repo", PR: 9, Head: mOther,
		At: at.Format(time.RFC3339), Expires: at.Add(askExpiry).Format(time.RFC3339), State: askDeciding}}}
	if err := saveAsks(r.dir, mProject, file); err != nil {
		t.Fatal(err)
	}
	if got := r.asks(t); got[0].State != askUnknown {
		t.Errorf("%+v", got[0])
	}
	recent := r.now.Add(-time.Minute) // a click on a request of a minute ago may still be running
	file.Entries[0].At, file.Entries[0].Expires = recent.Format(time.RFC3339), recent.Add(askExpiry).Format(time.RFC3339)
	if err := saveAsks(r.dir, mProject, file); err != nil {
		t.Fatal(err)
	}
	if got := r.asks(t); got[0].State != askDeciding {
		t.Errorf("a recent deciding without its time: %+v", got[0])
	}
}

// P3-4: Ask reads the setting itself; with it off nothing is asked, counted or kept.
func TestAskReadsTheSettingItself(t *testing.T) {
	for name, set := range map[string]func(string, string) (string, string, error){
		"off":      func(string, string) (string, string, error) { return "", "", nil },
		"unread":   func(string, string) (string, string, error) { return "", "", fmt.Errorf("no") },
		"no store": nil,
	} {
		r := newMRig(t)
		var asked string
		if set != nil {
			s := set
			r.m.Setting = func(p, rem string) (string, string, error) { asked = p + " " + rem; return s(p, rem) }
		} else {
			r.m.Setting = nil
		}
		if a := r.ask(); a.Word != WordMergeProjectOff || a.ID != "" {
			t.Errorf("%s: %+v", name, a)
		}
		if set != nil && asked != mProject+" org/repo" {
			t.Errorf("%s: the setting was read for %q", name, asked)
		}
		if len(r.f.calls) != 0 || r.calls(t) != 0 || len(r.asks(t)) != 0 {
			t.Errorf("%s: something was done: %v, %d calls", name, r.f.calls, r.calls(t))
		}
	}
}

// P3-5b: the click refuses a request of another repository before any rule runs (the other rules would refuse it too; this pins the check itself).
func TestARequestOfAnotherRepositoryIsRefusedBeforeAnythingIsAsked(t *testing.T) {
	r := newMRig(t)
	a := r.ask()
	before, calls := len(r.f.calls), r.calls(t)
	d := r.m.Decide(context.Background(), mProject, a.ID, "merge", "operator", projects.Remote{Org: "org", Repo: "other"}, "squash")
	if d.Merged || d.Word != WordMergeNotOurs {
		t.Fatalf("%+v", d)
	}
	if len(r.f.calls) != before || r.calls(t) != calls {
		t.Errorf("the click went on to the rules: %v, %d calls", r.f.calls[before:], r.calls(t))
	}
}
