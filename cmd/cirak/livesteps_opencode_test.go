package main

import (
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/steps"
)

// OPENCODE-LIVE (#3089, D250): the live view reads the steps of the OpenCode runs from the execution Manager's Board, set when the Manager exists; before that, and for an id that is not a
// session's, it knows no session.
func TestTheLiveViewKnowsAnOpenCodeSessionOnlyFromTheManagersBoard(t *testing.T) {
	var _ dashboard.SessionLiveSource = (*openCodeSteps)(nil)
	o := &openCodeSteps{}
	if _, ok := o.SessionLive("ses_a"); ok {
		t.Fatal("a session is known before the board is set")
	}
	b := steps.NewBoard()
	o.set(b)
	if _, ok := o.SessionLive("ses_a"); ok {
		t.Fatal("a session the board never heard of is known")
	}
	b.Begin(steps.OpenCodeKey("ses_a"), time.Unix(1_700_000_000, 0))
	b.Add(steps.OpenCodeKey("ses_a"), "", steps.Read, "a.go", false, time.Unix(1_700_000_001, 0))
	s, ok := o.SessionLive("ses_a")
	if !ok || s.Counts[steps.Read] != 1 || !s.Running {
		t.Fatalf("known session: %+v ok=%v", s, ok)
	}
	b.Begin("ws_aaaa/ses_a", time.Unix(1_700_000_000, 0)) // a workspace agent's key is not a session's
	for _, bad := range []string{"", "a/b", "ws_aaaa/ses_a", "ses a"} {
		if _, ok := o.SessionLive(bad); ok {
			t.Errorf("%q is a session", bad)
		}
	}
	if bridgeOpenCodeSteps == nil {
		t.Fatal("no bridge source")
	}
}
