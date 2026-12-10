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
	Record WorkerRecord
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
}

// Worker limit bounds of 3.1.
const (
	WorkerMaxTurnsDefault = 300
	WorkerRunMaxDefault   = 3 * time.Hour
	WorkerRunMaxCeiling   = 8 * time.Hour
	WorkerRunMaxFloor     = time.Minute
	WorkerMinFreeDefault  = uint64(4) << 30
)
