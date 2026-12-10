package claudecode

import (
	"errors"
	"io/fs"
	"syscall"
	"testing"
	"time"
)

// ADR-035 slice S3: the quiet-transcript check. mtime is later than the end of the Bridge's last run on the session AND within the last
// 120 s means something else is writing (transcript_active). After a restart the Bridge has no last run, so any write in the window counts.

type mtimeFS struct {
	mtime time.Time
	err   error
}

func (m mtimeFS) Lstat(string) (FileInfo, error) {
	return FileInfo{Mode: 0o600, MTime: m.mtime, Nlink: 1}, m.err
}

func TestTranscriptQuietRule(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	lastEnd := now.Add(-5 * time.Minute)
	for name, tc := range map[string]struct {
		mtime, lastEnd time.Time
		active         bool
	}{
		"written 60 s ago after the last run":      {now.Add(-60 * time.Second), lastEnd, true},
		"written 200 s ago after the last run":     {now.Add(-200 * time.Second), now.Add(-10 * time.Minute), false},
		"written 60 s ago but before the last run": {now.Add(-60 * time.Second), now.Add(-10 * time.Second), false}, // the Bridge's own last write
		"written exactly at the window edge":       {now.Add(-120 * time.Second), lastEnd, false},
		"written 119 s ago":                        {now.Add(-119 * time.Second), lastEnd, true},
		"cold start, 60 s ago, no last run":        {now.Add(-60 * time.Second), time.Time{}, true},
		"cold start, 200 s ago, no last run":       {now.Add(-200 * time.Second), time.Time{}, false},
		"an mtime in the future (clock skew)":      {now.Add(30 * time.Second), lastEnd, true},
	} {
		err := TranscriptQuiet(mtimeFS{mtime: tc.mtime}, "/t.jsonl", tc.lastEnd, now, 120*time.Second)
		if got := errors.Is(err, ErrTranscriptActive); got != tc.active || (!tc.active && err != nil) {
			t.Errorf("%s: err=%v, want active=%v", name, err, tc.active)
		}
	}
}

func TestTranscriptQuietFailsClosedOnAnUnreadableTranscript(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, e := range []error{syscall.EACCES, fs.ErrNotExist} {
		if err := TranscriptQuiet(mtimeFS{err: e}, "/t.jsonl", time.Time{}, now, 120*time.Second); err == nil {
			t.Errorf("an lstat error %v was read as quiet", e)
		}
	}
}
