package imagebuild

import (
	"fmt"
	"time"
)

// Limits are the resource limits of one build (ADR-038 A1 3.2: "the template's resource limits") and the bounds of the context copy and of what is read back.
type Limits struct {
	MemoryBytes     int64         // the build's memory (and, equal to it, its memory plus swap: no swap)
	CPUMillis       int           // CPU in thousandths of a core (1000 = one core)
	Timeout         time.Duration // the whole build, from the call to the end of the stream
	ShmBytes        int64         // /dev/shm of the build
	MaxContextBytes int64         // the sum of the copied files
	MaxFiles        int           // the number of copied files
	MaxFileBytes    int64         // one copied file
	MaxOutputBytes  int64         // what is read of the build's output stream
	MaxImageBytes   int64         // the size the daemon reports for the built image
}

// DefaultLimits are conservative defaults for a workspace image; a template sets its own (not wired yet).
func DefaultLimits() Limits {
	return Limits{MemoryBytes: 4 << 30, CPUMillis: 2000, Timeout: 30 * time.Minute, ShmBytes: 64 << 20, MaxContextBytes: 512 << 20, MaxFiles: 50000, MaxFileBytes: 64 << 20, MaxOutputBytes: 1 << 20, MaxImageBytes: 8 << 30}
}

// Validate refuses a limit that is missing or out of range: every limit is required, none means "unlimited".
func (l Limits) Validate() error {
	bad := func(name string) error { return fmt.Errorf("%w: %s", ErrLimits, name) }
	switch {
	case l.MemoryBytes < 256<<20 || l.MemoryBytes > 64<<30:
		return bad("memory")
	case l.CPUMillis < 100 || l.CPUMillis > 64000:
		return bad("cpu")
	case l.Timeout < 100*time.Millisecond || l.Timeout > 4*time.Hour:
		return bad("timeout")
	case l.ShmBytes < 1<<20 || l.ShmBytes > 8<<30:
		return bad("shm")
	case l.MaxFiles < 1 || l.MaxFiles > 1_000_000:
		return bad("max files")
	case l.MaxContextBytes < 1 || l.MaxContextBytes > 4<<30:
		return bad("max context bytes")
	case l.MaxFileBytes < 1 || l.MaxFileBytes > l.MaxContextBytes:
		return bad("max file bytes")
	case l.MaxOutputBytes < 1<<10 || l.MaxOutputBytes > 64<<20:
		return bad("max output bytes")
	case l.MaxImageBytes < 1 || l.MaxImageBytes > 64<<30:
		return bad("max image bytes")
	}
	return nil
}
