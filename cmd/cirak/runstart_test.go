package main

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// HOME-MINUTES (task #2643): the start of the run that works now, read from the end of an agent's newest transcript. Fake trees and invented lines only.

func writeTranscript(t *testing.T, claude, dir, name string, lines ...string) string {
	t.Helper()
	d := filepath.Join(claude, "projects", dir)
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(d, name)
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const (
	promptA = `{"type":"user","timestamp":"2026-12-30T10:00:00.000Z","message":{"role":"user","content":"first job"}}`
	asst    = `{"type":"assistant","timestamp":"2026-12-30T10:01:00.000Z","message":{"role":"assistant","content":[{"type":"text","text":"ok"}]}}`
	promptB = `{"type":"user","timestamp":"2026-12-30T11:46:00.000Z","message":{"role":"user","content":[{"type":"text","text":"second job"}]}}`
	toolRes = `{"type":"user","timestamp":"2026-12-30T11:50:00.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"x","content":"done"}]}}`
)

func TestTheRunStartIsTheNewestPromptNotAToolResult(t *testing.T) {
	claude := t.TempDir()
	writeTranscript(t, claude, "-work-kindi", "a.jsonl", promptA, asst, promptB, asst, toolRes, asst)
	got := runStartByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true})
	want := time.Date(2026, 12, 30, 11, 46, 0, 0, time.UTC)
	if !got["kindi"].Equal(want) {
		t.Errorf("start = %v, want %v", got["kindi"], want)
	}
}

func TestOnlyAnAgentThatWorksIsRead(t *testing.T) {
	claude := t.TempDir()
	writeTranscript(t, claude, "-work-kindi", "a.jsonl", promptB)
	writeTranscript(t, claude, "-work-sinan", "a.jsonl", promptB)
	got := runStartByAgent(claude, []string{"kindi", "sinan"}, 2, map[string]bool{"kindi": true})
	if _, ok := got["sinan"]; ok || got["kindi"].IsZero() {
		t.Errorf("got %v: want Kindi only", got)
	}
	if n := len(runStartByAgent(claude, []string{"kindi"}, 2, nil)); n != 0 {
		t.Errorf("no agent works, %d starts", n)
	}
}

func TestTheNewestTranscriptDecides(t *testing.T) {
	claude := t.TempDir()
	old := writeTranscript(t, claude, "-work-kindi", "old.jsonl", promptA)
	writeTranscript(t, claude, "-work-kindi", "new.jsonl", promptB)
	past := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	got := runStartByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true})
	if !got["kindi"].Equal(time.Date(2026, 12, 30, 11, 46, 0, 0, time.UTC)) {
		t.Errorf("start = %v: not the newest file's prompt", got["kindi"])
	}
}

func TestAnUnknownStartIsLeftOut(t *testing.T) {
	for name, lines := range map[string][]string{
		"only tool results": {toolRes, asst}, "garbage": {"garbage", "{"}, "no time": {`{"type":"user","message":{"role":"user","content":"x"}}`},
		"bad time": {`{"type":"user","timestamp":"yesterday","message":{"role":"user","content":"x"}}`}, "empty file": {""},
	} {
		claude := t.TempDir()
		writeTranscript(t, claude, "-work-kindi", "a.jsonl", lines...)
		if got := runStartByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true}); len(got) != 0 {
			t.Errorf("%s: got %v, want nothing", name, got)
		}
	}
}

func TestOnlyTheEndOfALongTranscriptIsRead(t *testing.T) {
	claude := t.TempDir()
	pad := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"` + strings.Repeat("x", 1000) + `"}]}}`
	long := []string{promptA} // a prompt far before the tail: it must not be found
	for i := 0; i < 400; i++ {
		long = append(long, pad)
	}
	writeTranscript(t, claude, "-work-kindi", "a.jsonl", long...)
	if got := runStartByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true}); len(got) != 0 {
		t.Errorf("a prompt beyond %d bytes from the end was read: %v", maxRunTail, got)
	}
	long = append(long, promptB, pad)
	writeTranscript(t, claude, "-work-kindi", "a.jsonl", long...)
	if got := runStartByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true}); got["kindi"].IsZero() {
		t.Error("a prompt inside the tail was not found")
	}
}

func TestALinkedTranscriptIsNotFollowed(t *testing.T) {
	claude := t.TempDir()
	outside := filepath.Join(t.TempDir(), "o")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "a.jsonl"), []byte(promptB+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(claude, "projects", "-work-kindi")
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "a.jsonl"), filepath.Join(d, "a.jsonl")); err != nil {
		t.Skip("no symlinks")
	}
	if got := runStartByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true}); len(got) != 0 {
		t.Errorf("a link was followed: %v", got)
	}
}

// The row carries the start of an agent that works, asked once per workspace with the names of the agents that work.
func TestTheProjectRowCarriesTheStartOfAWorkingAgent(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	id := workspaceIDFor("b1", seedProject)
	start := time.Unix(1_700_000_000, 0)
	var asked []map[string]bool
	r.e.branchOf = func(string, string) string { return "b" }
	r.e.lastRuns = func(string, []string, int) map[string]time.Time { return nil }
	r.e.runStarts = func(dir string, agents []string, layout int, running map[string]bool) map[string]time.Time {
		asked = append(asked, running)
		return map[string]time.Time{"main": start, "nightingale": start.Add(time.Hour)}
	}
	rows := r.e.projectWorkspaces(ctx, "api", func(w workspace.ID, dir string) bool { return w == id && dir == "/work/main" })
	if len(asked) != 1 || len(asked[0]) != 1 || !asked[0]["main"] {
		t.Fatalf("asked %v, want one call naming main only", asked)
	}
	if main := rows[0].Agents[0]; main.Name != "main" || !main.RunStarted.Equal(start) {
		t.Errorf("main %+v", main)
	}
}

// Two directories of one agent (`-work-kindi` and `-work-kindi-sub`): the newer transcript decides, whichever directory is listed first.
func TestTheNewerOfTwoDirectoriesOfOneAgentDecides(t *testing.T) {
	for _, newer := range []string{"-work-kindi", "-work-kindi-sub"} {
		claude := t.TempDir()
		older := "-work-kindi-sub"
		if newer == older {
			older = "-work-kindi"
		}
		o := writeTranscript(t, claude, older, "a.jsonl", promptA)
		writeTranscript(t, claude, newer, "a.jsonl", promptB)
		past := time.Now().Add(-48 * time.Hour)
		if err := os.Chtimes(o, past, past); err != nil {
			t.Fatal(err)
		}
		got := runStartByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true})
		if !got["kindi"].Equal(time.Date(2026, 12, 30, 11, 46, 0, 0, time.UTC)) {
			t.Errorf("newer %s: start %v", newer, got["kindi"])
		}
	}
}

// FIX-2650 (R2650-A P2-1): a subagent's prompt (isSidechain) and a meta line (isMeta) are no person's prompt: they do not restart the run's clock.
func TestASidechainOrMetaLineDoesNotRestartTheClock(t *testing.T) {
	side := `{"type":"user","isSidechain":true,"timestamp":"2026-12-30T12:30:00.000Z","message":{"role":"user","content":"subagent task"}}`
	meta := `{"type":"user","isMeta":true,"timestamp":"2026-12-30T12:40:00.000Z","message":{"role":"user","content":"caveat text"}}`
	both := `{"type":"user","isSidechain":true,"isMeta":true,"timestamp":"2026-12-30T12:50:00.000Z","message":{"role":"user","content":[{"type":"text","text":"x"}]}}`
	want := time.Date(2026, 12, 30, 11, 46, 0, 0, time.UTC)
	for name, extra := range map[string][]string{"sidechain": {side}, "meta": {meta}, "both": {both}, "all three after": {side, meta, both}} {
		claude := t.TempDir()
		writeTranscript(t, claude, "-work-kindi", "a.jsonl", append([]string{promptA, asst, promptB, asst}, extra...)...)
		got := runStartByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true})
		if !got["kindi"].Equal(want) {
			t.Errorf("%s: start = %v, want %v (the main prompt)", name, got["kindi"], want)
		}
	}
	// a transcript that holds only such lines gives no start at all
	claude := t.TempDir()
	writeTranscript(t, claude, "-work-kindi", "a.jsonl", side, meta)
	if got := runStartByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true}); len(got) != 0 {
		t.Errorf("only sidechain and meta lines: got %v, want nothing", got)
	}
	// "false" is a prompt as before
	plain := `{"type":"user","isSidechain":false,"isMeta":false,"timestamp":"2026-12-30T12:55:00.000Z","message":{"role":"user","content":"real"}}`
	claude = t.TempDir()
	writeTranscript(t, claude, "-work-kindi", "a.jsonl", promptB, plain)
	if got := runStartByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true}); !got["kindi"].Equal(time.Date(2026, 12, 30, 12, 55, 0, 0, time.UTC)) {
		t.Errorf("isSidechain/isMeta false: start = %v", got["kindi"])
	}
}

// FIX-2650 (R2650-A P3-2): the newest prompt's own time decides. When it does not parse (or is missing) there is no clock; the minutes of an older prompt are never shown for it.
func TestANewestPromptWithoutATimeGivesNoClockNotAnOlderOne(t *testing.T) {
	for name, bad := range map[string]string{
		"unparseable": `{"type":"user","timestamp":"yesterday","message":{"role":"user","content":"newest"}}`,
		"missing":     `{"type":"user","message":{"role":"user","content":"newest"}}`,
		"empty":       `{"type":"user","timestamp":"","message":{"role":"user","content":"newest"}}`,
	} {
		claude := t.TempDir()
		writeTranscript(t, claude, "-work-kindi", "a.jsonl", promptA, asst, promptB, asst, bad, asst)
		if got := runStartByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true}); len(got) != 0 {
			t.Errorf("%s: got %v: an older prompt's time was used", name, got)
		}
	}
}

// FIX-2650 (R2650-A P3-1): only an agent that works now is read: the transcript of one that does not is never opened, whatever it holds.
func TestAnAgentThatDoesNotWorkIsNeverOpened(t *testing.T) {
	claude := t.TempDir()
	writeTranscript(t, claude, "-work-kindi", "a.jsonl", promptB)
	writeTranscript(t, claude, "-work-sinan", "a.jsonl", promptB)
	writeTranscript(t, claude, "-work-nightingale", "a.jsonl", promptA)
	got := runStartByAgent(claude, []string{"kindi", "sinan", "nightingale"}, 2, map[string]bool{"kindi": true, "sinan": false})
	if len(got) != 1 || got["kindi"].IsZero() {
		t.Errorf("got %v: only Kindi works (Sinan is false, Nightingale is absent)", got)
	}
}

// FIX-2650 (R2650-A P3-3, closed for the tool_result mutant): a list that holds a text item AND a tool result is the harness's answer to a tool, not a prompt.
func TestAListWithATextAndAToolResultIsNoPrompt(t *testing.T) {
	mixed := `{"type":"user","timestamp":"2026-12-30T12:20:00.000Z","message":{"role":"user","content":[{"type":"text","text":"note"},{"type":"tool_result","tool_use_id":"x","content":"done"}]}}`
	claude := t.TempDir()
	writeTranscript(t, claude, "-work-kindi", "a.jsonl", promptB, asst, mixed)
	if got := runStartByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true}); !got["kindi"].Equal(time.Date(2026, 12, 30, 11, 46, 0, 0, time.UTC)) {
		t.Errorf("start = %v: the mixed line restarted the clock", got["kindi"])
	}
}
