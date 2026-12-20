package claudewire

import "github.com/nevzatcirak/cirak/internal/procfs"

// OSProcFS and ProcSeams are the real /proc reader of the single-writer scan (ADR-035 S3). They live in internal/procfs so that the workspace
// agent (ADR-038 A1 AG1) shares the same reader; these names keep the Bridge's call sites unchanged.
type (
	OSProcFS  = procfs.OSProcFS
	ProcSeams = procfs.ProcSeams
)
