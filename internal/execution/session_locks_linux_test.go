//go:build linux

package execution

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// ADR-029 A1: with no explicit session list the writer cannot take every session's lock at start, so it takes
// each session's lock the first time it mutates that session, in the same directory, under the same file names
// and with the same flock as AcquireOwnership. Single writer per session (ADR-010) must hold across both modes.

func privateLockDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSessionLocksAreSingleWriterPerSession(t *testing.T) {
	dir := privateLockDir(t)
	a, err := OpenSessionLocks(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := OpenSessionLocks(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := a.Acquire("ses_one"); err != nil {
		t.Fatal(err)
	}
	if err := a.Acquire("ses_one"); err != nil {
		t.Fatalf("acquiring a session this writer already owns must be idempotent: %v", err)
	}
	if err := b.Acquire("ses_one"); err == nil {
		t.Fatal("a second writer took a session that the first owns")
	}
	if err := b.Acquire("ses_two"); err != nil {
		t.Fatalf("a different session must be free: %v", err)
	}
	a.Close()
	if err := b.Acquire("ses_one"); err != nil {
		t.Fatalf("the lock is released with its owner: %v", err)
	}
}

// The two ways of owning a session exclude each other, in both orders: a root-admission writer and an
// explicit-list writer on one host can never both write the same session.
func TestSessionLocksAndExplicitOwnershipExcludeEachOther(t *testing.T) {
	dir := privateLockDir(t)
	listed, err := AcquireOwnership(dir, []string{"ses_listed"})
	if err != nil {
		t.Fatal(err)
	}
	lazy, err := OpenSessionLocks(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lazy.Close()
	if err := lazy.Acquire("ses_listed"); err == nil {
		t.Fatal("a root-admission writer took a session an explicit-list writer owns")
	}
	if err := lazy.Acquire("ses_new"); err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireOwnership(dir, []string{"ses_new"}); err == nil {
		t.Fatal("an explicit-list writer took a session a root-admission writer owns")
	}
	listed.Close()
	if err := lazy.Acquire("ses_listed"); err != nil {
		t.Fatalf("free once the explicit-list writer is gone: %v", err)
	}
}

func TestSessionLocksRefuseAnUnsafeDirectoryAndAnEmptySession(t *testing.T) {
	pub := t.TempDir()
	if err := os.Chmod(pub, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"relative": ".", "missing": filepath.Join(t.TempDir(), "missing"), "public": pub} {
		if l, err := OpenSessionLocks(dir); err == nil {
			l.Close()
			t.Errorf("%s directory accepted", name)
		}
	}
	l, err := OpenSessionLocks(privateLockDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, bad := range []string{"", "claudecode:00000000-0000-4000-8000-000000000000"} {
		if err := l.Acquire(bad); err == nil {
			t.Errorf("session %q accepted: the Claude Code adapter owns its own locks, and an empty ID names no session", bad)
		}
	}
}

func TestSessionLocksAfterCloseRefuse(t *testing.T) {
	l, err := OpenSessionLocks(privateLockDir(t))
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	l.Close() // idempotent
	if err := l.Acquire("ses_one"); err == nil {
		t.Fatal("Acquire after Close succeeded")
	}
}

func TestSessionLocksConcurrentAcquireOfOneSession(t *testing.T) {
	l, err := OpenSessionLocks(privateLockDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var wg sync.WaitGroup
	errs := make([]error, 16)
	for i := range errs {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = l.Acquire("ses_race") }()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("caller %d: %v (the same writer owning the session must succeed every time, never flock itself out)", i, err)
		}
	}
}
