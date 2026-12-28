//go:build linux

package dashboard

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func privDirSecond(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// FIX-SECOND-SERVE (incident #2315): the dashboard socket a running process answers on is never removed by a second start; a socket file a crash left behind is.
func TestTheDashboardSocketOfARunningProcessIsNotReplaced(t *testing.T) {
	path := filepath.Join(privDirSecond(t), "dashboard.sock")
	live, err := listenUnix(path, os.Geteuid())
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	go func() {
		for {
			c, err := live.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	var before syscall.Stat_t
	if err := syscall.Lstat(path, &before); err != nil {
		t.Fatal(err)
	}
	ln, err := listenUnix(path, os.Geteuid())
	if err == nil {
		ln.Close()
		t.Fatal("the dashboard socket of a running process was replaced")
	}
	if !errors.Is(err, ErrSocketInUse) || !strings.Contains(err.Error(), "already running") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("the refusal does not say what runs there: %v", err)
	}
	var after syscall.Stat_t
	if err := syscall.Lstat(path, &after); err != nil || after.Ino != before.Ino {
		t.Fatalf("the live socket file changed: %v", err)
	}
	c, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		t.Fatalf("the live socket no longer answers: %v", err)
	}
	c.Close()

	stale := filepath.Join(filepath.Dir(path), "stale.sock")
	first, err := listenUnix(stale, os.Geteuid())
	if err != nil {
		t.Fatal(err)
	}
	first.(*net.UnixListener).SetUnlinkOnClose(false)
	first.Close()
	second, err := listenUnix(stale, os.Geteuid())
	if err != nil {
		t.Fatalf("a dashboard socket nobody answers on was not replaced: %v", err)
	}
	second.Close()
}
