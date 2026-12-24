//go:build linux

package docker

import (
	"debug/elf"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
)

// B7 (nothing is left behind on a failure): a write that fails after the directory was made. RLIMIT_FSIZE makes the third file's write return EFBIG (the SIGXFSZ it would raise is
// ignored for the test); the tree must be gone and the error returned. Stdlib only, no root. (A P3-1 of #1705; the mutant that removes the cleanup survived the first version.)
func TestAFailedWriteLeavesNoDirectoryBehind(t *testing.T) {
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Skip(err)
	}
	cl := fakeELF(elf.EM_X86_64, true, 200_000) // bigger than the two programs: its write is the one that fails
	signal.Ignore(syscall.SIGXFSZ)
	defer signal.Reset(syscall.SIGXFSZ)
	lim := syscall.Rlimit{Cur: 100_000, Max: old.Max}
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &lim); err != nil {
		t.Skip(err)
	}
	defer func() { _ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old) }()
	out := filepath.Join(t.TempDir(), "apps")
	if _, err := BuildAppsDir(goodArchive(t, elf.EM_X86_64), cl, out); err == nil {
		t.Fatal("the write was not refused (the limit did not apply)")
	}
	if _, err := os.Lstat(out); err == nil {
		t.Error("the directory of a failed build was left behind")
	}
}
