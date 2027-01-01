package runner

import (
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/steps"
)

// TailSteps reads the latest steps, the last end and the model of a session from the END of the Bridge's own record of it (LIVE-1, #3001): at most maxBytes, once. A session with no record gives an empty
// Tail. The record holds each tool's NAME and a bounded input (a Block), a tool result's outcome and a turn's end with its model and stop reason: so the kind of a step and a file's base name come
// from them, as they do from the live stream.
func TailSteps(s *claudecode.Store, uuid string, maxBytes int64) (steps.Tail, error) {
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
