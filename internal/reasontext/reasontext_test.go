package reasontext

import (
	"fmt"
	"strings"
	"testing"
)

func TestTheHostFullSentenceSaysTheNumbersTheRunningWorkspacesAndWhatToDo(t *testing.T) {
	s := Sentence("workspace_host_full", &Detail{Used: 4096, Own: 1536, Bound: 5000, Names: []string{"web/main", "cirak/b", "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", "/srv/clones/x", "Bad/Name"}})
	for _, w := range []string{"workspace_host_full: ", "come to 4096 MiB", "needs 1536 MiB", "bound of 5000 MiB (workspace.host_memory_mib)",
		"Running now: cirak/b, web/main, ws_aaaaaaaaaaaaaaaaaaaaaaaaaa.", "stop a workspace", "lower a project's memory limit", "raise workspace.host_memory_mib", "Nothing was made or started"} {
		if !strings.Contains(s, w) {
			t.Errorf("lacks %q: %s", w, s)
		}
	}
	if strings.Contains(s, "/srv") || strings.Contains(s, "Bad") {
		t.Errorf("a label that is not one is told: %s", s)
	}
	// no numbers known: the words and the way on, no zero
	if s := Sentence("workspace_host_full", nil); strings.Contains(s, " 0 MiB") || strings.Contains(s, "Running now") || !strings.Contains(s, "stop a workspace") {
		t.Errorf("without a detail: %s", s)
	}
	if s := Sentence("workspace_host_full", &Detail{}); !strings.Contains(s, "Running now: none") || strings.Contains(s, " 0 MiB") {
		t.Errorf("an empty detail: %s", s)
	}
	var many []string
	for i := 0; i < 20; i++ {
		many = append(many, fmt.Sprintf("p%02d/main", i))
	}
	if s := Sentence("workspace_host_full", &Detail{Names: many}); !strings.Contains(s, "p11/main and 8 more") || strings.Contains(s, "p12/main") {
		t.Errorf("many names: %s", s)
	}
}

func TestTheDiskAndQuotaSentencesSayTheirNumbers(t *testing.T) {
	if s := Sentence("workspace_disk_full", &Detail{Used: 40, Own: 5, Bound: 40, Names: []string{"api/main"}}); !strings.Contains(s, "come to 40 GiB, this one needs 5 GiB") || !strings.Contains(s, "bound of 40 GiB (workspace.host_disk_gib)") || !strings.Contains(s, "exist: api/main") {
		t.Errorf("disk: %s", s)
	}
	if s := Sentence("workspace_quota", &Detail{Quota: QuotaCount, Count: 8, Max: 8}); !strings.Contains(s, "already has 8 workspaces") || !strings.Contains(s, "max_workspaces is 8") || strings.Contains(s, "free") {
		t.Errorf("count: %s", s)
	}
	if s := Sentence("workspace_quota", &Detail{Quota: QuotaFree, FreeGiB: 7, NeedGiB: 10}); !strings.Contains(s, "has 7 GiB free") || !strings.Contains(s, "at least 10 GiB free") {
		t.Errorf("free: %s", s)
	}
	if s := Sentence("workspace_quota", nil); !strings.Contains(s, "max_workspaces") || !strings.Contains(s, "free space") {
		t.Errorf("not known which: %s", s)
	}
}

func TestEveryFixedSentenceIsAPlainSentenceWithTheWordFirst(t *testing.T) {
	for w := range sentences {
		s := Sentence(w, nil)
		if !strings.HasPrefix(s, w+": ") || len(s) < len(w)+40 || strings.Contains(s, "could not be made or started") || strings.ContainsAny(s, "\n\r\x00") {
			t.Errorf("%s: %q", w, s)
		}
		if !Has(w) {
			t.Errorf("Has(%s)", w)
		}
	}
	if Sentence("no_such_word", nil) != "" || Has("no_such_word") {
		t.Error("a word without a sentence has one")
	}
}

func TestALabelIsTheProjectsOrTheID(t *testing.T) {
	for _, c := range []struct{ project, name, id, want string }{
		{"cirak", "", "ws_x", "cirak/main"},
		{"cirak", "b", "ws_x", "cirak/b"},
		{"", "", "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"},
		{"Bad Project", "main", "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"},
	} {
		if got := Label(c.project, c.name, c.id); got != c.want {
			t.Errorf("Label(%q, %q) = %q, want %q", c.project, c.name, got, c.want)
		}
	}
}

// MERGE-2270 (review #2288 P3-3): an archive whose export is more than 30 minutes old is refused with workspace_receipt; the sentence says why, and what to do, for it and for a delete.
func TestTheReceiptSentenceSaysWhyAnOldExportIsRefused(t *testing.T) {
	s := Sentence("workspace_receipt", nil)
	for _, want := range []string{"30 minutes", "archive the agent again", "export"} {
		if !strings.Contains(strings.ToLower(s), want) {
			t.Errorf("the sentence lacks %q: %q", want, s)
		}
	}
}

// OOM-SENTENCE: the out-of-memory end names the workspace and its limit, and what to do.
func TestTheOutOfMemorySentence(t *testing.T) {
	s := Sentence("workspace_out_of_memory", &Detail{Own: 3072})
	for _, want := range []string{"workspace_out_of_memory: the workspace ran out of memory", "(its limit is 3072 MiB)", "raise the project's memory", "stop another workspace"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q lacks %q", s, want)
		}
	}
	for _, d := range []*Detail{nil, {}} {
		if s := Sentence("workspace_out_of_memory", d); strings.Contains(s, "MiB") || !strings.HasPrefix(s, "workspace_out_of_memory: ") {
			t.Errorf("%+v: %q", d, s)
		}
	}
}

// OUT-OF-MEMORY (task #2753): the note of a run in whose window a process of the workspace was ended for memory: the limit in GB when it is whole ones, and the way to it.
func TestTheMemoryKilledNote(t *testing.T) {
	for mib, want := range map[int]string{2048: "It ran out of memory (2 GB): ", 1536: "It ran out of memory (1536 MiB): ", 0: "It ran out of memory: "} {
		s := MemoryKilled(mib)
		if !strings.HasPrefix(s, want) || !strings.Contains(s, "the kernel ended a process") || !strings.Contains(s, "raise the project's memory") || strings.Contains(s, "137") {
			t.Errorf("%d: %q", mib, s)
		}
	}
}

// ROOM (D222, task #2759): the count refusal says it is the server's limit, not the project's own number, and where each is changed.
func TestTheCountRefusalSaysItIsTheServersLimitNotTheProjects(t *testing.T) {
	got := Sentence("workspace_quota", &Detail{Quota: QuotaCount, Count: 8, Max: 8})
	for _, want := range []string{"this server already has 8 workspaces, running and stopped, the most it has room for (the lifecycle file's max_workspaces is 8)",
		"This is the server's limit, not the project's own number of workspaces (that one is on the project's page in the Cirak console)",
		"remove a workspace you no longer need on the Cirak console's Workspaces page"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
}

// TRIAL-FIX-10 (P3-4 of #3152): after a wrong statement of the daemon's map, the workspace made under it is not mended: the sentence says to make it again.
func TestTheUIDMapSentenceSaysThatAWorkspaceMadeUnderAWrongStatementIsMadeAgain(t *testing.T) {
	s := Sentence("workspace_uid_map", nil)
	if !strings.Contains(s, "delete this workspace and make it again") || !strings.Contains(s, "workspace.docker.uid_map") {
		t.Errorf("%q", s)
	}
}
