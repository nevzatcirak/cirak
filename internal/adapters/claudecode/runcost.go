package claudecode

// RUN-COST (task #2784, D229 item 2): `total_cost_usd` of a RESUMED session is the session's whole spend, not the run's (the Agent SDK's cost tracking says so: "A resumed call's results report
// the session's whole spend", and "summing results double-counts the restored spend"). The history store keeps that figure per turn_end as the CLI reported it. So the run's own cost is a
// difference between two totals of the same session, and it is known only when both are: a total the Bridge did not read (a turn without a figure, a run the restart cut, the first record of
// the window the store read) or one that went DOWN (an older CLI started a resumed session's total at zero; a cleared session) gives no difference. It is then absent, never a guess.

// RunCost is the cost of one run as the history tells it.
type RunCost struct {
	// Run is this run's own spend: the difference to the session's total at the run before. Valid only when RunKnown.
	Run      float64
	RunKnown bool
	// Session is the session's spend so far at this run's end: the total the CLI reported, plus the totals of the stretches that a drop of the total closed before it.
	Session float64
}

// RunCosts reads the turn_end and restart_gap records of one session, in the order the store gives them, and returns the cost of every run that reported one, by execution id. A record
// with no figure (CostUSD 0: not reported) and a restart_gap break the chain: the next total holds spend that nothing here measured, so it gives no difference.
func RunCosts(recs []Record) map[string]RunCost {
	out := map[string]RunCost{}
	var prev, carry float64
	have := false
	for _, r := range recs {
		switch r.Kind {
		case KindRestartGap:
			have = false
		case KindTurnEnd:
			c := r.CostUSD
			if c <= 0 {
				have = false
				continue
			}
			rc := RunCost{}
			switch {
			case !have:
			case c >= prev:
				rc.Run, rc.RunKnown = c-prev, true
			default: // the total went down: a new stretch (an older CLI, a cleared session); the stretch before is kept in the session's sum
				carry += prev
			}
			rc.Session = carry + c
			prev, have = c, true
			out[r.ExecutionID] = rc
		}
	}
	return out
}
