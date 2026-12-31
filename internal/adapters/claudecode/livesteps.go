package claudecode

import "github.com/nevzatcirak/cirak/internal/steps"

// MaxLiveTail is the most bytes of the end of a session's record read to find the latest steps of an agent (LIVE-1, #3001): one read, once, for an agent the Board has not seen.
const MaxLiveTail = 256 << 10

// TailSteps reads the latest steps, the last end and the model of a session from the end of its record. A session with no record gives an empty Tail. The record holds each tool's NAME and a bounded
// input (a Block), a tool result's outcome and a turn's end with its model: so the kind of a step and a file's base name come from them, as they do from the live stream.
func (s *Store) TailSteps(uuid string, maxBytes int64) (steps.Tail, error) {
	recs, err := s.Tail(uuid, maxBytes)
	if err != nil {
		return steps.Tail{}, err
	}
	in := make([]steps.Rec, 0, len(recs))
	for _, r := range recs {
		x := steps.Rec{Kind: r.Kind, Thread: r.Thread, ToolUseID: r.ToolUseID, Outcome: r.Outcome, State: r.State, StopReason: r.StopReason, Model: r.Model, At: r.At}
		if r.Block != nil {
			x.BlockType, x.Name, x.Input, x.ToolUseID = r.Block.Type, r.Block.Name, r.Block.Input, r.Block.ID
		}
		in = append(in, x)
	}
	return steps.FromRecs(in), nil
}
