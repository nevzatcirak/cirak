package claudecode

import "testing"

func turnEnd(exec string, cost float64) Record {
	return Record{Kind: KindTurnEnd, ExecutionID: exec, CostUSD: cost}
}

func TestARunsCostIsTheDifferenceOfTwoTotalsOfTheSameSession(t *testing.T) {
	got := RunCosts([]Record{turnEnd("a", 0.50), turnEnd("b", 0.75), turnEnd("c", 2.00)})
	if got["a"].RunKnown || got["a"].Session != 0.50 { // the first record: nothing before it is known
		t.Errorf("a: %+v", got["a"])
	}
	if b := got["b"]; !b.RunKnown || b.Run != 0.25 || b.Session != 0.75 {
		t.Errorf("b: %+v", b)
	}
	if c := got["c"]; !c.RunKnown || c.Run != 1.25 || c.Session != 2.00 {
		t.Errorf("c: %+v", c)
	}
	// the sum of the runs' own costs plus the first total is the last total, never more (a sum over the totals would be 3.25)
	sum := got["a"].Session
	for _, k := range []string{"b", "c"} {
		sum += got[k].Run
	}
	if sum != 2.00 {
		t.Errorf("the runs add up to %v, not the session's total", sum)
	}
}

func TestNoRunCostIsGivenWhereTheDifferenceIsNotKnown(t *testing.T) {
	// a turn with no figure, a run the restart cut and a total that went down each leave the next run without a difference
	got := RunCosts([]Record{turnEnd("a", 1.0), turnEnd("b", 0), turnEnd("c", 3.0), {Kind: KindRestartGap, ExecutionID: "x"}, turnEnd("d", 4.0), turnEnd("e", 1.5), turnEnd("f", 2.0)})
	for _, k := range []string{"c", "d", "e"} {
		if got[k].RunKnown {
			t.Errorf("%s has a run cost: %+v", k, got[k])
		}
	}
	if _, ok := got["b"]; ok {
		t.Error("a turn with no figure got a cost")
	}
	if f := got["f"]; !f.RunKnown || f.Run != 0.5 {
		t.Errorf("f: %+v", f)
	}
	// a drop closes a stretch: the session so far keeps what the stretch before it spent
	if e := got["e"]; e.Session != 4.0+1.5 {
		t.Errorf("e's session total %v, want 5.5", e.Session)
	}
	if f := got["f"]; f.Session != 6.0 {
		t.Errorf("f's session total %v, want 6", f.Session)
	}
	// an equal total is a known run of nothing, not an unknown one
	if g := RunCosts([]Record{turnEnd("a", 1), turnEnd("b", 1)})["b"]; !g.RunKnown || g.Run != 0 {
		t.Errorf("an equal total: %+v", g)
	}
}
