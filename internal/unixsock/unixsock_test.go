package unixsock

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FIX-SECOND-SERVE: only a refused connect (nobody listens) or a gone file is stale; an accepted connect is a running process, named in the sentence.
func TestCheckStaleSaysWhoAnswers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.sock")
	if err := CheckStale(path, "socket"); err != nil {
		t.Fatalf("a missing file: %v", err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	err = CheckStale(path, "admin socket")
	if !errors.Is(err, ErrInUse) || !strings.Contains(err.Error(), "admin socket "+path) || !strings.Contains(err.Error(), "already running") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("a socket a process listens on: %v", err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	if _, err := os.Lstat(path); err != nil {
		t.Fatal("the file is expected to stay")
	}
	if err := CheckStale(path, "socket"); err != nil {
		t.Fatalf("a file nobody listens on: %v", err)
	}
	// a connect that fails another way (the full queue of a busy listener) is not stale: internal/admin TestListenRefusesASocketWhoseListenerIsBusy
}
