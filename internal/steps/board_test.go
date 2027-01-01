package steps

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)

func at(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

func TestTheBoardKeepsTheLast40StepsNewestFirstAndCountsEachKindOfTheRun(t *testing.T) {
	b := NewBoard()
	b.Begin("a", at(0))
	for i := 0; i < 55; i++ {
		k := Read
		if i%5 == 0 {
			k = Write
		}
		b.Add("a", "", k, fmt.Sprintf("f%02d.go", i), false, at(i+1))
	}
	s, ok := b.Snapshot("a")
	if !ok || len(s.Steps) != MaxSteps || MaxSteps != 40 {
		t.Fatalf("%v %d", ok, len(s.Steps))
	}
	if s.Steps[0].Name != "f54.go" || s.Steps[39].Name != "f15.go" {
		t.Errorf("order: %q ... %q", s.Steps[0].Name, s.Steps[39].Name)
	}
	if s.Counts[Write] != 11 || s.Counts[Read] != 44 { // the counters are of the run, not of the 40 kept
		t.Errorf("counts %v", s.Counts)
	}
	if !s.Running || s.Current == nil || s.Current.Name != "f54.go" || !s.Since.Equal(at(55)) {
		t.Errorf("now: %v %+v %v", s.Running, s.Current, s.Since)
	}
	b.Add("a", "", Read, "one-more.go", false, at(99)) // one more: still 40, whichever way the bound falls
	if s, _ := b.Snapshot("a"); len(s.Steps) != MaxSteps || s.Steps[0].Name != "one-more.go" {
		t.Errorf("%d steps, newest %q", len(s.Steps), s.Steps[0].Name)
	}
	b.Begin("a", at(100)) // a new run: its own counters
	if s, _ := b.Snapshot("a"); s.Counts[Read] != 0 || s.Counts[Write] != 0 || len(s.Steps) == 0 {
		t.Errorf("a new run: %v steps %d", s.Counts, len(s.Steps))
	}
}

func TestAToolResultThatFailedMarksItsOwnStepOnly(t *testing.T) {
	b := NewBoard()
	b.Begin("a", at(0))
	b.Add("a", "t1", Test, "", false, at(1))
	b.Add("a", "t2", Read, "x.go", false, at(2))
	b.Fail("a", "t1")
	b.Fail("a", "nope")
	s, _ := b.Snapshot("a")
	if s.Steps[1].Kind != Test || !s.Steps[1].Failed || s.Steps[0].Failed {
		t.Errorf("%+v", s.Steps)
	}
}

func TestAHelperThreadIsMarked(t *testing.T) {
	b := NewBoard()
	b.Begin("a", at(0))
	b.Add("a", "", Read, "x.go", true, at(1))
	b.Add("a", "", Think, "", false, at(2))
	s, _ := b.Snapshot("a")
	if s.Steps[0].Thread != "main" || s.Steps[1].Thread != "helper" {
		t.Errorf("%+v", s.Steps)
	}
}

func TestTheLastEndOfAnAgentThatFinished(t *testing.T) {
	b := NewBoard()
	b.Begin("a", at(0))
	b.Add("a", "", Think, "", false, at(1))
	b.Finish("a", EndOf("failed", "limit_time"), at(9))
	s, _ := b.Snapshot("a")
	if s.Running || s.Current != nil || s.End == nil || s.End.Kind != "limit" || s.End.Limit != "time" || !s.End.At.Equal(at(9)) {
		t.Errorf("%+v end %+v", s, s.End)
	}
	for _, c := range []struct{ state, stop, kind, limit string }{
		{"completed", "", "finished", ""}, {"interrupted", "", "interrupted", ""}, {"failed", "", "failed", ""}, {"failed", "limit_turns", "limit", "turns"},
		{"failed", "limit_budget", "limit", "budget"}, {"unknown", "limit_time", "limit", "time"}, {"unknown", "", "unknown", ""}, {"failed", "login_ended", "failed", ""}, {"weird", "", "unknown", ""},
	} {
		if e := EndOf(c.state, c.stop); e.Kind != c.kind || e.Limit != c.limit {
			t.Errorf("%s/%s: %+v", c.state, c.stop, e)
		}
	}
	b.Begin("a", at(20)) // a new run clears the last end
	if s, _ := b.Snapshot("a"); s.End != nil || !s.Running {
		t.Errorf("%+v", s)
	}
}

func TestTheModelIsTheOneTheRunNamedAndAbsentOtherwise(t *testing.T) {
	b := NewBoard()
	b.Begin("a", at(0))
	if s, _ := b.Snapshot("a"); s.Model != "" {
		t.Errorf("a guess: %q", s.Model)
	}
	b.SetModel("a", "claude-sonnet-4-5-20250929")
	if s, _ := b.Snapshot("a"); s.Model != "Sonnet 4.5" {
		t.Errorf("%q", s.Model)
	}
	b.SetModel("a", "bad model;")
	if s, _ := b.Snapshot("a"); s.Model != "" {
		t.Errorf("an unreadable id is not kept: %q", s.Model)
	}
}

func TestTheBoardIsBoundedAndSafeForManyWriters(t *testing.T) {
	b := NewBoard()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				k := fmt.Sprintf("k%d-%d", g, i)
				b.Begin(k, at(i))
				b.Add(k, "t", Read, "x", false, at(i))
				b.Fail(k, "t")
				b.Snapshot(k)
			}
		}(g)
	}
	wg.Wait()
	if n := b.Len(); n > MaxAgents {
		t.Errorf("%d agents kept, bound %d", n, MaxAgents)
	}
}

func TestASnapshotCannotChangeTheBoard(t *testing.T) {
	b := NewBoard()
	b.Begin("a", at(0))
	b.Add("a", "", Read, "x", false, at(1))
	s, _ := b.Snapshot("a")
	s.Steps[0].Name = "changed"
	s.Counts[Read] = 99
	if s2, _ := b.Snapshot("a"); s2.Steps[0].Name != "x" || s2.Counts[Read] != 1 {
		t.Errorf("%+v", s2)
	}
}

func TestASeededBoardIsNotReadAgainAndANewRunReplacesIt(t *testing.T) {
	b := NewBoard()
	if _, ok := b.Snapshot("a"); ok {
		t.Fatal("known before it was seen")
	}
	b.Seed("a", FromRecs([]Rec{
		{Kind: "turn_start", At: at(0)},
		{Kind: "assistant_block", At: at(1), BlockType: "text"},
		{Kind: "assistant_block", At: at(2), BlockType: "tool_use", Name: "Read", Input: `{"file_path":"/x/y/z.go"}`, ToolUseID: "u1"},
		{Kind: "tool_result", At: at(3), ToolUseID: "u1", Outcome: "error"},
		{Kind: "turn_end", At: at(4), State: "failed", StopReason: "limit_turns", Model: "claude-opus-4-1"},
	}))
	s, ok := b.Snapshot("a")
	if !ok || s.Running || len(s.Steps) != 3 || s.Steps[0].Name != "z.go" || !s.Steps[0].Failed || s.End == nil || s.End.Limit != "turns" || s.Model != "Opus 4.1" {
		t.Fatalf("%v %+v end %+v", ok, s, s.End)
	}
	b.Seed("a", Tail{}) // already known: not replaced
	if s2, _ := b.Snapshot("a"); len(s2.Steps) != 3 || s2.End == nil || s2.End.Limit != "turns" || s2.Model != "Opus 4.1" || s2.Counts[Read] != 1 {
		t.Errorf("a seed replaced what is known: %+v", s2)
	}
	b.Begin("a", at(10))
	if s3, _ := b.Snapshot("a"); !s3.Running || s3.End != nil || s3.Counts[Read] != 0 {
		t.Errorf("%+v", s3)
	}
}

func TestTheRecordsOfARunBecomeStepsAndNothingElseGoesOut(t *testing.T) {
	tl := FromRecs([]Rec{
		{Kind: "turn_start", At: at(0)}, // the person's message: a step of its own, never its text
		{Kind: "assistant_block", At: at(1), BlockType: "text"},
		{Kind: "assistant_block", At: at(2), BlockType: "tool_use", Name: "Bash", Input: `{"command":"go test ./... # TOKEN-SECRET-1"}`, ToolUseID: "u1"},
		{Kind: "assistant_block", At: at(3), BlockType: "tool_use", Name: "Task", ToolUseID: "u2", Thread: "main"},
		{Kind: "assistant_block", At: at(4), BlockType: "tool_use", Name: "Read", Input: `{"file_path":"/SECRET-DIR/h.go"}`, ToolUseID: "u3", Thread: "sub:u2"},
		{Kind: "tool_result", At: at(5), ToolUseID: "u1", Outcome: "error"},
		{Kind: "restart_gap", At: at(6)},
	})
	var got []string
	for _, s := range tl.Steps {
		got = append(got, fmt.Sprintf("%s/%s/%s/%v", s.Kind, s.Name, s.Thread, s.Failed))
	}
	want := "message//main/false think//main/false test//main/true helper//main/false read/h.go/helper/false"
	if strings.Join(got, " ") != want {
		t.Errorf("\n got %s\nwant %s", strings.Join(got, " "), want)
	}
	if tl.End == nil || tl.End.Kind != "restart" {
		t.Errorf("end %+v", tl.End)
	}
	if tl.Counts[Test] != 1 || tl.Counts[Message] != 1 {
		t.Errorf("counts %v", tl.Counts)
	}
	// only the LAST run counts: a second turn_start resets the counters
	tl = FromRecs([]Rec{{Kind: "turn_start", At: at(0)}, {Kind: "assistant_block", At: at(1), BlockType: "text"}, {Kind: "turn_end", At: at(2), State: "completed"}, {Kind: "turn_start", At: at(3)}})
	if tl.Counts[Think] != 0 || tl.End != nil {
		t.Errorf("%v %+v", tl.Counts, tl.End)
	}
}

func TestABoardThatNeverSawAnAgentReadsItsRecordOnceAndThenKnowsIt(t *testing.T) {
	const uuid = "11111111-2222-4333-8444-555555555555"
	b := NewBoard()
	if _, ok := b.AgentLive(context.Background(), "ws1", "hopper", uuid); ok {
		t.Fatal("known without a reader")
	}
	reads := 0
	b.SetTailer(func(u string, n int64) (Tail, error) {
		reads++
		if u != uuid || n != TailBytes {
			t.Errorf("read %s %d", u, n)
		}
		return FromRecs([]Rec{{Kind: "turn_start", At: at(0)}, {Kind: "turn_end", At: at(1), State: "completed", Model: "claude-opus-4-1"}}), nil
	})
	for i := 0; i < 3; i++ {
		s, ok := b.AgentLive(context.Background(), "ws1", "hopper", uuid)
		if !ok || s.Running || s.End == nil || s.End.Kind != "finished" || s.Model != "Opus 4.1" {
			t.Fatalf("%v %+v", ok, s)
		}
	}
	if reads != 1 {
		t.Errorf("the record was read %d times", reads)
	}
	// a session that is not a uuid is never read; a record that cannot be read is not read again
	if _, ok := b.AgentLive(context.Background(), "ws1", "popper", "../../etc/passwd"); ok || reads != 1 {
		t.Errorf("a bad session was read: %d", reads)
	}
	fails := 0
	b.SetTailer(func(string, int64) (Tail, error) { fails++; return Tail{}, errors.New("unreadable") })
	b.AgentLive(context.Background(), "ws1", "kindi", uuid)
	b.AgentLive(context.Background(), "ws1", "kindi", uuid)
	if fails != 1 {
		t.Errorf("an unreadable record was read %d times", fails)
	}
	if _, ok := b.AgentLive(context.Background(), "", "x", uuid); ok {
		t.Error("no workspace, no agent")
	}
}

// FIX-3035 P3-5 (A's review #3037): two polls that arrive together for an agent the Board has not seen read its record once; the second waits for the first and gets the same answer.
func TestTwoPollsAtOnceReadTheRecordOnce(t *testing.T) {
	const uuid = "11111111-2222-4333-8444-555555555555"
	b := NewBoard()
	var mu sync.Mutex
	reads := 0
	entered, release := make(chan struct{}), make(chan struct{})
	b.SetTailer(func(string, int64) (Tail, error) {
		mu.Lock()
		reads++
		first := reads == 1
		mu.Unlock()
		if first {
			close(entered)
			<-release
		}
		return FromRecs([]Rec{{Kind: "turn_start", At: at(0)}, {Kind: "turn_end", At: at(1), State: "completed"}}), nil
	})
	var wg sync.WaitGroup
	got := make([]bool, 2)
	wg.Add(1)
	go func() { defer wg.Done(); _, got[0] = b.AgentLive(context.Background(), "ws1", "hopper", uuid) }()
	<-entered // the first read is under way and holds
	wg.Add(1)
	go func() { defer wg.Done(); _, got[1] = b.AgentLive(context.Background(), "ws1", "hopper", uuid) }()
	time.Sleep(50 * time.Millisecond) // the second poll has had its time to start a read of its own, if it would
	close(release)
	wg.Wait()
	if reads != 1 || !got[0] || !got[1] {
		t.Errorf("reads %d, answers %v", reads, got)
	}
	// a poll that gives up while it waits gets nothing and starts no read
	c := NewBoard()
	started, hold := make(chan struct{}), make(chan struct{})
	n := 0
	c.SetTailer(func(string, int64) (Tail, error) {
		n++
		if n == 1 {
			close(started)
			<-hold
		}
		return Tail{}, nil
	})
	wg.Add(1)
	go func() { defer wg.Done(); c.AgentLive(context.Background(), "ws1", "kindi", uuid) }()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := c.AgentLive(ctx, "ws1", "kindi", uuid); ok || n != 1 {
		t.Errorf("a cancelled waiter: %v, %d reads", ok, n)
	}
	close(hold)
	wg.Wait()
}

// LIVE-3 (#3003 item 2): after a failed test the tests station keeps a red ring until tests pass: the newest test step decides, however many other steps came after it, and a new run does not
// forget it (the tests have not passed).
func TestTheNewestTestDecidesWhetherTestsStayFailed(t *testing.T) {
	b := NewBoard()
	b.Begin("a", at(0))
	b.Add("a", "t1", Test, "", false, at(1))
	if s, _ := b.Snapshot("a"); s.TestsFailed {
		t.Fatal("a test that has not failed is not red")
	}
	b.Fail("a", "t1")
	for i := 0; i < MaxSteps+5; i++ { // the failed test leaves the kept steps, the red stays
		b.Add("a", "", Read, "x.go", false, at(2+i))
	}
	if s, _ := b.Snapshot("a"); !s.TestsFailed {
		t.Fatal("tests failed and did not pass since: red")
	}
	b.Finish("a", End{Kind: "finished"}, at(60))
	b.Begin("a", at(70))
	if s, _ := b.Snapshot("a"); !s.TestsFailed {
		t.Fatal("a new run has not passed the tests yet")
	}
	b.Add("a", "t2", Test, "", false, at(71))
	if s, _ := b.Snapshot("a"); !s.TestsFailed {
		t.Fatal("LIVE-NITS (#3100 item 6): a test that runs has not passed yet: the red stays until it ends well")
	}
	b.Add("a", "t3", Test, "", false, at(72))
	b.Pass("a", "t2") // an older test that ended well is not the newest one
	if s, _ := b.Snapshot("a"); !s.TestsFailed {
		t.Fatal("only the newest test's good end takes the red away")
	}
	b.Pass("a", "t3")
	if s, _ := b.Snapshot("a"); s.TestsFailed {
		t.Fatal("the newest test ended well: not red")
	}
	b.Fail("a", "x") // another tool's failure is not the tests'
	b.Add("a", "c1", Command, "", false, at(73))
	b.Fail("a", "c1")
	if s, _ := b.Snapshot("a"); s.TestsFailed {
		t.Fatal("a failed command is not a failed test")
	}
	b.Add("a", "t4", Test, "", false, at(74))
	b.Fail("a", "t4")
	b.Add("a", "c2", Command, "", false, at(75))
	b.Pass("a", "c2")
	if s, _ := b.Snapshot("a"); !s.TestsFailed {
		t.Fatal("the newest test failed: red, and a command that ended well does not take it away")
	}
	b.Seed("fresh", Tail{Steps: []tailStep{{Step: Step{Kind: Test, At: at(1), Failed: true}}, {Step: Step{Kind: Read, At: at(2)}}}})
	if s, _ := b.Snapshot("fresh"); !s.TestsFailed {
		t.Fatal("a record whose newest test failed seeds red")
	}
	b.Seed("passed", Tail{Steps: []tailStep{{Step: Step{Kind: Test, At: at(1), Failed: true}}, {Step: Step{Kind: Test, At: at(2)}, passed: true}}})
	if s, _ := b.Snapshot("passed"); s.TestsFailed {
		t.Fatal("a record whose newest test ended well seeds no red")
	}
	b.Seed("open", Tail{Steps: []tailStep{{Step: Step{Kind: Test, At: at(1), Failed: true}}, {Step: Step{Kind: Test, At: at(2)}}}})
	if s, _ := b.Snapshot("open"); !s.TestsFailed {
		t.Fatal("a record whose newest test has no result yet keeps the red")
	}
	b.Seed("cmd", Tail{Steps: []tailStep{{Step: Step{Kind: Test, At: at(1)}, passed: true}, {Step: Step{Kind: Command, At: at(2), Failed: true}}}})
	if s, _ := b.Snapshot("cmd"); s.TestsFailed {
		t.Fatal("a failed command in a record is no failed test")
	}
}

// LIVE-NITS (#3100 item 6), D252 (#3111): a tool result that says error marks its tool use as failed; one that says no error, or says nothing, as ended well (is_error is optional, and a
// result without it is no error); a tool use with no result at all is neither.
func TestTheRecordSaysWhichToolUseEndedWell(t *testing.T) {
	tl := FromRecs([]Rec{{Kind: "turn_start", At: at(0)},
		{Kind: "assistant_block", BlockType: "tool_use", Name: "Bash", Input: `{"command":"go test ./..."}`, ToolUseID: "a", At: at(1)},
		{Kind: "tool_result", ToolUseID: "a", Outcome: "error", At: at(2)},
		{Kind: "assistant_block", BlockType: "tool_use", Name: "Bash", Input: `{"command":"go test ./..."}`, ToolUseID: "b", At: at(3)},
		{Kind: "tool_result", ToolUseID: "b", Outcome: "no_error", At: at(4)},
		{Kind: "assistant_block", BlockType: "tool_use", Name: "Bash", Input: `{"command":"go test ./..."}`, ToolUseID: "c", At: at(5)},
		{Kind: "tool_result", ToolUseID: "c", At: at(6)},
		{Kind: "assistant_block", BlockType: "tool_use", Name: "Bash", Input: `{"command":"go test ./..."}`, ToolUseID: "d", At: at(7)}})
	var got []string
	for _, s := range tl.Steps[1:] {
		got = append(got, fmt.Sprintf("%s/%v/%v", s.Kind, s.Failed, s.passed))
	}
	if strings.Join(got, " ") != "test/true/false test/false/true test/false/true test/false/false" {
		t.Errorf("%v", got)
	}
	// and so a Bridge restart seeds what the live Board said: true sets the red, false and absent take it away, no result keeps it
	red := func(outcomes ...string) bool {
		recs := []Rec{{Kind: "turn_start", At: at(0)}}
		for i, o := range outcomes {
			id := fmt.Sprint("t", i)
			recs = append(recs, Rec{Kind: "assistant_block", BlockType: "tool_use", Name: "Bash", Input: `{"command":"go test ./..."}`, ToolUseID: id, At: at(2 * i)})
			if o != "none" {
				recs = append(recs, Rec{Kind: "tool_result", ToolUseID: id, Outcome: o, At: at(2*i + 1)})
			}
		}
		b := NewBoard()
		b.Seed("k", FromRecs(recs))
		s, _ := b.Snapshot("k")
		return s.TestsFailed
	}
	for _, c := range []struct {
		outcomes []string
		want     bool
	}{{[]string{"error"}, true}, {[]string{"error", "no_error"}, false}, {[]string{"error", ""}, false}, {[]string{"error", "none"}, true}, {[]string{"", "error"}, true}} {
		if got := red(c.outcomes...); got != c.want {
			t.Errorf("seeded from %q: red %v, want %v", c.outcomes, got, c.want)
		}
	}
}
