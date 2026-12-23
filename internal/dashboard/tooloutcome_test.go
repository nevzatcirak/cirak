package dashboard

import (
	"net/http"
	"strings"
	"testing"
)

func outTool(name, outcome string, dur int64, has bool) TranscriptItem {
	it := tool(name, "")
	it.Outcome, it.DurMS, it.HasDur = outcome, dur, has
	return it
}

// TOOL-OUTCOME (task #1618): a tool row shows its outcome as a word with its state colour; no outcome reads "outcome not recorded" with no colour.
func TestToolRowShowsTheOutcomeWordAndColour(t *testing.T) {
	src := newTrSource(TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{
		trRunOf(1, outTool("Bash", OutcomeNoError, 2500, true), outTool("Edit", OutcomeError, 40, true), outTool("Write", OutcomeDenied, 0, false), outTool("Read", "", 0, false),
			outTool("Grep", "forged<b>", 0, false)),
	}})
	code, body, _ := trGet(t, src, "/session/claudecode/"+trSession+"/transcript")
	if code != http.StatusOK {
		t.Fatalf("GET = %d", code)
	}
	for _, want := range []string{
		`<span class="badge">Bash</span> <span class="tr-outcome chip chip--ok">no error reported, 2.5 s</span>`,
		`<span class="badge">Edit</span> <span class="tr-outcome chip chip--error">error, 40 ms</span>`,
		`<span class="badge">Write</span> <span class="tr-outcome chip chip--warn">denied</span>`,
		`<span class="badge">Read</span> <span class="tr-outcome label">outcome not recorded</span>`,
		`<span class="badge">Grep</span> <span class="tr-outcome label">outcome not recorded</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}

// A run that completed but holds a denied or failed call is a Problem; one whose calls have no outcome is not.
func TestProblemsListsARunWithAFailedOrDeniedCall(t *testing.T) {
	good, bad, none := trRunOf(1, outTool("Bash", OutcomeNoError, 1, true)), trRunOf(2, outTool("Bash", OutcomeError, 1, true)), trRunOf(3, outTool("Bash", "", 0, false))
	den := trRunOf(4, outTool("Write", OutcomeDenied, 0, false))
	for i, tc := range []struct {
		r    TranscriptRun
		want bool
	}{{good, false}, {bad, true}, {none, false}, {den, true}} {
		if got := problemRun(tc.r); got != tc.want {
			t.Errorf("case %d: problemRun = %v, want %v", i, got, tc.want)
		}
	}
}
