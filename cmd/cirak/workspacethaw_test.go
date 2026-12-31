package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// FREEZE (task #2749): the start of the Bridge thaws what an earlier Bridge froze, before anything can ask for a workspace.

type thawProvider struct {
	workspace.Provider
	calls int
	n     int
	err   error
}

func (t *thawProvider) RecoverFrozen(context.Context) (int, error) { t.calls++; return t.n, t.err }

func TestTheStartThawsWhatAnEarlierBridgeFroze(t *testing.T) {
	src, err := os.ReadFile("workspaceruntime.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	i, j, k := strings.Index(s, "giveBackRemovals(p, reg)"), strings.Index(s, "thawFrozen(p)"), strings.Index(s, "ens = newWorkspaceEnsurer(p, id, s.StateDir, roo")
	if i < 0 || j < i || k < j {
		t.Fatalf("thawFrozen is not called between the give-back of removals and the ensurer (%d, %d, %d)", i, j, k)
	}
	p := &thawProvider{n: 2}
	thawFrozen(p)
	if p.calls != 1 {
		t.Errorf("RecoverFrozen asked %d times, want once", p.calls)
	}
	thawFrozen(&thawProvider{err: errors.New("daemon down")}) // an error is said, never fatal
	thawFrozen(nil)                                           // a provider that cannot pause is no error
}
