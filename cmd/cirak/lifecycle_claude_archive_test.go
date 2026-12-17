package main

import (
	"context"
	"os"
	"testing"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcp"
)

// ADR-025 A1 (D77): the wiring installs the overlay lookup on the Claude adapter too, so a Claude session archived in the overlay refuses a new
// run in every process that refuses an archived OpenCode session; the lookup is keyed by the canonical claudecode:<uuid> ID.

type archiveCheckClaude struct {
	mcp.ClaudeHarness // nil: only SetArchiveCheck is called
	check             func(string) bool
}

func (c *archiveCheckClaude) SetArchiveCheck(f func(string) bool) { c.check = f }

func TestLifecycleInstallsTheArchiveCheckOnTheClaudeAdapter(t *testing.T) {
	const id = "claudecode:4e59c1bd-4333-4a71-875d-cba9301bd4a9"
	dir := newOverlayDir(t)
	w, err := openLifecycle(autoArchiveEnv(t, dir, ""), os.Geteuid(), false)
	if err != nil || w == nil || w.archive == nil {
		t.Fatalf("archive mode: %v %v", w, err)
	}
	t.Cleanup(w.Close)
	runs := execution.New(nil)
	t.Cleanup(runs.Close)
	cc := &archiveCheckClaude{}
	w.apply(&mcp.Server{Claude: cc}, runs)
	if cc.check == nil {
		t.Fatal("no archive check was installed on the Claude adapter")
	}
	if cc.check(id) {
		t.Fatal("a session that is not archived reads archived")
	}
	if _, _, err := w.store.Archive(context.Background(), id, "op"); err != nil {
		t.Fatal(err)
	}
	if !cc.check(id) || cc.check("4e59c1bd-4333-4a71-875d-cba9301bd4a9") {
		t.Fatal("the check is not keyed by the canonical claudecode: id")
	}
}
