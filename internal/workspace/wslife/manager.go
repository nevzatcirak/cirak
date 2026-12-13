package wslife

import (
	"context"
	"errors"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Deps is what a Manager needs.
type Deps struct {
	Config      Config
	Controls    Controls
	Records     Records
	Evidence    Evidence
	Humans      Humans
	Sessions    Sessions
	Source      Source
	Audit       Audit
	ArtifactDir string
	Health      func(ctx context.Context, id workspace.ID) error // nil refuses every start: no prompt is ever sent to a workspace nobody checked
	HealthWait  time.Duration                                    // 60 s when zero
	HealthEvery time.Duration                                    // the poll interval, 1 s when zero
	Now         func() time.Time
}

// Manager is the lifecycle (STUB).
type Manager struct{ d Deps }

// New makes a Manager.
func New(d Deps) *Manager { return &Manager{d: d} }

// Tick looks at every workspace once: running ones for idle stop, stopped ones for dormancy (STUB).
func (m *Manager) Tick(ctx context.Context) error { return errors.New("stub") }

// Prompt makes sure the workspace is running and healthy, then calls send (STUB).
func (m *Manager) Prompt(ctx context.Context, id workspace.ID, send func(context.Context) error) error {
	return errors.New("stub")
}

// Wake is the operator's manual activation of a dormant workspace (STUB).
func (m *Manager) Wake(ctx context.Context, id workspace.ID) error { return errors.New("stub") }

// Candidate is a dormant workspace the operator's delete_after_days would reach (STUB).
type Candidate struct {
	ID       workspace.ID
	Eligible bool
	Reason   string // why not, or "" when eligible
}

// Candidates reports, deletes nothing (STUB).
func (m *Manager) Candidates(ctx context.Context) ([]Candidate, error) {
	return nil, errors.New("stub")
}
