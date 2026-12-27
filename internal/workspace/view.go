package workspace

import (
	"context"
	"time"
)

// View is the read model behind the workspace pages (ADR-038 A6 TF1a): what the console shows of one workspace. It holds names, states, counts and times and nothing else: no path, no
// receipt, no container name, no mount, no daemon text. Name is the closed-set basename of the root, or the ID when the root's name is not in that set.
type View struct {
	ID       ID
	Name     string
	Template string

	Record      Status // the Bridge's record
	Daemon      Status // the provider's word; StatusUnknown when it could not be read
	DaemonKnown bool
	Drift       bool // the record and the daemon disagree: shown, never guessed away
	// Preparing: the first-open installer of toolchains is running in the container now (ADR-038 A11 slice 2 (b)); the first prompt waits for it.
	Preparing bool

	CreatedAt time.Time
	LastUse   time.Time // the newest of the record's last change and the last execution activity

	SessionsKnown   bool
	Sessions        int
	SessionsRunning int

	Profile        string
	ProfileVersion int
	ProfileStale   bool
	ProfileFiles   []string // names of the profile's files the workspace was rendered with, never their content
}

// Viewer is the read side of the pages. Every error is a closed *Error.
type Viewer interface {
	View(ctx context.Context, id ID) (View, error)
	List(ctx context.Context) ([]View, error) // newest use first
}
