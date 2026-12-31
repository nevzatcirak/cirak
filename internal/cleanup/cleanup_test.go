package cleanup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type rig struct {
	t      *testing.T
	s      *Service
	now    time.Time
	facts  Facts
	ferr   error
	execs  []string
	word   string
	xerr   error
	events []Event
	mu     sync.Mutex
	hold   chan struct{} // when set, an Exec waits here (a removal that takes time)
	inExec chan struct{}
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, now: time.Date(2026, 12, 31, 8, 0, 0, 0, time.UTC), facts: Facts{Exists: true, Goes: []string{"the agent's copy"}, Stays: []string{"the branch at GitHub"}, Print: "p1"}}
	r.s = &Service{Dir: t.TempDir(),
		Facts: func(context.Context, string, string) (Facts, error) { return r.facts, r.ferr },
		Exec: func(_ context.Context, kind, target, operator string) (string, error) {
			r.mu.Lock()
			r.execs = append(r.execs, kind+" "+target+" by "+operator)
			hold, in := r.hold, r.inExec
			r.mu.Unlock()
			if hold != nil {
				in <- struct{}{}
				<-hold
			}
			return r.word, r.xerr
		},
		Audit: func(e Event) { r.mu.Lock(); r.events = append(r.events, e); r.mu.Unlock() },
		Now:   func() time.Time { return r.now },
	}
	return r
}

func (r *rig) ask(caller, kind, target, key string) (Result, *Error) {
	return r.s.Request(context.Background(), caller, kind, target, "the job is over", key)
}

func (r *rig) must(res Result, err *Error) Result {
	r.t.Helper()
	if err != nil {
		r.t.Fatalf("refused: %v", err)
	}
	return res
}

func TestARequestIsMadeAndNothingElseIsDone(t *testing.T) {
	r := newRig(t)
	res := r.must(r.ask("chat:1", KindAgent, "ws1/hopper", "key-00000001"))
	if res.Replay || res.Record.State != StatePending || res.Record.Print != "p1" || res.Record.Kind != KindAgent || res.Record.Target != "ws1/hopper" || res.Record.Caller != "chat:1" {
		t.Fatalf("%+v", res)
	}
	if !idShape.MatchString(res.Record.ID) || res.Record.Expires != "2027-01-01T08:00:00Z" {
		t.Errorf("the id %q or the end %q", res.Record.ID, res.Record.Expires)
	}
	if len(r.execs) != 0 {
		t.Errorf("asking removed something: %v", r.execs)
	}
	if len(r.events) != 1 || r.events[0].Event != "cleanup_requested" || r.events[0].Target != "ws1/hopper" {
		t.Errorf("history: %+v", r.events)
	}
	for _, e := range r.events {
		if strings.Contains(e.Word+e.By+e.Caller+e.Target+e.ID, "job is over") {
			t.Error("the reason's text is in History")
		}
	}
	if fi, err := os.Stat(filepath.Join(r.s.Dir, FileName)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the file: %v %v", fi, err)
	}
}

func TestARequestWithAShapeThatIsNotOursIsRefused(t *testing.T) {
	r := newRig(t)
	for name, c := range map[string][4]string{
		"kind":                 {"chat:1", "everything", "ws1", "key-00000001"},
		"an agent with no /":   {"chat:1", KindAgent, "ws1", "key-00000001"},
		"a workspace with a /": {"chat:1", KindWorkspace, "ws1/hopper", "key-00000001"},
		"a path":               {"chat:1", KindProject, "../x", "key-00000001"},
		"a target with a line": {"chat:1", KindProject, "a\nb", "key-00000001"},
		"empty target":         {"chat:1", KindProject, "", "key-00000001"},
		"a short key":          {"chat:1", KindProject, "shyntr", "k"},
		"a key with a space":   {"chat:1", KindProject, "shyntr", "key 0000001"},
		"a caller with a path": {"../chat", KindProject, "shyntr", "key-00000001"},
	} {
		if _, err := r.ask(c[0], c[1], c[2], c[3]); err == nil || err.Code != CodeInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(r.s.Dir, FileName)); err == nil {
		t.Error("a refused request wrote the file")
	}
}

func TestTheReasonIsKeptAsPlainTextAndCut(t *testing.T) {
	cases := map[string]string{
		"two\nlines\tand\rmore": "two lines and more",
		"a\x00b\x1bc‮d":         "abcd",
		"bad \xff\xfe utf8":     "bad  utf8",
		"  padded  ":            "padded",
		"<b>x</b>":              "<b>x</b>", // kept as text: the page escapes it
	}
	for in, want := range cases {
		if got := CleanReason(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	long := CleanReason(strings.Repeat("é", 300))
	if len(long) > MaxReason || len(long)%2 != 0 || strings.ContainsRune(long, '�') {
		t.Errorf("a cut inside a character: %d bytes", len(long))
	}
}

func TestTheSameRequestTwiceIsOneAndAnotherUnderTheSameKeyIsAConflict(t *testing.T) {
	r := newRig(t)
	a := r.must(r.ask("chat:1", KindWorkspace, "ws1", "key-00000001"))
	b := r.must(r.ask("chat:1", KindWorkspace, "ws1", "key-00000001"))
	if !b.Replay || b.Record.ID != a.Record.ID {
		t.Errorf("the same key: %+v", b)
	}
	c := r.must(r.ask("chat:2", KindWorkspace, "ws1", "key-00000002")) // a thing that already waits is one request, whoever asks
	if !c.Replay || c.Record.ID != a.Record.ID {
		t.Errorf("a second asker for the same thing: %+v", c)
	}
	if _, err := r.ask("chat:1", KindWorkspace, "ws2", "key-00000001"); err == nil || err.Code != CodeIdem {
		t.Errorf("the same key for another thing: %v", err)
	}
	if _, err := r.s.Request(context.Background(), "chat:1", KindWorkspace, "ws1", "another reason", "key-00000001"); err == nil || err.Code != CodeIdem {
		t.Errorf("the same key with another reason: %v", err)
	}
	if got, _ := r.s.List(); len(got) != 1 {
		t.Errorf("%d requests, want 1", len(got))
	}
	if len(r.events) != 1 {
		t.Errorf("a replay is no new line in History: %d", len(r.events))
	}
}

func TestACallerIsBoundedPerHourAndThePendingOnesInAll(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 6; i++ {
		r.must(r.ask("chat:1", KindProject, "p"+string(rune('a'+i)), "key-0000000"+string(rune('a'+i))))
	}
	if _, err := r.ask("chat:1", KindProject, "pz", "key-0000000z"); err == nil || err.Code != CodeLimit || err.Reason != ReasonRate {
		t.Errorf("the seventh in an hour: %v", err)
	}
	r.must(r.ask("chat:2", KindProject, "pz", "key-0000000z")) // another caller has its own count
	r.now = r.now.Add(61 * time.Minute)
	r.must(r.ask("chat:1", KindProject, "py", "key-0000000y")) // an hour later the count starts over

	r2 := newRig(t)
	for i := 0; i < 10; i++ {
		r2.must(r2.ask("chat:"+string(rune('a'+i)), KindProject, "p"+string(rune('a'+i)), "key-0000000"+string(rune('a'+i))))
	}
	if _, err := r2.ask("chat:z", KindProject, "pz", "key-0000000z"); err == nil || err.Code != CodeLimit || err.Reason != ReasonPending {
		t.Errorf("the eleventh waiting: %v", err)
	}
}

func TestAThingThatIsNotThereOrCannotBeReadIsNoRequest(t *testing.T) {
	r := newRig(t)
	r.facts.Exists = false
	if _, err := r.ask("chat:1", KindProject, "gone", "key-00000001"); err == nil || err.Code != CodeNotFound {
		t.Errorf("a thing that is not there: %v", err)
	}
	r.facts.Exists, r.ferr = true, errors.New("boom")
	if _, err := r.ask("chat:1", KindProject, "gone", "key-00000001"); err == nil || err.Code != CodeInternal || err.Reason != ReasonFacts {
		t.Errorf("facts that cannot be read: %v", err)
	}
	if got, _ := r.s.List(); len(got) != 0 {
		t.Errorf("%d requests", len(got))
	}
}

func TestARequestEndsByItselfAtItsTimeAndSaysSo(t *testing.T) {
	r := newRig(t)
	a := r.must(r.ask("chat:1", KindProject, "shyntr", "key-00000001"))
	r.now = r.now.Add(23*time.Hour + 59*time.Minute)
	if v := r.must(r.s.View(context.Background(), a.Record.ID)); v.Record.State != StatePending {
		t.Errorf("one minute before: %s", v.Record.State)
	}
	r.now = r.now.Add(time.Minute)
	v := r.must(r.s.View(context.Background(), a.Record.ID))
	if v.Record.State != StateExpired {
		t.Fatalf("at its time: %s", v.Record.State)
	}
	if _, err := r.s.Decide(context.Background(), a.Record.Kind, a.Record.ID, true, "owner"); err == nil || err.Reason != ReasonNotPending || len(r.execs) != 0 {
		t.Errorf("a yes after the end: %v %v", err, r.execs)
	}
	var ended int
	for _, e := range r.events {
		if e.Event == "cleanup_ended" && e.State == StateExpired {
			ended++
		}
	}
	if ended != 1 {
		t.Errorf("the end stands in History %d times", ended)
	}
}

func TestARequestFallsWhenTheThingChangedOrIsGone(t *testing.T) {
	for name, change := range map[string]func(r *rig){
		"a new run or commit": func(r *rig) { r.facts.Print = "p2" },
		"gone":                func(r *rig) { r.facts.Exists = false },
	} {
		r := newRig(t)
		a := r.must(r.ask("chat:1", KindAgent, "ws1/hopper", "key-00000001"))
		change(r)
		v := r.must(r.s.View(context.Background(), a.Record.ID))
		if v.Record.State != StateChanged {
			t.Errorf("%s: seen as %s", name, v.Record.State)
		}
		if _, err := r.s.Decide(context.Background(), a.Record.Kind, a.Record.ID, true, "owner"); err == nil || err.Reason != ReasonNotPending || len(r.execs) != 0 {
			t.Errorf("%s: a yes after the fall removed: %v %v", name, err, r.execs)
		}
	}
	// the thing changes between the page and the click: the yes finds it so, and removes nothing
	r := newRig(t)
	a := r.must(r.ask("chat:1", KindAgent, "ws1/hopper", "key-00000001"))
	r.facts.Print = "p2"
	res, err := r.s.Decide(context.Background(), a.Record.Kind, a.Record.ID, true, "owner")
	if err != nil || res.Record.State != StateChanged || len(r.execs) != 0 {
		t.Errorf("the click on a changed thing: %v %+v %v", err, res.Record, r.execs)
	}
}

func TestTheYesRunsTheRemovalOnceWithItsKindAndTargetAndEndsDone(t *testing.T) {
	r := newRig(t)
	a := r.must(r.ask("chat:1", KindWorkspace, "ws1", "key-00000001"))
	res := r.must(r.s.Decide(context.Background(), a.Record.Kind, a.Record.ID, true, "owner"))
	if res.Record.State != StateDone || res.Record.By != "owner" || res.Record.Decided == "" || len(r.execs) != 1 || r.execs[0] != "workspace ws1 by owner" {
		t.Fatalf("%+v %v", res.Record, r.execs)
	}
	if _, err := r.s.Decide(context.Background(), a.Record.Kind, a.Record.ID, true, "owner"); err == nil || err.Code != CodeConflict || len(r.execs) != 1 {
		t.Errorf("a second yes: %v %v", err, r.execs)
	}
	if _, err := r.s.Decide(context.Background(), a.Record.Kind, a.Record.ID, false, "owner"); err == nil || err.Code != CodeConflict {
		t.Errorf("a no after a yes: %v", err)
	}
}

func TestTheRemovalsOwnRefusalEndsTheRequestFailedWithItsWord(t *testing.T) {
	r := newRig(t)
	r.word = "workspaces_exist"
	a := r.must(r.ask("chat:1", KindProject, "shyntr", "key-00000001"))
	res := r.must(r.s.Decide(context.Background(), a.Record.Kind, a.Record.ID, true, "owner"))
	if res.Record.State != StateFailed || res.Record.Word != "workspaces_exist" {
		t.Errorf("%+v", res.Record)
	}
	r2 := newRig(t)
	r2.xerr = errors.New("a text with a path /home/x and a key")
	b := r2.must(r2.ask("chat:1", KindProject, "shyntr", "key-00000001"))
	res = r2.must(r2.s.Decide(context.Background(), b.Record.Kind, b.Record.ID, true, "owner"))
	if res.Record.State != StateFailed || res.Record.Word != "cleanup_failed" {
		t.Errorf("an error text is never kept: %+v", res.Record)
	}
	r3 := newRig(t)
	r3.word = "a bad word with spaces"
	c := r3.must(r3.ask("chat:1", KindProject, "shyntr", "key-00000001"))
	if res = r3.must(r3.s.Decide(context.Background(), c.Record.Kind, c.Record.ID, true, "owner")); res.Record.Word != "cleanup_failed" {
		t.Errorf("a word that is not closed: %q", res.Record.Word)
	}
}

func TestANoEndsItWithoutRemovingAndTwoYesesRemoveOnce(t *testing.T) {
	r := newRig(t)
	a := r.must(r.ask("chat:1", KindProject, "shyntr", "key-00000001"))
	res := r.must(r.s.Decide(context.Background(), a.Record.Kind, a.Record.ID, false, "owner"))
	if res.Record.State != StateDeclined || len(r.execs) != 0 {
		t.Errorf("%+v %v", res.Record, r.execs)
	}
	b := r.must(r.ask("chat:1", KindProject, "other", "key-00000002"))
	r.hold, r.inExec = make(chan struct{}), make(chan struct{}, 16) // the removal takes time: the other clicks come while it runs
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = r.s.Decide(context.Background(), b.Record.Kind, b.Record.ID, true, "owner")
		}()
	}
	<-r.inExec
	time.Sleep(100 * time.Millisecond)
	close(r.hold)
	wg.Wait()
	if len(r.execs) != 1 {
		t.Errorf("eight clicks removed %d times", len(r.execs))
	}
}

func TestADecidingLeftByAStopIsUnknownAfterTenMinutes(t *testing.T) {
	r := newRig(t)
	a := r.must(r.ask("chat:1", KindProject, "shyntr", "key-00000001"))
	f, _ := load(r.s.Dir)
	f.Entries[0].State, f.Entries[0].Decided = StateDeciding, r.now.Format(time.RFC3339)
	if err := save(r.s.Dir, f); err != nil {
		t.Fatal(err)
	}
	if v := r.must(r.s.View(context.Background(), a.Record.ID)); v.Record.State != StateDeciding {
		t.Errorf("at once: %s", v.Record.State)
	}
	r.now = r.now.Add(11 * time.Minute)
	if v := r.must(r.s.View(context.Background(), a.Record.ID)); v.Record.State != StateUnknown {
		t.Errorf("later: %s", v.Record.State)
	}
}

func TestAFileThatIsNotWhatTheBridgeWritesIsNeverRepairedAndRefusesEverything(t *testing.T) {
	good := `{"v":1,"entries":[{"id":"0123456789abcdef0123456789abcdef","kind":"project","target":"shyntr","caller":"chat:1","key":"key-00000001","print":"p","at":"2026-12-31T08:00:00Z","expires":"2027-01-01T08:00:00Z","state":"pending"}]}`
	for name, body := range map[string]string{
		"an unknown field":   strings.Replace(good, `"state":"pending"`, `"state":"pending","extra":1`, 1),
		"a state of no word": strings.Replace(good, `"pending"`, `"maybe"`, 1),
		"a bad id":           strings.Replace(good, `0123456789abcdef0123456789abcdef`, `../etc`, 1),
		"a bad kind":         strings.Replace(good, `"project"`, `"disk"`, 1),
		"a target with a /":  strings.Replace(good, `"shyntr"`, `"a/b"`, 1),
		"a bad time":         strings.Replace(good, `2027-01-01T08:00:00Z`, `tomorrow`, 1),
		"a second value":     good + `{}`,
		"version 2":          strings.Replace(good, `"v":1`, `"v":2`, 1),
		"not json":           `nope`,
	} {
		r := newRig(t)
		if err := os.WriteFile(filepath.Join(r.s.Dir, FileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := r.ask("chat:1", KindProject, "other", "key-00000009"); err == nil || err.Reason != ReasonDamaged {
			t.Errorf("%s: %v", name, err)
		}
		if got, _ := os.ReadFile(filepath.Join(r.s.Dir, FileName)); string(got) != body {
			t.Errorf("%s: the file was changed", name)
		}
	}
	r := newRig(t) // the good one is read
	os.WriteFile(filepath.Join(r.s.Dir, FileName), []byte(good), 0o600)
	if got, err := r.s.List(); err != nil || len(got) != 1 {
		t.Errorf("a good file: %v %v", got, err)
	}
	// a file others can read, and a link, are not ours
	r = newRig(t)
	os.WriteFile(filepath.Join(r.s.Dir, FileName), []byte(good), 0o644)
	if _, err := r.s.List(); err == nil {
		t.Error("a 0644 file is read")
	}
	r = newRig(t)
	os.WriteFile(filepath.Join(r.s.Dir, "elsewhere"), []byte(good), 0o600)
	os.Symlink("elsewhere", filepath.Join(r.s.Dir, FileName))
	if _, err := r.s.List(); err == nil {
		t.Error("a link is followed")
	}
}

func TestOnlyTheNewestFortyAreKept(t *testing.T) {
	r := newRig(t)
	r.s.MaxPerHour, r.s.MaxPending = 1000, 1000
	for i := 0; i < 45; i++ {
		id := "w" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		a := r.must(r.ask("chat:1", KindWorkspace, id, "key-"+id+"00000"))
		r.must(r.s.Decide(context.Background(), a.Record.Kind, a.Record.ID, false, "owner"))
	}
	got, _ := r.s.List()
	if len(got) != 40 {
		t.Errorf("%d kept", len(got))
	}
}

func TestTheYesNamesTheKindOfTheRequestOrDoesNothing(t *testing.T) {
	r := newRig(t)
	a := r.must(r.ask("chat:1", KindWorkspace, "ws1", "key-00000001"))
	if _, err := r.s.Decide(context.Background(), KindProject, a.Record.ID, true, "owner"); err == nil || err.Reason != ReasonKind || len(r.execs) != 0 {
		t.Errorf("a yes by the project's row on a workspace: %v %v", err, r.execs)
	}
	if v := r.must(r.s.View(context.Background(), a.Record.ID)); v.Record.State != StatePending {
		t.Errorf("the request moved: %s", v.Record.State)
	}
}

// A's P3-3 of #2964: a request that still waits is never pushed out by ended ones; the oldest ENDED entries go first.
func TestAPendingRequestIsNotEvictedByEndedOnes(t *testing.T) {
	r := newRig(t)
	r.s.MaxPerHour, r.s.MaxPending = 1000, 1000
	first := r.must(r.ask("chat:1", KindWorkspace, "wfirst", "key-first-0000000"))
	for i := 0; i < 44; i++ {
		id := "w" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		a := r.must(r.ask("chat:1", KindWorkspace, id, "key-"+id+"00000"))
		r.must(r.s.Decide(context.Background(), a.Record.Kind, a.Record.ID, false, "owner"))
	}
	got, _ := r.s.List()
	if len(got) != 40 {
		t.Errorf("%d kept", len(got))
	}
	found := false
	for _, e := range got {
		if e.ID == first.Record.ID && e.State == StatePending {
			found = true
		}
	}
	if !found {
		t.Error("the request that still waits was pushed out by ended ones")
	}
}

// A's P3-6: a read of the facts that fails is told, not shown as three empty lists.
func TestAViewWhoseFactsCannotBeReadSaysSoAndNotNothingStandsAgainstIt(t *testing.T) {
	r := newRig(t)
	a := r.must(r.ask("chat:1", KindWorkspace, "wone", "key-one-000000000"))
	r.ferr = errors.New("daemon down")
	v := r.must(r.s.View(context.Background(), a.Record.ID))
	if !v.FactsUnavailable {
		t.Error("View: the facts could not be read and it does not say so")
	}
	rep := r.must(r.ask("chat:1", KindWorkspace, "wone", "key-one-000000000"))
	if !rep.Replay || !rep.FactsUnavailable {
		t.Errorf("replay: %+v", rep)
	}
	r.ferr = nil
	if v := r.must(r.s.View(context.Background(), a.Record.ID)); v.FactsUnavailable {
		t.Error("the facts were read and it says they were not")
	}
}

// A removal that is being carried out (deciding) is kept too, whatever ended after it.
func TestADecidingRequestIsNotEvictedByEndedOnes(t *testing.T) {
	dir := t.TempDir()
	f := file{}
	f.Entries = append(f.Entries, Record{ID: strings.Repeat("d", 32), State: StateDeciding})
	for i := 0; i < 45; i++ {
		f.Entries = append(f.Entries, Record{ID: fmt.Sprintf("%032x", i+1), State: StateDeclined})
	}
	if err := save(dir, f); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	var got file
	if err := json.Unmarshal(b, &got); err != nil || len(got.Entries) != 40 || got.Entries[0].State != StateDeciding {
		t.Errorf("%v: %d kept", err, len(got.Entries))
	}
}
