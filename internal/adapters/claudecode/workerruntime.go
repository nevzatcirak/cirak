package claudecode

import (
	"context"
	"time"
)

// WorkerRuntime is the executor-level configuration of the ADR-035 worker profile. Nil keeps every run on the read-only
// profile, today's behaviour.
type WorkerRuntime struct {
	Policy WorkerPolicy
	Host   WorkerHost
	// Extensions is the D81 approved-extension store; the worker start reads the approved file when Policy.AccountExtensions is on, and a refused
	// run writes the observed file. Nil while the opt-in is off.
	Extensions ExtensionStoreAPI
	Record     WorkerRecord
	// Resolve and Exists are the names-only admission and the collision check over the projects tree of one worker's
	// CLAUDE_CONFIG_DIR (Q7 a); root is the worker root.
	Resolve func(ctx context.Context, root, uuid string) (Admitted, error)
	Exists  func(ctx context.Context, root, uuid string) (bool, error)
	// The worker limits (3.6), used in place of the read-only ones for worker runs only.
	MaxTurns     int
	RunMax       time.Duration
	MaxBudgetUSD string
	MinFree      uint64
	// SandboxFS is the lstat seam of the sandbox command check (nil is OSFS).
	SandboxFS FS
	// Holders is the ADR-035 S3 single-writer scan (nil: the check is off, only for a unit test that is not about it). The production wiring
	// always sets it. QuietWindow (default 120 s) is the quiet-transcript window and HolderTick (default 30 s) the mid-run scan interval.
	Holders *HolderScan
	// TranscriptFS is the lstat seam of the quiet-transcript check (nil is OSFS).
	TranscriptFS FS
	QuietWindow  time.Duration
	HolderTick   time.Duration
}

// Worker limit bounds of 3.1.
const (
	WorkerMaxTurnsDefault = 300
	WorkerRunMaxDefault   = 3 * time.Hour
	WorkerRunMaxCeiling   = 24 * time.Hour // D233: a run that works may last a day (it was 8 h)
	WorkerRunMaxFloor     = time.Minute
	WorkerMinFreeDefault  = uint64(4) << 30
	// ADR-035 section 4: the quiet-transcript window and the scan interval of a worker run.
	WorkerQuietWindowDefault = 120 * time.Second
	WorkerHolderTickDefault  = 30 * time.Second
)

// ExtensionStoreAPI is the file store of internal/claudewire as the runner sees it: the approved set and the observed list of one worker.
type ExtensionStoreAPI interface {
	Load(worker string, observed bool) (ExtensionSet, bool, error)
	Save(worker string, observed bool, set ExtensionSet) error
}
