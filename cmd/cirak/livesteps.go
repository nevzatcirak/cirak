package main

import (
	"os"
	"sync/atomic"

	"github.com/nevzatcirak/cirak/internal/steps"
)

// bridgeSteps (LIVE-1, #3001) is where the runs the Bridge starts in a workspace note their steps, and where the console's live view reads them: one for the process, as bridgeLogins is.
var bridgeSteps = steps.NewBoard()

// liveMachineName is the name of the machine this Bridge runs on as the live view gives it out: the host's name, in the plain form of a file name (no path, control or format character, 80 characters
// at most), "" when it cannot be read.
func liveMachineName() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return steps.SafeName(h)
}

// openCodeSteps (OPENCODE-LIVE, #3089, D250) is where the console's live view reads the steps of the OpenCode runs this Bridge started: the Board of the execution Manager, which exists only
// after the Manager is made, so it is set then. Until it is set, and for an id that is not a session's, no session is known. It reads memory and never calls OpenCode.
type openCodeSteps struct{ board atomic.Pointer[steps.Board] }

func (o *openCodeSteps) set(b *steps.Board) { o.board.Store(b) }

// SessionLive is dashboard.SessionLiveSource.
func (o *openCodeSteps) SessionLive(session string) (steps.Snapshot, bool) {
	b, k := o.board.Load(), steps.OpenCodeKey(session)
	if b == nil || k == "" {
		return steps.Snapshot{}, false
	}
	return b.Snapshot(k)
}

var bridgeOpenCodeSteps = &openCodeSteps{}
