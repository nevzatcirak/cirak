package wslife

import (
	"context"
	"errors"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ExportResult is a finished export.
type ExportResult struct {
	Dir      string // <artifact_dir>/<id>/<UTC timestamp>
	Stamp    string
	Manifest string // the manifest's SHA-256: the receipt
	Files    int
	Bytes    int64
	NotKept  NotKept
}

// Export writes an export of the workspace under dir/<id>/<UTC timestamp>/ (STUB).
func Export(ctx context.Context, dir string, id workspace.ID, src Source, maxBytes int64, now time.Time) (ExportResult, error) {
	return ExportResult{}, errors.New("stub")
}

// Verify re-reads an export and checks every hash, size and the manifest against the receipt (STUB).
func Verify(dir string, receipt string) (NotKept, error) { return NotKept{}, errors.New("stub") }
