package overlay

import (
	"context"
	"time"
)

// UnarchivedFileName is the record of operators' unarchives (ADR-036 S3). Not built yet.
const UnarchivedFileName = "unarchived.json"

// MaxUnarchiveRecords bounds the record.
const MaxUnarchiveRecords = 1024

// UnarchiveRecords is not built yet.
func (s *Store) UnarchiveRecords() (map[string]time.Time, error) { return map[string]time.Time{}, nil }

// RecordUnarchive is not built yet.
func (s *Store) RecordUnarchive(ctx context.Context, id string, nativeUpdated time.Time) error { return nil }
