package reasontext

import (
	"slices"
	"strings"
	"testing"
)

// MEMORY-GATE (D224 (2), task #2774): a run that the host's or the workspace's free memory cannot take is refused with the numbers, never queued in silence.
func TestMemoryLowSaysTheNumbersOfWhatRefused(t *testing.T) {
	for name, c := range map[string]struct {
		d    *Detail
		want []string
	}{
		"host": {&Detail{Memory: MemoryHost, FreeMiB: 614, NeedMiB: 1024, Count: 3},
			[]string{"workspace_memory_low: the server has 0.6 GB of memory free, and a run needs 1 GB; 3 agents are at work.", "try again when an agent has finished", "Nothing was started"}},
		"host one agent": {&Detail{Memory: MemoryHost, FreeMiB: 900, NeedMiB: 1024, Count: 1}, []string{"0.9 GB of memory free", "; 1 agent is at work."}},
		"host none":      {&Detail{Memory: MemoryHost, FreeMiB: 300, NeedMiB: 1024}, []string{"0.3 GB of memory free", "; no agent of Cirak is at work, so the memory is held by other programs of the server."}},
		"swap": {&Detail{Memory: MemorySwap, FreeMiB: 205, TotalMiB: 4096, NeedMiB: 1024, Count: 4},
			[]string{"its swap is nearly full (0.2 GB of 4 GB free)", "waiting for memory", "4 agents are at work"}},
		"workspace": {&Detail{Memory: MemoryWorkspace, FreeMiB: 820, Own: 2048, NeedMiB: 1024, Count: 1},
			[]string{"this workspace has 0.8 GB of its 2 GB of memory free, and one more run needs 1 GB of it; 1 agent is at work in it.", "raise the project's memory", "split the project's agents over two workspaces"}},
	} {
		got := Sentence("workspace_memory_low", c.d)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q lacks %q", name, got, w)
			}
		}
	}
	plain := Sentence("workspace_memory_low", nil)
	if !strings.HasPrefix(plain, "workspace_memory_low: the server has too little memory free for one more run") || strings.Contains(plain, "GB") {
		t.Errorf("without numbers: %q", plain)
	}
	if !slices.Contains(Words(), "workspace_memory_low") {
		t.Error("Words lacks workspace_memory_low")
	}
	for mib, want := range map[int64]string{1024: "1 GB", 1536: "1.5 GB", 614: "0.6 GB", 0: "0 GB", 20: "less than 0.1 GB", 10240: "10 GB"} {
		if got := gbText(mib); got != want {
			t.Errorf("gbText(%d) = %q, want %q", mib, got, want)
		}
	}
}
