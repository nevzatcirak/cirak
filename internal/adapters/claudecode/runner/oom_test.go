package runner

import (
	"strings"
	"testing"
)

// OOM-SENTENCE (ADR-022 A2 5.5): a run whose child's Exit says the workspace ran out of memory in its window ends with the closed word and the plain sentence, with the limit; the guard
// rules of the end are those of any other end (the sentence changes the words, not the verdict).
func TestARunThatEndedForTheWorkspacesMemorySaysSoWithTheLimit(t *testing.T) {
	h := newHarness(t, nil)
	x := h.mustSend(1, "p", "key-oom-0000001")
	c := h.next(1)
	c.emit(h.initLine(1))
	c.emit(h.assistantLine(1, "partial"))
	c.finish(Exit{Code: 137, Signal: "killed", OutOfMemory: true, MemoryMiB: 2048})
	x = h.wait(x.ID)
	want := "PROCESS_ENDED_WITHOUT_RESULT: workspace_out_of_memory: the workspace ran out of memory while this run was going (its limit is 2048 MiB)"
	if x.State != "unknown" || !strings.HasPrefix(x.Error, want) || !strings.Contains(x.Error, "raise the project's memory") || !strings.Contains(x.Error, "stop another workspace") {
		t.Fatalf("view = %+v", x)
	}
	if strings.Contains(x.Error, "your run") {
		t.Fatalf("the sentence speaks of the workspace, never of the run as the culprit: %q", x.Error)
	}
	if v := h.verdict(x.ID); v.Row != "6" || v.GuardReleased {
		t.Fatalf("the verdict changed: %+v", v)
	}
}

// The same end without the daemon's change of the flag is a plain SIGKILL: nothing about memory is said.
func TestASIGKILLWithoutTheFlagsChangeSaysNothingAboutMemory(t *testing.T) {
	h := newHarness(t, nil)
	x := h.mustSend(1, "p", "key-oom-0000002")
	c := h.next(1)
	c.emit(h.initLine(1))
	c.emit(h.assistantLine(1, "partial"))
	c.finish(Exit{Code: 137, Signal: "killed"})
	x = h.wait(x.ID)
	if strings.Contains(x.Error, "memory") {
		t.Fatalf("view = %+v", x)
	}
}

// A run that completed is never told it failed, whatever an Exit says (the provider sets the flag only for a SIGKILL end, which never completes; this guards the words, not the verdict).
// A result followed by a SIGKILL end is unknown, and that one is told (the first test's case).
func TestACompletedRunIsNotToldItRanOutOfMemory(t *testing.T) {
	h := newHarness(t, nil)
	x := h.mustSend(1, "p", "key-oom-0000003")
	c := h.next(1)
	c.emit(h.initLine(1))
	c.emit(h.resultLine(1, nil))
	c.finish(Exit{Code: 0, OutOfMemory: true, MemoryMiB: 2048})
	x = h.wait(x.ID)
	if x.State != "completed" || strings.Contains(x.Error, "memory") {
		t.Fatalf("view = %+v", x)
	}
}

// A limit that is not known is left out of the sentence, never guessed.
func TestTheSentenceWithoutAKnownLimit(t *testing.T) {
	h := newHarness(t, nil)
	x := h.mustSend(1, "p", "key-oom-0000004")
	c := h.next(1)
	c.emit(h.initLine(1))
	c.finish(Exit{Code: 137, Signal: "killed", OutOfMemory: true})
	x = h.wait(x.ID)
	if !strings.Contains(x.Error, "workspace_out_of_memory: the workspace ran out of memory while this run was going, and a process") || strings.Contains(x.Error, "MiB") {
		t.Fatalf("view = %+v", x)
	}
}

// An exit whose status could not be obtained proves nothing, so nothing about memory is said even if the flag is set (the provider never sets it then; this guards the runner).
func TestAnUnknownExitIsNotToldItRanOutOfMemory(t *testing.T) {
	h := newHarness(t, nil)
	x := h.mustSend(1, "p", "key-oom-0000005")
	c := h.next(1)
	c.emit(h.initLine(1))
	c.finish(Exit{Unknown: true, OutOfMemory: true, MemoryMiB: 2048})
	x = h.wait(x.ID)
	if strings.Contains(x.Error, "memory") {
		t.Fatalf("view = %+v", x)
	}
}

// FIX-2267 (review #2272 P3-4): a known SIGKILL exit with the workspace's out-of-memory kill whose process group is still populated becomes an unknown exit (the wrapper's end does not
// prove the run ended): nothing about memory is said then, as for any unknown exit, since the run is not known to have ended for memory or at all.
func TestAnExitMadeUnknownByALiveGroupIsNotToldItRanOutOfMemory(t *testing.T) {
	h := newHarness(t, nil)
	x := h.mustSend(1, "p", "key-oom-0000006")
	c := h.next(1)
	c.emit(h.initLine(1))
	c.mu.Lock()
	c.groupBusy = true
	c.mu.Unlock()
	c.finish(Exit{Code: 137, Signal: "killed", OutOfMemory: true, MemoryMiB: 2048})
	x = h.wait(x.ID)
	if x.State != "unknown" || strings.Contains(x.Error, "memory") {
		t.Fatalf("view = %+v", x)
	}
}

// OUT-OF-MEMORY (task #2753, D219 (6)): live, `npm install` ended with exit 137 in a workspace of 2 GB and the person heard of it only from the agent's own words. A run that went on and
// ended by itself, in whose window the daemon saw an out-of-memory kill of the workspace, says so in its result (out_of_memory, with the limit and the way to it); it is not told it
// failed. Never from 137 alone: the provider sets MemoryKilled only from the daemon's own oom event.
func TestARunThatWentOnAfterAnOutOfMemoryKillSaysSoInItsResult(t *testing.T) {
	h := newHarness(t, nil)
	x := h.mustSend(1, "p", "key-oom-0000101")
	c := h.next(1)
	c.emit(h.initLine(1))
	c.emit(h.resultLine(1, nil))
	c.finish(Exit{Code: 0, MemoryKilled: true, MemoryMiB: 2048})
	x = h.wait(x.ID)
	if x.State != "completed" || x.Error != "" || x.OutOfMemory == nil {
		t.Fatalf("view = %+v", x)
	}
	if x.OutOfMemory.LimitMiB != 2048 || !strings.HasPrefix(x.OutOfMemory.Sentence, "It ran out of memory (2 GB): ") || !strings.Contains(x.OutOfMemory.Sentence, "raise the project's memory") {
		t.Fatalf("out_of_memory = %+v", x.OutOfMemory)
	}
}

func TestOnlyTheDaemonsWordGivesTheNote(t *testing.T) {
	for name, ex := range map[string]Exit{
		"an exit of 137 alone": {Code: 137},
		"nothing":              {Code: 0},
		"an unknown exit":      {Unknown: true, MemoryKilled: true, MemoryMiB: 2048},
	} {
		h := newHarness(t, nil)
		x := h.mustSend(1, "p", "key-oom-00002"+string(rune('a'+len(name)%26))+"0")
		c := h.next(1)
		c.emit(h.initLine(1))
		c.emit(h.resultLine(1, nil))
		c.finish(ex)
		if x = h.wait(x.ID); x.OutOfMemory != nil {
			t.Errorf("%s: %+v", name, x.OutOfMemory)
		}
	}
}

// A run that ended for memory (OOM-SENTENCE) carries the same note beside its error, so the console reads one field for both.
func TestARunThatEndedForMemoryCarriesTheNoteToo(t *testing.T) {
	h := newHarness(t, nil)
	x := h.mustSend(1, "p", "key-oom-0000103")
	c := h.next(1)
	c.emit(h.initLine(1))
	c.finish(Exit{Code: 137, Signal: "killed", OutOfMemory: true, MemoryMiB: 1536})
	x = h.wait(x.ID)
	if x.OutOfMemory == nil || x.OutOfMemory.LimitMiB != 1536 || !strings.HasPrefix(x.OutOfMemory.Sentence, "It ran out of memory (1536 MiB): ") {
		t.Fatalf("view = %+v", x)
	}
}

// FIX-2785 P2-2 ("never guessed"): the note is the word of a KNOWN exit with an empty group. Each of the two guards has its own test: an unknown exit, and a known one with processes
// left in the group (it is made unknown, and an out-of-memory kill of the workspace may be a left process's), say nothing, with the daemon's word set.
func TestAnUnknownExitWithTheDaemonsMemoryWordSaysNothing(t *testing.T) {
	for name, ex := range map[string]Exit{
		"killed by memory (the oom flag)": {Unknown: true, OutOfMemory: true, MemoryKilled: true, MemoryMiB: 2048},
		"a run that went on":              {Unknown: true, MemoryKilled: true, MemoryMiB: 2048},
	} {
		h := newHarness(t, nil)
		x := h.mustSend(1, "p", "key-oom-0000201")
		c := h.next(1)
		c.emit(h.initLine(1))
		c.emit(h.resultLine(1, nil))
		c.finish(ex)
		x = h.wait(x.ID)
		if x.OutOfMemory != nil || x.State != "unknown" {
			t.Errorf("%s: state %s, note %+v", name, x.State, x.OutOfMemory)
		}
	}
}

func TestAKnownExitWithProcessesLeftInTheGroupSaysNothingOfMemory(t *testing.T) {
	for name, ex := range map[string]Exit{
		"a run that went on":   {Code: 0, MemoryKilled: true, MemoryMiB: 2048},
		"killed by the memory": {Code: 137, Signal: "killed", OutOfMemory: true, MemoryKilled: true, MemoryMiB: 2048},
	} {
		h := groupBusyHarness(t)
		x := h.mustSend(1, "p", "key-oom-0000202")
		c := h.next(1)
		c.emit(h.initLine(1))
		c.emit(h.resultLine(1, nil))
		c.finish(ex)
		x = h.wait(x.ID)
		if x.OutOfMemory != nil || x.State != "unknown" || strings.Contains(x.Error, "memory") {
			t.Errorf("%s: state %s, note %+v, error %q", name, x.State, x.OutOfMemory, x.Error)
		}
	}
}
