package mcp

import (
	"testing"

	"github.com/nevzatcirak/cirak/internal/execution"
)

// OOM-SENTENCE: only the closed word the runner writes is looked for, only in a failed or unknown end, and only the sentence after it is shown.
func TestTheConsoleTakesTheOutOfMemorySentenceFromTheError(t *testing.T) {
	const e = "PROCESS_ENDED_WITHOUT_RESULT: workspace_out_of_memory: the workspace ran out of memory while this run was going (its limit is 2048 MiB), and a process of it was ended"
	for _, st := range []string{"unknown", "failed"} {
		if got := troubleText(execution.Execution{State: st, Error: e}); got != "The workspace ran out of memory: the workspace ran out of memory while this run was going (its limit is 2048 MiB), and a process of it was ended" {
			t.Errorf("%s: %q", st, got)
		}
	}
	for name, x := range map[string]execution.Execution{
		"completed":          {State: "completed", Error: e},
		"another error":      {State: "failed", Error: "CLI_EXIT_NONZERO: exit 1"},
		"the word elsewhere": {State: "failed", Error: "workspace_out_of_memory"},
		"no error":           {State: "unknown"},
	} {
		if got := troubleText(x); got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// OUT-OF-MEMORY (task #2753): a completed run whose result carries the out_of_memory note shows that note; a failed one keeps the sentence of its error.
func TestTheConsoleShowsTheMemoryNoteOfACompletedRun(t *testing.T) {
	n := &execution.OutOfMemory{LimitMiB: 2048, Sentence: "It ran out of memory (2 GB): the kernel ended a process"}
	for _, st := range []string{"completed", "interrupted"} {
		if got := troubleText(execution.Execution{State: st, OutOfMemory: n}); got != n.Sentence {
			t.Errorf("%s: %q", st, got)
		}
	}
	if got := troubleText(execution.Execution{State: "running", OutOfMemory: n}); got != "" {
		t.Errorf("a running run: %q", got)
	}
}
