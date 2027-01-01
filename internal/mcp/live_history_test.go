package mcp

import (
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// FIX-3035 P3-6 (A's review #3037): the model and the Bridge's stop reason on a turn_end are for the console's live view; read_session_history never gives them out, with either view.
func TestTheModelAndTheStopReasonOfATurnEndAreNotInTheSessionHistory(t *testing.T) {
	r := claudecode.Record{Seq: 7, ExecutionID: "exec-1", Kind: claudecode.KindTurnEnd, State: "failed", Model: "claude-planted-model-9", StopReason: "limit_planted", At: time.Unix(1700000000, 0)}
	for _, textOnly := range []bool{false, true} {
		m := claudeMessage("claudecode:s", r, textOnly)
		var all strings.Builder
		for _, p := range m.Parts {
			all.Write(p)
		}
		for _, bad := range []string{"claude-planted-model-9", "limit_planted", `"model"`, "stop_reason"} {
			if strings.Contains(all.String(), bad) {
				t.Errorf("textOnly=%v: the history carries %q: %s", textOnly, bad, all.String())
			}
		}
		if !strings.Contains(all.String(), `"failed"`) {
			t.Errorf("textOnly=%v: the turn_end itself is gone: %s", textOnly, all.String())
		}
	}
}
