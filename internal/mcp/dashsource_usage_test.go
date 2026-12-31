package mcp

import (
	"encoding/json"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// ADR-023 A2 S5: the OpenCode usage the timeline read leaves behind, summed over the assistant messages of the newest window.

func ocMsgs(t *testing.T, bodies ...string) []opencode.Message {
	t.Helper()
	var out []opencode.Message
	for _, b := range bodies {
		var m opencode.Message
		if err := json.Unmarshal([]byte(b), &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func TestOpenCodeUsageIsSummedOverAssistantMessages(t *testing.T) {
	d := &dashSource{}
	msgs := ocMsgs(t,
		`{"info":{"role":"user","id":"u1"},"parts":[]}`,
		`{"info":{"role":"assistant","id":"a1","cost":0.25,"tokens":{"input":100,"output":10,"cache":{"read":5,"write":0}}},"parts":[]}`,
		`{"info":{"role":"assistant","id":"a2","cost":0.5,"tokens":{"input":50,"output":1}},"parts":[]}`,
		`{"info":{"role":"assistant","id":"a3"},"parts":[]}`)
	d.noteOpenCodeUsage("ses_1", msgs, true)
	u := d.openCodeUsageOf("ses_1")
	if u == nil || u.Input == nil || *u.Input != 150 || u.Output == nil || *u.Output != 11 || u.CacheRead == nil || *u.CacheRead != 5 {
		t.Fatalf("usage = %+v", u)
	}
	if u.Cost == nil || *u.Cost != 0.75 {
		t.Errorf("cost = %v, want 0.75", u.Cost)
	}
	if u.Reasoning != nil {
		t.Errorf("a part no message declared must stay undeclared, got %v", *u.Reasoning)
	}
	if u.CostUnit != "" {
		t.Errorf("OpenCode does not state the cost unit, got %q", u.CostUnit)
	}
	if u.Partial {
		t.Errorf("a window that reached the oldest message is the whole session")
	}
}

func TestOpenCodeUsageOfAnOlderWindowIsMarkedPartial(t *testing.T) {
	d := &dashSource{}
	d.noteOpenCodeUsage("ses_1", ocMsgs(t, `{"info":{"role":"assistant","id":"a1","tokens":{"input":9}},"parts":[]}`), false)
	if u := d.openCodeUsageOf("ses_1"); u == nil || !u.Partial {
		t.Errorf("a window with an older page must be marked partial: %+v", u)
	}
}

func TestOpenCodeUsageUndeclaredIsAbsentAndStaleIsDropped(t *testing.T) {
	d := &dashSource{}
	if d.openCodeUsageOf("ses_none") != nil {
		t.Errorf("no timeline read yet: nil, never a zero usage")
	}
	d.noteOpenCodeUsage("ses_1", ocMsgs(t, `{"info":{"role":"assistant","id":"a1","cost":1},"parts":[]}`), true)
	d.noteOpenCodeUsage("ses_1", ocMsgs(t, `{"info":{"role":"assistant","id":"a1"},"parts":[]}`), true)
	if d.openCodeUsageOf("ses_1") != nil {
		t.Errorf("a later window that declares nothing must not keep the old figure")
	}
}

func TestOpenCodeUsageCacheIsBounded(t *testing.T) {
	d := &dashSource{}
	m := ocMsgs(t, `{"info":{"role":"assistant","id":"a1","cost":1},"parts":[]}`)
	for i := 0; i < openCodeUsageMax+50; i++ {
		d.noteOpenCodeUsage("ses_"+string(rune('a'+i%26))+string(rune('a'+i/26%26))+string(rune('a'+i/676)), m, true)
	}
	if len(d.ocUsage) > openCodeUsageMax {
		t.Errorf("the usage cache holds %d entries, cap %d", len(d.ocUsage), openCodeUsageMax)
	}
}

// ---- Claude Code: the reported cost of the turns (the history record has no token counts) ----

// RUN-COST (task #2784, D229): a turn's total is the SESSION's spend (a resumed session reports its whole spend), so the session's cost is the last total, never the sum, and a run's own
// cost is a difference of two totals, absent where it is not known. (Before, this test pinned the sum: 0.25 + 0.5 = 0.75 for a session that had spent 0.5.)
func TestClaudeCostIsTheLastTotalOfTheSessionAndARunsOwnCostIsADifference(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	end := func(seq int64, exec string, cost float64) claudecode.Record {
		r := histTurnEnd(seq, exec, "completed", base.Add(time.Duration(seq)*time.Second))
		r.CostUSD = cost
		return r
	}
	h := &histReader{calls: map[string]int{}, hist: map[string]claudecode.ReadResult{
		"claudecode:s1": {Records: []claudecode.Record{
			histTurnStart(1, "e1", "one", base), end(2, "e1", 0.25),
			histTurnStart(3, "e2", "two", base), end(4, "e2", 0),
			histTurnStart(5, "e3", "three", base), end(6, "e3", 0.5),
		}},
		"claudecode:s2": {Records: []claudecode.Record{histTurnStart(1, "f1", "one", base), end(2, "f1", 0)}},
		"claudecode:s3": {Records: []claudecode.Record{
			histTurnStart(1, "g1", "one", base), end(2, "g1", 0.25),
			histTurnStart(3, "g2", "two", base), end(4, "g2", 0.75),
			histTurnStart(5, "g3", "three", base), end(6, "g3", 2.0),
		}},
	}}
	d, _ := histSource(t, h)

	u := d.claudeUsage("claudecode:s1")
	if u == nil || u.Cost == nil || *u.Cost != 0.5 || u.CostUnit != "USD" {
		t.Fatalf("session usage = %+v, want the last total, 0.5 USD (not the sum 0.75)", u)
	}
	if u.Input != nil || u.Output != nil {
		t.Errorf("Claude's history declares no tokens: they must stay undeclared")
	}
	var perExec []bool
	for _, x := range d.claudeExecutions("claudecode:s1") {
		perExec = append(perExec, x.Usage != nil)
	}
	if len(perExec) != 3 || perExec[0] || perExec[1] || perExec[2] {
		t.Errorf("per-execution usage declared = %v, want none (a first total, a turn with no figure and the turn after it give no difference)", perExec)
	}
	// a chain of totals: the session's cost is the last (2.0), a run's own is the difference, the first run has none
	if u := d.claudeUsage("claudecode:s3"); u == nil || u.Cost == nil || *u.Cost != 2.0 {
		t.Fatalf("s3 usage = %+v, want 2.0 (the sum of the totals would be 3.0)", u)
	}
	var own []float64
	for _, x := range d.claudeExecutions("claudecode:s3") {
		c := -1.0
		if x.Usage != nil && x.Usage.Cost != nil {
			c = *x.Usage.Cost
		}
		own = append(own, c)
	}
	if len(own) != 3 || own[0] != -1 || own[1] != 0.5 || own[2] != 1.25 {
		t.Errorf("s3 per-run costs = %v, want [none 0.5 1.25]", own)
	}
	if d.claudeUsage("claudecode:s2") != nil {
		t.Errorf("a session whose turns reported no cost has no usage (not a cost of 0)")
	}
	if d.claudeUsage("claudecode:nohistory") != nil {
		t.Errorf("an unreadable history has no usage")
	}
}
