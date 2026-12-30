package runner

import (
	"strings"
	"testing"
)

// SHARE-1 (ADR-022 A2 2.5): the sentence of workspace_runs_full carries the limit and the two ways out, and the refusal is a word, never a queue.
func TestTheRunsFullSentenceSaysTheLimitAndTheWayOut(t *testing.T) {
	s := StartRefusalTextLimit("workspace_runs_full", 4)
	for _, want := range []string{"workspace_runs_full: ", "already runs 4 agents at once, its limit", "try again when one has finished", "split the project's agents over two workspaces"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q lacks %q", s, want)
		}
	}
	if got := StartRefusalText("workspace_runs_full"); got != "workspace_runs_full" { // the limit is not known: the closed word only
		t.Errorf("without a limit: %q", got)
	}
	if got := StartRefusalTextLimit("workspace_session_held", 9); !strings.HasPrefix(got, "workspace_session_held: ") || strings.Contains(got, "9") { // its own sentence (LIVE-1), never the limit
		t.Errorf("another word with a limit: %q", got)
	}
}

type refusedFull struct{ limit int }

func (e refusedFull) Error() string            { return "refused workspace_runs_full" }
func (e refusedFull) StartRefusedWord() string { return "workspace_runs_full" }
func (e refusedFull) StartRefusedLimit() int   { return e.limit }

// A run the spawner refuses for a full workspace is a definite failure that says the limit, holds no guard, and a create says it too and makes no session.
func TestARunRefusedForAFullWorkspaceIsADefiniteFailureThatSaysTheLimit(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	fakeRights(h, "work")
	dir, _ := w.wsSession(t, "sub", rootUUID)
	_ = dir
	h.sp.failure = refusedFull{limit: 3}
	x, _, err := h.send(rootUUID, "a prompt", "key-runsfull-000001")
	if err != nil {
		t.Fatalf("the send itself was refused: %v", err)
	}
	y := h.wait(x.ID)
	if y.State != "failed" || !strings.Contains(y.Error, "already runs 3 agents at once, its limit") || !strings.Contains(y.Error, "workspace_runs_full") {
		t.Errorf("the refused run: %q %q", y.State, y.Error)
	}
	if held, _ := h.ex.SessionGuard("claudecode:" + rootUUID); held {
		t.Error("a refused run holds the guard")
	}
}

func TestACreateRefusedForAFullWorkspaceMakesNoSessionAndSaysTheLimit(t *testing.T) {
	h := newCreateHarness(t, newUUID1, newUUID2)
	h.sp.failure = refusedFull{limit: 2}
	o := await(t, h.start(h.w.root))
	if o.err == nil || !strings.Contains(o.err.Error(), "workspace_runs_full") || !strings.Contains(o.err.Error(), "already runs 2 agents at once") || !strings.Contains(o.err.Error(), "No session was made") {
		t.Errorf("the create: %v", o.err)
	}
	if o.res.Started {
		t.Errorf("a refused create says it started: %+v", o.res)
	}
}

// MEMORY-GATE: a 1 GB workspace has one agent at once by default now, so the sentence of a limit of one is said in the singular.
func TestRunsFullSaysOneAgentInTheSingular(t *testing.T) {
	if got := RunsFullSentence(1); !strings.Contains(got, "already runs 1 agent at once, its limit") {
		t.Errorf("%q", got)
	}
}
