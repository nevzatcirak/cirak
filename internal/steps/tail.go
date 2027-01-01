package steps

import (
	"strings"
	"time"
)

// Rec is what the steps need of one record of the Bridge's own record of a session (claudecode.Record): its kind, time and thread, a tool use's name and input, a tool result's outcome, and what a
// turn's end says. It is a copy, so this package imports nothing.
type Rec struct {
	Kind, Thread, BlockType, Name, Input, ToolUseID, Outcome string
	State, StopReason, Model                                 string
	At                                                       time.Time
}

// Tail is what a record says of the agent's last run: its steps (oldest first), the counter of each kind, how it ended and the model it named.
type Tail struct {
	Steps  []tailStep
	Counts map[Kind]int
	End    *End
	Model  string
}

type tailStep struct {
	Step
	id     string
	passed bool // its result did not say error (LIVE-NITS, #3100 item 6; D252)
}

// FromRecs reads the steps of the LAST run out of records in their order. A run begins at a turn_start; its counters are its own. A tool result with the outcome "error" marks its tool use as failed,
// any other (no_error, or none recorded: is_error is optional and its absence is no error, D252) as ended well; a tool use with no result is neither.
func FromRecs(recs []Rec) Tail {
	t := Tail{Counts: map[Kind]int{}}
	for _, r := range recs {
		switch r.Kind {
		case "turn_start":
			t = Tail{Counts: map[Kind]int{}, Steps: t.Steps}
			t.add("", Message, "", false, r.At)
		case "assistant_block":
			helper := strings.HasPrefix(r.Thread, "sub:")
			switch r.BlockType {
			case "text":
				t.add("", Think, "", helper, r.At)
			case "tool_use":
				k, n := Classify(r.Name, r.Input)
				t.add(r.ToolUseID, k, n, helper, r.At)
			}
		case "tool_result":
			for i := range t.Steps {
				if t.Steps[i].id == r.ToolUseID && r.ToolUseID != "" {
					t.Steps[i].Failed, t.Steps[i].passed = r.Outcome == "error", r.Outcome != "error"
				}
			}
		case "turn_end":
			e := EndOf(r.State, r.StopReason)
			e.At = r.At
			t.End = &e
			if m := ShortModel(r.Model); m != "" {
				t.Model = m
			}
		case "restart_gap":
			t.End = &End{Kind: "restart", At: r.At}
		}
	}
	if len(t.Steps) > MaxSteps {
		t.Steps = t.Steps[len(t.Steps)-MaxSteps:]
	}
	return t
}

func (t *Tail) add(id string, k Kind, name string, helper bool, at time.Time) {
	th := "main"
	if helper {
		th = "helper"
	}
	t.Steps = append(t.Steps, tailStep{Step: Step{Kind: k, At: at, Name: name, Thread: th}, id: id})
	t.Counts[k]++
}
