// Package wslife is ADR-038 slice W5 (sections 6.1 to 6.3): the workspace lifecycle. Idle workspaces are stopped on Cirak's own evidence, a prompt to a stopped workspace starts it
// and waits for it to be healthy before anything is sent, a workspace stopped for long enough goes dormant after a verified export with a manifest, and every transition writes one
// audit line. It deletes nothing (that is W6) and is tested against fakes only: no Bridge, daemon or session store is touched.
package wslife

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Config is the lifecycle file's workspace keys (section 6.6), already validated by internal/lifecycle.
type Config struct {
	IdleStopMinutes       int   // 10 to 1440
	DormantAfterDays      int   // 0 is off
	DeleteAfterDays       int   // 0 is off
	WorkspaceStartPerHour int   // 1 to 100
	ArtifactMaxBytes      int64 // the bound of one export
}

// Activity is Cirak's own evidence for one workspace (section 6.1): the Bridge's executions in any session of it, a held guard, and when anything last started or ended.
type Activity struct {
	Running, Submitting, WaitingForPermission, Unknown int
	GuardHeld                                          bool
	LastActive                                         time.Time
	// Left is how many processes the last work run of the workspace left behind and that have not ended with a stop of the workspace since (D122): a dev server. It never makes the
	// workspace busy; it only lengthens the idle time, up to LeftoverIdleMinutes.
	Left int
}

// LeftoverIdleMinutes is the idle time of a workspace whose last work run left processes behind (D122): the configured idle time or this, whichever is longer. A dev server the person
// is using is not stopped in ten minutes; one nobody has used for four hours is. A leftover alone never keeps a workspace up longer than this after its last activity, and the
// number is the Manager's, not a setting (a setting is a later key).
const LeftoverIdleMinutes = 240

// LeftoverForgetter is the optional half of Evidence that forgets what a run left behind once the workspace was stopped (the stop ended it).
type LeftoverForgetter interface {
	ForgetLeftover(id workspace.ID)
}

// Evidence is where the Manager reads Activity.
type Evidence interface {
	Activity(ctx context.Context, id workspace.ID) (Activity, error)
}

// Humans counts the exec instances of a workspace's container that the runner did not start (an attached human, section 6.1). reliable is false when the daemon cannot say.
type Humans interface {
	Attached(ctx context.Context, id workspace.ID) (n int, reliable bool, err error)
}

// Sessions is the workspace's sessions as ADR-022 sees them.
type Sessions interface {
	ArchiveAll(ctx context.Context, id workspace.ID) (archived int, err error)
	UnarchiveAll(ctx context.Context, id workspace.ID) error
	NotArchived(ctx context.Context, id workspace.ID) (int, error)
}

// Controls is the part of a provider the lifecycle drives. Status reads the daemon, never a record.
type Controls interface {
	Start(ctx context.Context, id workspace.ID) error
	Stop(ctx context.Context, id workspace.ID) error
	Status(ctx context.Context, id workspace.ID) (workspace.Status, error)
}

// Records is the registry over workspaces.json.
type Records interface {
	List(ctx context.Context) ([]workspace.Record, error)
	Get(ctx context.Context, id workspace.ID) (workspace.Record, error)
	Put(ctx context.Context, r workspace.Record) error
}

// Line is one audit line of a transition. Every value has a closed shape; nothing of a path, a title or a message can be in it.
type Line struct {
	Transition string // stop, start, dormant, wake, export
	Outcome    string // done, refused, failed
	Reason     string // a closed reason: idle_stop, autostart, export_over_bound, ...
	Workspace  workspace.ID
	Files      int
	Bytes      int64
}

// Audit writes the lines. It is the attempt writer's workspace_transition tool (internal/audit); an error means the line was not written.
type Audit interface {
	Line(ctx context.Context, phase string, l Line) error
}

// Phases of an audit line.
const (
	PhaseAttempt = "attempt"
	PhaseResult  = "result"
	PhaseRefused = "refused"
)

// Item is one file of an export: a name (a single path segment) and its bytes.
type Item struct {
	Name string
	Data io.Reader
}

// NotKept names what an export does not contain (section 6.3), with the stash count.
type NotKept struct {
	Stashes int
	// Layout is "no_repository" when the work tree held no repository at all (a workspace never cloned into): its files, if any, are the export's work-files.tar. FIX-NO-REPO-REMOVE (#2812).
	Layout string
}

// Source produces an export's items from the workspace. It runs in the workspace (its own git), never as a Bridge-host git over the workspace's files.
type Source interface {
	Export(ctx context.Context, id workspace.ID, emit func(Item) error) (NotKept, error)
}

// ErrOverBound is an export that would exceed the bound.
var ErrOverBound = errors.New("wslife: the export is over its bound")

// Closed reasons of this slice.
const (
	ReasonDormant = "workspace_dormant" // a prompt to a dormant workspace: FORBIDDEN
	// ReasonNotSeeded is a start refused by Deps.StartGuard: the workspace is being seeded (or its seed marker cannot be read), and a container that has run can no longer be seeded (ADR-022 A1 WP2): FORBIDDEN
	ReasonNotSeeded = "workspace_not_seeded"
)

// LayoutNoRepository is the manifest's word for a work tree that held no repository (the helper's wsrun.LayoutNoRepository).
const LayoutNoRepository = "no_repository"

// ExportFailedReason says whether r is one of the closed words of the part of an export that failed (FIX-NO-REPO-REMOVE, #2812).
func ExportFailedReason(r string) bool {
	switch r {
	case workspace.ReasonExportRepository, workspace.ReasonExportFiles, workspace.ReasonExportTranscripts, workspace.ReasonExportWriting:
		return true
	}
	return false
}
